package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/msvc"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func (s *Server) routes(mux *http.ServeMux) {
	mux.Handle("GET /", s.files)
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.Info.Version})
	})
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/selftest", func(w http.ResponseWriter, r *http.Request) {
		var rep SelfTestReport
		if s.SelfTest == nil || !readJSON(w, r, &rep) {
			if s.SelfTest == nil {
				http.NotFound(w, r)
			}
			return
		}
		s.SelfTest(rep)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.state())
	})
	mux.HandleFunc("GET /api/log", s.recentLog)
	mux.HandleFunc("POST /api/cancel", func(w http.ResponseWriter, r *http.Request) {
		if s.L().Critical() {
			writeError(w, http.StatusConflict, errors.New("this step cannot be interrupted safely; it will finish shortly"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"cancelled": s.CancelTask()})
	})

	// Tasks that take a while run in the background; the window follows them
	// through events and gets a result when they end.
	run := func(w http.ResponseWriter, title string, fn func(ctx context.Context) (string, error)) {
		seq, ok := s.reserveTask()
		if !ok {
			writeError(w, http.StatusConflict, launch.ErrBusy)
			return
		}
		go func() {
			msg, err := fn(context.Background())
			s.releaseTask()
			s.finish(seq, title, msg, err)
		}()
		// The task's result will have this number.
		writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "seq": seq})
	}
	task := func(path, title string, fn func(ctx context.Context, body []byte) (string, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			run(w, title, func(ctx context.Context) (string, error) { return fn(ctx, body) })
		})
	}
	// f is a method of the launcher; which launcher is looked up at each call,
	// since the window can switch worlds.
	none := func(f func(*launch.Launcher, context.Context) error, msg string) func(context.Context, []byte) (string, error) {
		return func(ctx context.Context, _ []byte) (string, error) { return msg, f(s.L(), ctx) }
	}
	// Play takes the account to make first, for a world whose login server
	// does not (snapshot.world.needsLogin). What is wrong with its name or
	// password is answered at once, so the window can keep its form open.
	mux.HandleFunc("POST /api/play", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Login *struct {
				Name     string `json:"name"`
				Password string `json:"password"`
			} `json:"login"`
		}
		if r.ContentLength != 0 && !readJSON(w, r, &req) {
			return
		}
		if req.Login != nil {
			if err := s.L().CheckLogin(req.Login.Name, req.Login.Password); err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
		}
		run(w, "Play", func(ctx context.Context) (string, error) {
			if s.L().ClientDir() == "" {
				return "", errors.New("choose your EverQuest game folder first (Settings → Client)")
			}
			if req.Login == nil {
				if err := s.L().Play(ctx); err != nil {
					return "", err
				}
				return "EverQuest is opening. " + s.L().LoginAdvice(), nil
			}
			name := strings.TrimSpace(req.Login.Name)
			if err := s.L().PlayAs(ctx, name, req.Login.Password); err != nil {
				return "", err
			}
			return "EverQuest is opening. At the login screen, sign in as " + name + ".", nil
		})
	})
	task("/api/server/start", "Start server", none((*launch.Launcher).StartServer, "The server is running."))
	// Stop, restart and update refuse while EverQuest is open unless the
	// window asked the player first and sends force.
	task("/api/server/stop", "Stop server", func(ctx context.Context, body []byte) (string, error) {
		rep, err := s.L().Stop(ctx, forced(body))
		return stopped(rep, err, "The server and its database are stopped.")
	})
	task("/api/server/restart", "Restart server", func(ctx context.Context, body []byte) (string, error) {
		rep, err := s.L().Restart(ctx, forced(body))
		return stopped(rep, err, "The server restarted.")
	})
	task("/api/client/start", "Start the game", none((*launch.Launcher).StartClient, "EverQuest is starting."))
	task("/api/client/prepare", "Prepare the game folder", none((*launch.Launcher).PrepareClient, "The game folder is ready."))
	task("/api/client/restore", "Restore the game files", func(context.Context, []byte) (string, error) {
		return s.L().RestoreClient()
	})
	task("/api/client/carddata", "Copy card data", none((*launch.Launcher).CopyCardData, "The Legends of Norrath card data was copied to the server."))
	task("/api/update/install", "Install the update", func(ctx context.Context, body []byte) (string, error) {
		return "The newest server files are installed.", s.L().InstallUpdate(ctx, forced(body))
	})
	task("/api/world/new", "Start a new world", none((*launch.Launcher).StartNewWorld, "The next start loads a new starter world."))
	task("/api/pack/install", "Install the server files", func(ctx context.Context, body []byte) (string, error) {
		var req struct{ Full bool }
		json.Unmarshal(body, &req)
		if req.Full {
			return "Every server file was downloaded and replaced.", s.L().InstallPack(ctx, true)
		}
		return "The server files are installed.", s.L().InstallPack(ctx, false)
	})
	task("/api/db/open", "Open the database", none((*launch.Launcher).OpenDatabase, "The database is running for maintenance; it stops by itself when it is not used."))
	task("/api/db/close", "Stop the database", none((*launch.Launcher).CloseDatabase, "The database is stopped."))
	task("/api/backups/now", "Back up now", func(ctx context.Context, _ []byte) (string, error) {
		name, err := s.L().BackupNow(ctx)
		return "Saved " + name + ".", err
	})
	task("/api/backups/restore", "Restore a backup", func(ctx context.Context, body []byte) (string, error) {
		var req struct{ Name string }
		if err := json.Unmarshal(body, &req); err != nil {
			return "", err
		}
		return "Restored " + req.Name + ". Start the server to use it.", s.L().RestoreBackup(ctx, req.Name)
	})
	task("/api/db/import", "Import a database", func(ctx context.Context, body []byte) (string, error) {
		var req struct {
			Path    string
			Replace bool
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return "", err
		}
		msg := "Imported. Start the server to use it."
		if s.L().Snapshot().World.OwnLogins {
			// The login server stores passwords with a key of each install.
			msg += " Accounts from another device need a new password here first: Customize → Players → Set new password."
		}
		return msg, s.L().ImportDatabaseFile(ctx, req.Path, req.Replace)
	})
	task("/api/repair/shared-memory", "Rebuild shared memory", none((*launch.Launcher).RebuildSharedMemory, "Shared memory was rebuilt."))
	task("/api/repair/migrations", "Run database updates", none((*launch.Launcher).RerunDatabaseUpdates, "The database updates ran."))
	task("/api/repair/leftovers", "Close leftover programs", none((*launch.Launcher).CloseLeftovers, "Leftover server programs were closed."))
	task("/api/repair/nektulos", "Nektulos map fix", func(ctx context.Context, body []byte) (string, error) {
		var req struct{ Apply bool }
		if err := json.Unmarshal(body, &req); err != nil {
			return "", err
		}
		msg := "The original Nektulos maps are back."
		if req.Apply {
			msg = "The Nektulos map fix is applied; it takes effect when the zone next starts."
		}
		return msg, s.L().NektulosFix(ctx, req.Apply)
	})

	task("/api/addon/fetch", "Get the add-on source", none((*launch.Launcher).FetchAddonSource, "The client add-on source is ready; choose your switches and build."))
	task("/api/addon/build", "Build the client add-on", func(ctx context.Context, body []byte) (string, error) {
		var req struct {
			AcceptLicense bool `json:"acceptLicense"`
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				return "", err
			}
		}
		b, err := s.L().BuildAddon(ctx, req.AcceptLicense)
		if err != nil {
			return "", err
		}
		msg := fmt.Sprintf("Built dinput8.dll with %s changed", plural(len(b.Changed), "switch", "switches"))
		if s.L().AddonView().Installed {
			return msg + " and put it in the game folder.", nil
		}
		return msg + ". It goes into the game folder at the next Play.", nil
	})
	task("/api/addon/server", "Use the server's add-on", none((*launch.Launcher).UseServerAddon, "The game folder has the server's client add-on again."))
	task("/api/app/update", "Update MultiEQ", func(ctx context.Context, _ []byte) (string, error) { return s.updateApp(ctx) })

	// Quick calls answer directly.
	mux.HandleFunc("POST /api/client/stop", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]int{"closed": s.L().StopClient()})
	})
	mux.HandleFunc("POST /api/client/focus", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"focused": s.L().FocusGame()})
	})
	mux.HandleFunc("GET /api/client/candidates", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"folders": nonNil(s.L().FindClientFolders())})
	})
	// The system's own folder dialog, where there is one: it opens on top in
	// Game Mode, where the window's browser may not be there.
	mux.HandleFunc("POST /api/client/pick", func(w http.ResponseWriter, r *http.Request) {
		if s.PickFolder == nil {
			writeError(w, http.StatusNotImplemented, errors.New("this system has no folder dialog; type the folder or browse to it"))
			return
		}
		start := s.L().ClientDir()
		dir, err := s.PickFolder(r.Context(), "Choose the folder with eqgame.exe ("+s.L().Snapshot().World.ClientName+")", start)
		reply(w, map[string]string{"dir": dir}, err)
	})
	mux.HandleFunc("POST /api/steam/add", func(w http.ResponseWriter, r *http.Request) {
		if s.AddToSteam == nil {
			writeError(w, http.StatusNotImplemented, errors.New("only the Linux launcher adds itself to Steam"))
			return
		}
		note, err := s.AddToSteam(s.L().Snapshot().World.ID)
		reply(w, map[string]string{"note": note}, err)
	})
	// The launcher itself, with the window it needs in Game Mode. Without the
	// window, it is downloaded there.
	task("/api/steam/launcher", "Add MultiEQ to Steam", func(ctx context.Context, _ []byte) (string, error) {
		if s.AddToSteam == nil || s.GameModeWindow == nil {
			return "", errors.New("only the Linux launcher adds itself to Steam")
		}
		var note string
		var late error
		err := s.L().Do(ctx, "Adding MultiEQ to Steam", func(ctx context.Context) (err error) {
			s.L().Status("Downloading the window for Game Mode")
			if late = s.GameModeWindow(ctx, s.L().Progress); ctx.Err() != nil {
				return ctx.Err()
			}
			note, err = s.AddToSteam("")
			return err
		})
		if err == nil && late != nil {
			err = &Warning{note + " Its window for Game Mode is not here yet, so the first start there downloads it: " + late.Error() + "."}
		}
		return note, err
	})
	mux.HandleFunc("GET /api/client/check", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, s.L().CheckGame())
	})
	mux.HandleFunc("GET /api/worlds", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"worlds": s.worlds()})
	})
	mux.HandleFunc("POST /api/world/select", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		if !readJSON(w, r, &req) {
			return
		}
		err := s.SwitchWorld(r.Context(), req.ID)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("GET /api/proton", func(w http.ResponseWriter, r *http.Request) {
		type tool struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		var list []tool
		for _, t := range s.L().Protons() {
			list = append(list, tool{t.ID, t.Name})
		}
		writeJSON(w, http.StatusOK, map[string]any{"versions": nonNil(list)})
	})
	// The account to sign in with, for a world that does not make one at the
	// first login (TAKP).
	mux.HandleFunc("POST /api/players/login", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name     string `json:"name"`
			Password string `json:"password"`
			Reset    bool   `json:"reset"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		err := s.L().SaveLogin(ctx, req.Name, req.Password, req.Reset)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	s.runnerRoutes(mux)
	mux.HandleFunc("POST /api/client/folder", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Dir string }
		if !readJSON(w, r, &req) {
			return
		}
		if s.L().GamesRunning() > 0 {
			writeError(w, http.StatusConflict, errors.New("close EverQuest before changing the game folder"))
			return
		}
		if err := s.L().SetClientDir(strings.TrimSpace(req.Dir)); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		s.markDirty()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/app/check", func(w http.ResponseWriter, r *http.Request) {
		if s.Updater == nil {
			writeError(w, http.StatusNotImplemented, errors.New("this copy of MultiEQ cannot update itself"))
			return
		}
		writeJSON(w, http.StatusOK, s.CheckAppUpdate(r.Context()))
	})
	mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.L().CheckForUpdate(r.Context()))
	})
	mux.HandleFunc("GET /api/backups", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.L().Backups()
		reply(w, map[string]any{"backups": nonNil(list), "folder": s.L().Paths.Backups()}, err)
	})
	mux.HandleFunc("POST /api/backups/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name string }
		if !readJSON(w, r, &req) {
			return
		}
		err := s.L().DeleteBackup(r.Context(), req.Name)
		s.markDirty()
		if errors.Is(err, launch.ErrBusy) {
			writeError(w, http.StatusConflict, errors.New("a task is running; delete the backup when it has finished"))
			return
		}
		reply(w, map[string]bool{"ok": true}, err)
	})
	// Before a restore or an import the window shows what the file holds.
	mux.HandleFunc("POST /api/backups/inspect", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Name string }
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		info, err := s.L().InspectBackup(ctx, req.Name)
		reply(w, info, err)
	})
	mux.HandleFunc("POST /api/db/inspect", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if !readJSON(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		info, err := s.L().InspectDatabaseFile(ctx, req.Path)
		reply(w, info, err)
	})
	mux.HandleFunc("POST /api/ui/prefs", func(w http.ResponseWriter, r *http.Request) {
		var req state.UIPrefs
		if !readJSON(w, r, &req) {
			return
		}
		err := s.L().SetUIPrefs(req)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("POST /api/result/ack", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Seq int64 }
		if !readJSON(w, r, &req) {
			return
		}
		s.AckResult(req.Seq)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/rules", func(w http.ResponseWriter, r *http.Request) {
		set, _ := strconv.Atoi(r.URL.Query().Get("set"))
		v, err := s.L().Rules(r.Context(), set)
		reply(w, v, err)
	})
	mux.HandleFunc("POST /api/rules", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Set    int               `json:"set"`
			Values map[string]string `json:"values"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		n, err := s.L().SaveRules(r.Context(), req.Set, req.Values)
		reply(w, map[string]any{"saved": n, "pendingRestart": s.L().ServersRunning()}, err)
	})
	mux.HandleFunc("POST /api/sql", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
			Write bool   `json:"write"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		res, err := s.L().RunSQL(r.Context(), req.Query, req.Write)
		reply(w, res, err)
	})
	mux.HandleFunc("GET /api/tables", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.L().Tables(r.Context())
		reply(w, map[string]any{"tables": nonNil(t)}, err)
	})
	mux.HandleFunc("GET /api/tables/rows", func(w http.ResponseWriter, r *http.Request) {
		off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		res, err := s.L().TableRows(r.Context(), r.URL.Query().Get("table"), off)
		reply(w, res, err)
	})
	mux.HandleFunc("GET /api/players", func(w http.ResponseWriter, r *http.Request) {
		a, c, err := s.L().Players(r.Context())
		reply(w, map[string]any{"accounts": nonNil(a), "characters": nonNil(c)}, err)
	})
	mux.HandleFunc("POST /api/players/status", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int `json:"id"`
			Status int `json:"status"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		reply(w, map[string]bool{"ok": true}, s.L().SetAccountStatus(r.Context(), req.ID, req.Status))
	})
	mux.HandleFunc("GET /api/logs", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.L().LogFiles()
		reply(w, map[string]any{"files": nonNil(list)}, err)
	})
	mux.HandleFunc("GET /api/logs/view", func(w http.ResponseWriter, r *http.Request) {
		max, _ := strconv.ParseInt(r.URL.Query().Get("max"), 10, 64)
		if max <= 0 || max > 4<<20 {
			max = 256 << 10
		}
		text, err := s.L().LogTail(r.URL.Query().Get("name"), max)
		reply(w, map[string]string{"text": text}, err)
	})
	mux.HandleFunc("POST /api/logs/export", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.L().ExportLogs(s.Info.Version)
		if err == nil && s.Open != nil {
			_ = s.Open(s.L().Paths.Exports())
		}
		reply(w, map[string]string{"path": path}, err)
	})
	// A help report: what went wrong and the end of the recent logs, cleaned
	// of passwords and the Windows user name. The window offers to open its
	// folder; nothing is sent anywhere.
	mux.HandleFunc("POST /api/help/report", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Problem string }
		if !readJSON(w, r, &req) {
			return
		}
		if len(req.Problem) > 2000 {
			req.Problem = req.Problem[:2000]
		}
		path, err := s.L().ExportReport(launch.ReportOptions{Version: s.Info.Version, Problem: req.Problem})
		reply(w, map[string]string{"path": path, "name": filepath.Base(path)}, err)
	})
	// Find my character: the last known list, or read now when asked.
	mux.HandleFunc("POST /api/players/lookup", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		sum, err := s.L().LookUpPlayers(ctx)
		s.markDirty()
		reply(w, sum, err)
	})
	mux.HandleFunc("POST /api/logs/clean", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Days int `json:"days"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if req.Days < 1 {
			req.Days = 14
		}
		n, err := s.L().CleanLogs(time.Duration(req.Days) * 24 * time.Hour)
		reply(w, map[string]int{"removed": n}, err)
	})
	mux.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var req launch.SettingsUpdate
		if !readJSON(w, r, &req) {
			return
		}
		err := s.L().UpdateSettings(req)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("GET /api/addon", func(w http.ResponseWriter, r *http.Request) {
		v := s.L().AddonView()
		if v.Options == nil {
			v.Options = []launch.AddonOption{}
		}
		writeJSON(w, http.StatusOK, v)
	})
	mux.HandleFunc("GET /api/addon/license", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		lic, err := s.L().AddonLicense(ctx)
		if err == nil {
			if u, perr := url.Parse(lic); perr != nil || u.Scheme != "https" || u.Host == "" {
				err = errors.New("Microsoft's channel file gave an unexpected license address")
			}
		}
		reply(w, map[string]string{"url": lic, "size": msvc.SizeHint}, err)
	})
	mux.HandleFunc("POST /api/addon/options", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Values map[string]bool `json:"values"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		err := s.L().SetAddonOptions(req.Values)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("POST /api/addon/source", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Dir string `json:"dir"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		err := s.L().SetAddonSource(req.Dir)
		s.markDirty()
		reply(w, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("GET /api/fs", s.browse)
	mux.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			What string `json:"what"`
			Tell bool   `json:"tell"` // only say where it is
		}
		if !readJSON(w, r, &req) {
			return
		}
		p := s.L().Paths
		dirs := map[string]string{"world": p.Data, "backups": p.Backups(), "logs": p.Logs(), "exports": p.Exports(),
			"server": p.Server(), "client": s.L().ClientDir()}
		dir, ok := dirs[req.What]
		if !ok || dir == "" {
			writeError(w, http.StatusBadRequest, errors.New("unknown folder"))
			return
		}
		if req.Tell {
			writeJSON(w, http.StatusOK, map[string]string{"path": dir})
			return
		}
		if s.Open == nil {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("open %s in File Explorer", dir))
			return
		}
		reply(w, map[string]string{"path": dir}, s.Open(dir))
	})
}

func (s *Server) recentLog(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	s.mu.Lock()
	var out []logLine
	for _, l := range s.logs {
		if l.Seq > after {
			out = append(out, l)
		}
	}
	s.mu.Unlock()
	if len(out) > 500 {
		out = out[len(out)-500:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": nonNil(out)})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, launch.ErrBusy) {
			code = http.StatusConflict
		}
		writeError(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// nonNil makes empty lists encode as [] rather than null.
func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// forced reads {"force":true}: the window asked the player before stopping
// the server under an open game.
func forced(body []byte) bool {
	var req struct{ Force bool }
	json.Unmarshal(body, &req)
	return req.Force
}

// stopped turns a stop report into the task's result.
func stopped(rep launch.StopReport, err error, done string) (string, error) {
	if err != nil {
		return "", err
	}
	if rep.Warn() {
		return "", &Warning{Msg: rep.Message(done)}
	}
	return rep.Message(done), nil
}
