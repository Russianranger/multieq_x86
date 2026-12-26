// Package web serves the launcher window: a small web page (embedded in the
// program) and a JSON API, on 127.0.0.1 only. Every API call must carry the
// random token the window was opened with, and requests naming any other host
// are refused, so other programs and web sites cannot drive the launcher.
package web

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/selfupdate"
	"github.com/Russianranger/multieq_x86/internal/state"
)

//go:embed ui
var embedded embed.FS

// Assets returns the window's files.
func Assets() fs.FS {
	sub, err := fs.Sub(embedded, "ui")
	if err != nil {
		panic(err)
	}
	return sub
}

// Info describes this launcher for the window.
type Info struct {
	Version  string `json:"version"`
	Root     string `json:"root"`
	World    string `json:"world"`
	Portable bool   `json:"portable"`
	System   string `json:"system"` // "windows" or "linux"
	Deck     bool   `json:"deck"`   // a Steam Deck
	// Picker is set when the system's own folder dialog can be shown.
	Picker bool `json:"picker"`
}

// Server is the launcher window's back end. It is the launcher's UI: progress,
// log lines and task results are pushed to the window as server-sent events.
type Server struct {
	Info  Info
	Token string
	// Load builds the launcher of another world, for the world switch; nil
	// when there is only this one.
	Load func(world string) (*launch.Launcher, Info, error)
	// AddToSteam adds a world, or with "" the launcher, to the Steam library
	// (Linux) and says what happened, or what is left for the player to do;
	// nil elsewhere.
	AddToSteam func(world string) (note string, err error)
	// GameModeWindow downloads the window for Game Mode, unless it is there.
	GameModeWindow func(ctx context.Context, progress func(done, total int64)) error
	// PickFolder shows the system's folder dialog; nil when there is none.
	PickFolder func(ctx context.Context, title, start string) (string, error)
	// Open shows a folder in Explorer; nil means it is not available.
	Open func(path string) error
	// SelfTest receives the window's report in MultiEQ.exe -selftest.
	SelfTest func(SelfTestReport)
	// Updater updates MultiEQ.exe itself; nil where that is not possible.
	Updater *selfupdate.Updater
	// Relaunch starts the updated MultiEQ.exe, which takes over once this
	// launcher has exited.
	Relaunch func(exe string) error

	l      atomic.Pointer[launch.Launcher] // the world shown; see SwitchWorld
	assets fs.FS
	files  http.Handler
	port   int

	mu       sync.Mutex
	clients  map[*client]struct{}
	lastSeen time.Time // when the last window disconnected (zero while one is open)
	ever     bool      // a window has connected at least once
	logs     []logLine
	logSeq   int64
	act      activity
	cancel   context.CancelFunc
	result   *Result
	resSeq   int64
	dirty    bool
	actDirty bool
	quit     chan struct{}
	closed   bool
	restart  bool // updated: this launcher is handing over to the new one
	// taskRunning holds the task slot from the request to the result.
	taskRunning bool
	// resultAcked is the last result a window has shown.
	resultAcked int64
	runners     []*client        // programs Steam runs, which open the game (see runner.go)
	starts      map[string]start // games it was asked to open, by ID
}

type client struct {
	ch     chan []byte
	window string // of a runner: the window it shows, by the name it gave it
}

// L is the launcher of the world the window shows.
func (s *Server) L() *launch.Launcher { return s.l.Load() }

