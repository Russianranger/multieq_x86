package launch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/directx"
	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/steam"
)

// GameStart is how to open EverQuest: on Windows its own program, on Linux
// Proton with that program.
type GameStart struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
	Dir     string   `json:"dir"`
	Env     []string `json:"env,omitempty"` // added to the environment, NAME=value
	Log     string   `json:"log,omitempty"` // what it prints goes here
}

// Spec is the program to start, with the environment env.
func (g GameStart) Spec(env []string) procs.Spec {
	s := procs.Spec{Name: "EverQuest", Path: g.Program, Args: g.Args, Dir: g.Dir, Visible: true, LogPath: g.Log}
	if len(g.Env) > 0 {
		s.Env = append(append([]string(nil), env...), g.Env...)
	}
	return s
}

// OpenGame starts the game somewhere else than under this process and follows
// it: on SteamOS a program that Steam started has to do it, or Game Mode does
// not show the window (see internal/session).
type OpenGame func(GameStart) (*procs.Proc, error)

// SetOpenGame chooses who starts the game; nil means this process.
func (l *Launcher) SetOpenGame(f OpenGame) {
	l.mu.Lock()
	l.openGame = f
	l.mu.Unlock()
}

// usesProton reports whether the game runs through Proton here.
func (l *Launcher) usesProton() bool { return runtime.GOOS == "linux" && l.GameCommand == nil }

// home is the user's home folder, where Steam is.
func (l *Launcher) home() string {
	if l.Home != "" {
		return l.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// gameStart returns how to open the game in dir.
func (l *Launcher) gameStart(dir string) (GameStart, error) {
	kind := l.world().Client
	exe := eqclient.Path(dir, eqclient.ExeName)
	if l.GameCommand != nil {
		program, args := l.GameCommand(dir)
		return GameStart{Program: program, Args: args, Dir: dir}, nil
	}
	if !l.usesProton() {
		return GameStart{Program: exe, Args: kind.Args, Dir: dir}, nil
	}
	s, ok := steam.Find(l.home())
	if !ok {
		return GameStart{}, steam.ErrNoSteam
	}
	l.mu.Lock()
	want := l.Settings.Proton
	l.mu.Unlock()
	tool, err := s.Choose(want)
	if err != nil {
		return GameStart{}, err
	}
	c, err := s.Command(tool, steam.Run{Exe: exe, Args: kind.Args, Prefix: l.Paths.Proton(), Overrides: kind.Overrides, Beside: l.GamesRunning() > 0})
	if err != nil {
		return GameStart{}, err
	}
	return GameStart{Program: c.Program, Args: c.Args, Dir: dir, Env: c.Env, Log: filepath.Join(l.Paths.Logs(), gameLog)}, nil
}

const gameLog = "game.log"

// endWine ends what is left of the last game in the world's Wine prefix, unless
// a game is open. l.wineMu keeps it from meeting one that opens right now.
func (l *Launcher) endWine() {
	if !l.usesProton() || l.GamesRunning() > 0 {
		return
	}
	// Wine's helpers stay for a moment after every game; only a game that
	// lost its Proton is worth a line.
	if slices.Contains(procs.EndWine(filepath.Join(l.Paths.Proton(), "pfx"), 5*time.Second), eqclient.ExeName) {
		l.logf("Closed EverQuest, which was left from the last session.")
	}
}

// Protons lists the Proton versions Steam has, best first (Linux).
func (l *Launcher) Protons() []steam.Tool {
	if !l.usesProton() {
		return nil
	}
	if s, ok := steam.Find(l.home()); ok {
		return s.Protons()
	}
	return nil
}

// CheckGame reports why the game could not be opened on this computer, or nil:
// on Linux it needs Steam and a Proton. It is asked before the server starts,
// so the player does not wait for that first.
func (l *Launcher) CheckGame() error {
	if !l.usesProton() {
		return nil
	}
	if _, err := l.gameStart(l.ClientDir()); err != nil {
		return err
	}
	return os.MkdirAll(l.Paths.Proton(), 0o755)
}

// prepareDirectX puts Microsoft's D3DX files beside eqgame.exe, where the game
// finds them before Wine's. Without them the game opens, but characters may
// not move or show, so a failed download is a warning: the player may be
// offline.
func (l *Launcher) prepareDirectX(ctx context.Context, dir string) error {
	if !l.usesProton() {
		return nil
	}
	need := []string{}
	for _, name := range l.world().Client.DirectX {
		if !eqclient.Has(dir, name) {
			need = append(need, name)
		}
	}
	if len(need) == 0 {
		return nil
	}
	store := l.Paths.DirectX()
	if len(directx.Missing(store, need)) > 0 {
		l.status("Getting DirectX from Microsoft (once, 96 MB)")
	}
	// Offline, every Play comes through here: the tries are close together.
	dl := &fetch.Downloader{HTTP: &http.Client{}, UserAgent: buildinfo.UserAgent(), Backoff: 500 * time.Millisecond}
	err := directx.Ensure(ctx, store, need, func(ctx context.Context, url, dest, sum string, size int64) error {
		return dl.File(ctx, url, dest, sum, size, l.progress)
	})
	l.progress(-1, 0)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.logf("Could not add %s to the game folder (%v). The game may show no characters; the next Play tries again.", strings.Join(need, " and "), err)
		return nil
	}
	led, err := l.ledger(dir)
	if err != nil {
		return err
	}
	for _, name := range need {
		if err := permissionHint(eqclient.InstallFile(dir, name, filepath.Join(store, name), led), dir); err != nil {
			return err
		}
	}
	l.logf("Added Microsoft's %s to the game folder.", strings.Join(need, " and "))
	return nil
}

// prepareDisplay sets the screen size the first time a game folder is
// prepared on a Steam Deck. The player's own changes are kept after that.
func (l *Launcher) prepareDisplay(dir string, led *eqclient.Ledger) error {
	cs := &l.installed.Client
	kind := l.world().Client
	if !cs.DisplaySet && steam.Deck() {
		if _, err := eqclient.Configure(dir, "eqclient.ini", kind.Display(1280, 800), led); err != nil {
			return err
		}
		l.logf("Set the game to the Steam Deck's screen, 1280 by 800.")
	}
	cs.DisplaySet = true
	if len(kind.Defaults) > 0 {
		if _, err := eqclient.Configure(dir, "eqclient.ini", kind.Defaults, led); err != nil {
			return err
		}
	}
	return nil
}

// closeGames ends the game programs that run from the game folder. Under
// Proton the program the launcher started is only a parent of the game.
func (l *Launcher) closeGames() int {
	dir := l.ClientDir()
	if dir == "" {
		return 0
	}
	ended, err := procs.KillUnder(dir, []string{eqclient.ExeName})
	if err != nil {
		l.logf("Could not close the game: %v", err)
	}
	return len(ended)
}

var errGameLeft = errors.New("EverQuest closed right after it opened")

// closedEarly explains a game that did not stay open.
func (l *Launcher) closedEarly(code int) error {
	if l.usesProton() {
		return fmt.Errorf("%w (exit code %d). What Proton said is in logs/%s, on the Logs page", errGameLeft, code, gameLog)
	}
	return fmt.Errorf("%w (%s). Check the game folder under Settings → Client; details are on the Logs page", errGameLeft, exitText(code))
}