type logLine struct {
	Seq  int64     `json:"seq"`
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

type activity struct {
	Busy   bool      `json:"busy"`
	Title  string    `json:"title"`
	Status string    `json:"status"`
	Done   int64     `json:"done"`
	Total  int64     `json:"total"`
	Since  time.Time `json:"since"`
	Cancel bool      `json:"cancelable"`
}

// Result is the outcome of the last task started from the window.
type Result struct {
	Seq     int64     `json:"seq"`
	Title   string    `json:"title"`
	OK      bool      `json:"ok"`
	Warn    bool      `json:"warn"` // it finished, with something the player should know
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// Warning ends a task that finished with something the player should know:
// the result is OK but shown as a warning.
type Warning struct{ Msg string }

func (w *Warning) Error() string { return w.Msg }

// NewToken makes a random token for the window's address.
func NewToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// New creates the server and makes it the launcher's UI.
func New(l *launch.Launcher, info Info, token string) *Server {
	s := &Server{Info: info, Token: token, assets: Assets(), clients: map[*client]struct{}{}, starts: map[string]start{}, quit: make(chan struct{})}
	if s.Info.System == "" {
		s.Info.System = runtime.GOOS
	}
	s.files = typed(http.FileServer(http.FS(s.assets)))
	s.adopt(l)
	go s.pump()
	return s
}

// adopt makes l the launcher the window shows.
func (s *Server) adopt(l *launch.Launcher) {
	l.UI = s
	l.OnChange(s.markDirty)
	s.l.Store(l)
}

// WorldChoice is one entry of the world switch.
type WorldChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	About    string `json:"about"`
	Selected bool   `json:"selected"`
	// Available is false for a world that has no server for this system yet.
	Available bool `json:"available"`
}

func (s *Server) worlds() []WorldChoice {
	now := s.L().Snapshot().World.ID
	var out []WorldChoice
	for _, w := range launch.Worlds {
		out = append(out, WorldChoice{ID: w.ID, Name: w.Name, About: w.About, Selected: w.ID == now, Available: w.ID == now || (s.Load != nil && w.PackTag() != "")})
	}
	return out
}

// SwitchWorld shows another world. The worlds share the ports of their
// servers, so the current one has to be stopped first.
func (s *Server) SwitchWorld(ctx context.Context, id string) error {
	if _, err := launch.FindWorld(id); err != nil {
		return err
	}
	if s.L().Snapshot().World.ID == id {
		return nil
	}
	if s.Load == nil {
		return errors.New("this launcher was opened for one world")
	}
	if _, ok := s.reserveTask(); !ok {
		return launch.ErrBusy
	}
	defer s.releaseTask()
	old := s.L()
	if old.GamesRunning() > 0 {
		return errors.New("close EverQuest before changing the world")
	}
	if old.ServersRunning() {
		return errors.New("stop the server before changing the world: both worlds use the same ports")
	}
	l, info, err := s.Load(id)
	if err != nil {
		return err
	}
	old.StopServers(ctx) // a database that is open for an editor
	// The window is one: it keeps its look.
	prefs, was := l.UIPrefs(), old.UIPrefs()
	if prefs.Theme != was.Theme || prefs.View != was.View {
		prefs.Theme, prefs.View = was.Theme, was.View
		if err := l.SetUIPrefs(prefs); err != nil {
			old.Logf("Could not keep the look of the window: %v", err)
		}
	}
	info.System, info.Deck, info.Picker = s.Info.System, s.Info.Deck, s.Info.Picker
	s.adopt(l)
	old.OnChange(nil)
	old.Close()
	s.mu.Lock()
	if s.runner() != nil {
		l.SetOpenGame(s.openThroughRunner)
	}
	s.Info = info
	s.result = nil
	s.dirty = true
	s.mu.Unlock()
	go l.CheckForUpdate(context.Background())
	return nil
}

// contentTypes are set by the launcher itself: on Windows the registry decides
// what Go would send, and a wrong type for app.js or app.css (the page is
// served with nosniff) would leave the window blank.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
	".ttf":  "font/ttf",
	".txt":  "text/plain; charset=utf-8",
}

func typed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, "/") {
			p += "index.html"
		}
		if ct, ok := contentTypes[strings.ToLower(path.Ext(p))]; ok {
			w.Header().Set("Content-Type", ct)
		}
		next.ServeHTTP(w, r)
	})
}

// Listen binds 127.0.0.1 on port, or on a free one when it is 0 or taken.
func (s *Server) Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil && port != 0 {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, err
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	return ln, nil
}

// SetPort tells the server which port it is reached on (tests).
func (s *Server) SetPort(p int) { s.port = p }

// Port is the port the window is served on.
func (s *Server) Port() int { return s.port }

// SelfTestReport is what the window reports in a self test.
type SelfTestReport struct {
	Title  string   `json:"title"`
	Errors []string `json:"errors"`
}

// URL is the address the window opens. The token travels in the fragment, so it
// is never sent in a request line or kept in a log.
func (s *Server) URL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/#t=%s", s.port, s.Token)
}

// Close stops pushing events and disconnects the windows.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.quit)
	for c := range s.clients {
		close(c.ch)
		delete(s.clients, c)
	}
}

// Windows reports how many windows are connected, and since when none has
// been (zero time while one is, or before the first one connected).
func (s *Server) Windows() (open int, emptySince time.Time, ever bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients), s.lastSeen, s.ever
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	return s.guard(mux)
}

// guard refuses requests for other host names (DNS rebinding), cross-site
// requests, and API calls without the token.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.localHost(r.Host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !s.localOrigin(o) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; "+
			"connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			tok := r.Header.Get("X-MultiEQ-Token")
			if tok == "" && r.URL.Path == "/api/events" {
				tok = r.URL.Query().Get("t") // EventSource cannot send headers
			}
			if !equal(tok, s.Token) {
				writeError(w, http.StatusUnauthorized, errors.New("this window is out of date: close it and open MultiEQ again"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func equal(a, b string) bool {
	if len(a) != len(b) || a == "" {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func (s *Server) localHost(host string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if s.port != 0 && p != strconv.Itoa(s.port) {
		return false
	}
	return h == "127.0.0.1" || h == "localhost"
}

func (s *Server) localOrigin(origin string) bool {
	rest, ok := strings.CutPrefix(origin, "http://")
	return ok && s.localHost(rest)
}

// UI implementation: the launcher reports through these from any goroutine.

// Status implements launch.UI.
func (s *Server) Status(text string) {
	s.mu.Lock()
	s.act.Status = text
	s.actDirty = true
	s.mu.Unlock()
}

// Progress implements launch.UI.
func (s *Server) Progress(done, total int64) {
	s.mu.Lock()
	s.act.Done, s.act.Total = done, total
	s.actDirty = true
	s.mu.Unlock()
}

// Log implements launch.UI.
func (s *Server) Log(line string) {
	s.mu.Lock()
	s.logSeq++
	l := logLine{Seq: s.logSeq, Time: time.Now(), Text: line}
	s.logs = append(s.logs, l)
	if len(s.logs) > 2000 {
		s.logs = append([]logLine(nil), s.logs[len(s.logs)-1500:]...)
	}
	s.mu.Unlock()
	s.broadcast("log", l)
}

// PickClientFolder implements launch.UI. The window asks for the game folder
// before it starts the game, so a task never waits for an answer here.
func (s *Server) PickClientFolder([]string) string { return "" }

// Begin implements launch.ActivityUI.
func (s *Server) Begin(title string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.act = activity{Busy: true, Title: title, Since: time.Now(), Cancel: cancel != nil, Done: -1}
	s.cancel = cancel
	s.dirty = true
	s.mu.Unlock()
}

// End implements launch.ActivityUI.
func (s *Server) End(error) {
	s.mu.Lock()
	s.act = activity{}
	s.cancel = nil
	s.dirty = true
	s.mu.Unlock()
}

func (s *Server) markDirty() {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
}

// finish records a task's outcome for the window.
func (s *Server) finish(seq int64, title, msg string, err error) {
	r := &Result{Seq: seq, Title: title, OK: err == nil, Message: msg, At: time.Now()}
	var w *Warning
	switch {
	case errors.As(err, &w):
		r.OK, r.Warn, r.Message = true, true, w.Msg
	case err != nil:
		r.Message = errorText(err)
	}
	s.mu.Lock()
	s.result = r
	s.dirty = true
	s.mu.Unlock()
	s.broadcast("result", r)
}

func errorText(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "Cancelled."
	case errors.Is(err, launch.ErrBusy):
		return "Another task is still running. Wait for it to finish, then try again."
	}
	msg := err.Error()
	if msg == "" {
		return "Something went wrong."
	}
	return strings.ToUpper(msg[:1]) + msg[1:]
}

// State is what the window draws.
type State struct {
	Info     Info            `json:"info"`
	Worlds   []WorldChoice   `json:"worlds"`
	Snapshot launch.Snapshot `json:"snapshot"`
	Activity activity        `json:"activity"`
	Result   *Result         `json:"result,omitempty"`
	LogSeq   int64           `json:"logSeq"`
	Now      time.Time       `json:"now"`
	App      selfupdate.Info `json:"app"` // launcher updates
	Prefs    state.UIPrefs   `json:"prefs"`
	// ResultAcked is the last result a window has shown; a newer failure is
	// shown when a window opens.
	ResultAcked int64 `json:"resultAcked"`
}

func (s *Server) state() State {
	snap := s.L().Snapshot()
	act := s.activityView()
	app := selfupdate.Info{Current: s.Info.Version}
	if s.Updater != nil {
		app = s.Updater.Last()
		app.Supported = app.Supported && s.Relaunch != nil
	}
	prefs := s.L().UIPrefs()
	worlds := s.worlds()
	s.mu.Lock()
	defer s.mu.Unlock()
	snap.Busy = act.Busy || s.taskRunning
	act.Busy = snap.Busy
	return State{Info: s.Info, Worlds: worlds, Snapshot: snap, Activity: act, Result: s.result, LogSeq: s.logSeq, Now: time.Now(), App: app,
		Prefs: prefs, ResultAcked: s.resultAcked}
}

// CheckAppUpdate looks for a newer MultiEQ release, for the window.
func (s *Server) CheckAppUpdate(ctx context.Context) selfupdate.Info {
	if s.Updater == nil {
		return selfupdate.Info{Current: s.Info.Version}
	}
	info := s.Updater.Check(ctx)
	s.markDirty()
	return info
}

// Restarting reports that an update has started the new launcher, so this
// one should exit.
func (s *Server) Restarting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restart
}

// updateApp installs the newest MultiEQ release and hands over to it: the
// download is checked first, then the server (if running) is stopped, the
// program swapped and the new one started.
func (s *Server) updateApp(ctx context.Context) (string, error) {
	u := s.Updater
	if u == nil || u.Exe == "" || s.Relaunch == nil {
		return "", errors.New("this copy of MultiEQ cannot update itself; download the new version from GitHub")
	}
	if s.L().GamesRunning() > 0 {
		return "", errors.New("close EverQuest first: MultiEQ restarts to finish the update")
	}
	info := s.CheckAppUpdate(ctx)
	if info.Error != "" {
		return "", errors.New(info.Error)
	}
	if !info.Newer {
		return fmt.Sprintf("MultiEQ %s is the newest version.", info.Current), nil
	}
	err := s.L().Do(ctx, "Updating MultiEQ", func(ctx context.Context) error {
		s.L().Status(fmt.Sprintf("Downloading MultiEQ %s", info.Available))
		path, err := u.Prepare(ctx, s.L().Progress)
		if err != nil {
			return err
		}
		if s.L().GamesRunning() > 0 {
			os.Remove(path)
			return errors.New("close EverQuest first: MultiEQ restarts to finish the update")
		}
		if s.L().ServersRunning() {
			s.L().Logf("Stopping the server for the update.")
			s.L().StopServers(ctx)
		}
		s.L().Status("Replacing " + filepath.Base(u.Exe))
		undo, err := u.Swap(path)
		if err != nil {
			return err
		}
		if err := s.Relaunch(u.Exe); err != nil {
			if uerr := undo(); uerr != nil {
				return fmt.Errorf("the new MultiEQ could not be started (%v), and the old one could not be put back (%v): rename %s.old to %s", err, uerr, u.Exe, filepath.Base(u.Exe))
			}
			return fmt.Errorf("the new MultiEQ could not be started (%v); the old one was put back", err)
		}
		s.L().Logf("Updated MultiEQ from %s to %s; the new version is starting.", info.Current, info.Available)
		return nil
	})
	if err != nil {
		return "", err
	}
	s.broadcast("restart", map[string]string{"version": info.Available})
	s.mu.Lock()
	s.restart = true
	s.mu.Unlock()
	if s.Info.System == "linux" {
		return fmt.Sprintf("MultiEQ %s is installed.", info.Available), nil
	}
	return fmt.Sprintf("MultiEQ %s is installed and opens in a new window.", info.Available), nil
}

// activityView is the running task as the window shows it. Cancel is offered
// only outside steps that must not be interrupted.
func (s *Server) activityView() activity {
	critical := s.L().Critical()
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.act
	a.Cancel = a.Cancel && !critical
	return a
}

// pump sends state changes to the windows, at most a few times a second, and
// a full refresh every few seconds for the clocks and process counts.
func (s *Server) pump() {
	tick := time.NewTicker(150 * time.Millisecond)
	full := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	defer full.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
			s.mu.Lock()
			dirty, act, n := s.dirty, s.actDirty, len(s.clients)
			s.dirty, s.actDirty = false, false
			s.mu.Unlock()
			if n == 0 {
				continue
			}
			if dirty {
				s.broadcast("state", s.state())
			} else if act {
				s.broadcast("activity", s.activityView())
			}
		case <-full.C:
			s.mu.Lock()
			n := len(s.clients)
			s.mu.Unlock()
			if n > 0 {
				s.broadcast("state", s.state())
			}
		}
	}
}

func (s *Server) broadcast(event string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	msg := []byte("event: " + event + "\ndata: " + string(data) + "\n\n")
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		select {
		case c.ch <- msg:
		default: // a window that stopped reading is dropped; it reconnects
			close(c.ch)
			delete(s.clients, c)
			s.noteEmpty()
		}
	}
}

func (s *Server) noteEmpty() {
	if len(s.clients) == 0 {
		s.lastSeen = time.Now()
	}
}

// events streams server-sent events to one window.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	c := &client{ch: make(chan []byte, 256), window: r.URL.Query().Get("window")}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		http.Error(w, "closing", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Query().Get("runner") != "" {
		s.setRunner(c)
	}
	s.clients[c] = struct{}{}
	s.lastSeen = time.Time{}
	s.ever = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if _, ok := s.clients[c]; ok {
			delete(s.clients, c)
			s.noteEmpty()
		}
		s.dropRunner(c)
		s.mu.Unlock()
	}()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	first, _ := json.Marshal(s.state())
	fmt.Fprintf(w, "retry: 1500\nevent: state\ndata: %s\n\n", first)
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-c.ch:
			if !ok {
				return
			}
			if _, err := w.Write(msg); err != nil {
				return
			}
			fl.Flush()
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// CancelTask cancels the running task, if it can be cancelled.
func (s *Server) CancelTask() bool {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// Busy reports whether a task is running.
func (s *Server) Busy() bool {
	lb := s.L().Busy()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.act.Busy || s.taskRunning || lb
}

// reserveTask claims the single task slot, so two quick clicks start one
// task: the second is refused before any work begins.
func (s *Server) reserveTask() (seq int64, ok bool) {
	lb := s.L().Busy()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taskRunning || s.act.Busy || lb {
		return 0, false
	}
	s.taskRunning = true
	s.dirty = true
	s.resSeq++
	return s.resSeq, true
}

func (s *Server) releaseTask() {
	s.mu.Lock()
	s.taskRunning = false
	s.dirty = true
	s.mu.Unlock()
}

// AckResult records that the window showed results up to seq, so a failure
// that happened while no window was open is shown when one opens.
func (s *Server) AckResult(seq int64) {
	s.mu.Lock()
	if seq > s.resultAcked {
		s.resultAcked = seq
	}
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": errorText(err)})
}
