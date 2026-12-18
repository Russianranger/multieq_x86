package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// DefaultClientSearchRoots are the usual places a RoF2 client is kept.
func DefaultClientSearchRoots() []string {
	var roots []string
	for _, d := range []string{"C", "D", "E", "F"} {
		roots = append(roots, d+`:\`)
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "PUBLIC"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, v)
		}
	}
	if v := os.Getenv("ProgramFiles(x86)"); v != "" {
		roots = append(roots, filepath.Join(v, "Steam", "steamapps", "common"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, sub := range []string{"Desktop", "Documents", "Downloads", "Games", ""} {
			roots = append(roots, filepath.Join(home, sub))
		}
	}
	return roots
}

// ClientCandidate is a game folder found on this PC.
type ClientCandidate struct {
	Dir  string `json:"dir"`
	RoF2 bool   `json:"rof2"`
}

// FindClientFolders looks for EverQuest game folders in the usual places.
// Rain of Fear 2 folders come first.
func (l *Launcher) FindClientFolders() []ClientCandidate {
	roots := l.ClientSearchRoots
	if roots == nil {
		roots = DefaultClientSearchRoots()
	}
	var rof2, other []ClientCandidate
	for _, d := range eqclient.FindClients(roots) {
		if eqclient.IsRoF2(d) {
			rof2 = append(rof2, ClientCandidate{Dir: d, RoF2: true})
		} else {
			other = append(other, ClientCandidate{Dir: d})
		}
	}
	return append(rof2, other...)
}

// ensureClientDir makes sure a valid game folder is set, finding or asking for one.
func (l *Launcher) ensureClientDir() error {
	if eqclient.Validate(l.Settings.ClientDir) == nil {
		return nil
	}
	l.status("Looking for the EverQuest game folder")
	roots := l.ClientSearchRoots
	if roots == nil {
		roots = DefaultClientSearchRoots()
	}
	found := eqclient.FindClients(roots)
	var rof2 []string
	for _, d := range found {
		if eqclient.IsRoF2(d) {
			rof2 = append(rof2, d)
		}
	}
	if len(rof2) > 0 {
		found = rof2 // other EverQuest versions cannot play on this server
	}
	var dir string
	if len(rof2) == 1 && l.Settings.ClientDir == "" {
		dir = rof2[0]
		l.logf("Found the game in %s.", dir)
	} else {
		dir = l.UI.PickClientFolder(found)
		if dir == "" {
			return fmt.Errorf("no game folder was chosen. Choose the folder that contains eqgame.exe (Settings, Client) and try again")
		}
	}
	if err := eqclient.Validate(dir); err != nil {
		return err
	}
	return l.setClientDir(dir)
}

// SetClientDir changes the game folder (from the "Game folder" button).
func (l *Launcher) SetClientDir(dir string) error {
	if err := eqclient.Validate(dir); err != nil {
		return err
	}
	return l.setClientDir(dir)
}

// ledger opens the record of changed files of the game folder dir. Each
// folder has its own, so originals never cross between folders.
func (l *Launcher) ledger(dir string) (*eqclient.Ledger, error) {
	return eqclient.FolderLedger(l.Paths.ClientBackup(), dir)
}

func files(n int) string { return plural(n, "file") }

// migrateLedger moves the single record of changed files that MultiEQ 0.2
// and older kept to the folder it was made for: the one in installed.json,
// read before anything changes it.
func (l *Launcher) migrateLedger() {
	note, err := eqclient.MigrateLegacyLedger(l.Paths.ClientBackup(), l.installed.Client.Dir)
	switch {
	case err != nil:
		l.logf("Could not move the record of changed game files: %v", err)
	case note != "":
		l.logf("%s", note)
	}
}

func (l *Launcher) gameRunningIn(dir string) bool {
	list, _ := procs.List([]string{eqclient.ExeName})
	for _, p := range list {
		if p.Path != "" && strings.EqualFold(filepath.Dir(p.Path), filepath.Clean(dir)) {
			return true
		}
	}
	return false
}

// permissionHint explains the usual reason Windows refuses changes in the game
// folder: it is under Program Files.
func permissionHint(err error, dir string) error {
	if err != nil && errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("Windows did not allow changes in %s (%w). Copy the EverQuest folder somewhere outside Program Files, "+
			"for example C:\\Games\\EverQuest, and choose that folder with \"Game folder\"", dir, err)
	}
	return err
}

// prepareClientProgram patches eqgame.exe and copies the add-on files. It runs
// before the server starts so a wrong game folder is reported quickly.
func (l *Launcher) prepareClientProgram(ctx context.Context) error {
	if err := permissionHint(l.prepareClientProgramIn(l.Settings.ClientDir), l.Settings.ClientDir); err != nil {
		return err
	}
	l.applyAddon(ctx)
	return nil
}

func (l *Launcher) prepareClientProgramIn(dir string) error {
	cs := &l.installed.Client
	if !strings.EqualFold(filepath.Clean(cs.Dir), filepath.Clean(dir)) {
		cs.Dir = dir
		cs.ExePatchedSHA, cs.OverlaySHA, cs.ExportedFor, cs.EqhostTarget = "", "", "", ""
		cs.LoNDataCopied, cs.XMLWarningFixed = false, false
	}
	led, err := l.ledger(dir)
	if err != nil {
		return err
	}
	needs, err := eqclient.ExeNeedsWork(dir)
	if err != nil {
		return err
	}
	if needs && l.gameRunningIn(dir) {
		return fmt.Errorf("EverQuest is running from %s and its eqgame.exe still needs preparing. Close it and press Play again", dir)
	}
	res, err := eqclient.PrepareExe(dir, led)
	if err != nil {
		return err
	}
	if res.Note != "" && (res.Changed || cs.ExePatchedSHA != res.SHA256) {
		l.logf("%s.", strings.ToUpper(res.Note[:1])+res.Note[1:])
	}
	cs.ExePatchedSHA = res.SHA256

	overlay := l.installed.Components[pack.CompClient]
	_, dllErr := os.Stat(filepath.Join(dir, "dinput8.dll"))
	if overlay.SHA256 != "" && (cs.OverlaySHA != overlay.SHA256 || dllErr != nil) {
		n, err := eqclient.InstallOverlay(dir, l.Paths.ClientOverlay(), led)
		if err != nil {
			return err
		}
		cs.OverlaySHA = overlay.SHA256
		l.logf("Copied %d add-on files into the game folder.", n)
	}
	if l.Settings.SilenceXMLWarning && !cs.XMLWarningFixed {
		if changed, err := eqclient.SilenceXMLWarning(dir, led); err != nil {
			l.logf("Could not turn off the UI-file warning: %v", err)
		} else {
			cs.XMLWarningFixed = true
			if changed {
				l.logf("Turned off the \"XML files are not compatible\" warning.")
			}
		}
	}
	return l.saveInstalled()
}

// prepareClientData exports the spell and skill files from the database into
// the game folder, points the game at this server and copies the card game data.
func (l *Launcher) prepareClientData(ctx context.Context, force bool) error {
	return permissionHint(l.prepareClientDataIn(ctx, l.Settings.ClientDir, force), l.Settings.ClientDir)
}

func (l *Launcher) prepareClientDataIn(ctx context.Context, dir string, force bool) error {
	cs := &l.installed.Client
	led, err := l.ledger(dir)
	if err != nil {
		return err
	}
	missing := false
	for _, f := range eqclient.DataFiles {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			missing = true
		}
	}
	if force || missing || cs.ExportedFor != l.manifest.Version {
		lay := l.layout()
		// The export tool writes into server\export but cannot create it.
		os.RemoveAll(lay.Export())
		if err := os.MkdirAll(lay.Export(), 0o755); err != nil {
			return err
		}
		if err := l.runTool(ctx, eqemu.ExportStep(), nil); err != nil {
			return err
		}
		if err := eqclient.CopyDataFiles(lay.Export(), dir, led); err != nil {
			return err
		}
		cs.ExportedFor = l.manifest.Version
		l.logf("Updated the spell and skill files in the game folder.")
	}
	host := l.Settings.WorldAddress
	if host == "" {
		host = "127.0.0.1"
	}
	target := fmt.Sprintf("%s:%d", host, l.manifest.Server.LoginPort)
	eqhost := filepath.Join(dir, "eqhost.txt")
	if data, err := os.ReadFile(eqhost); err != nil || !strings.Contains(string(data), "Host="+target) {
		if err := eqclient.WriteEqhost(dir, host, l.manifest.Server.LoginPort, led); err != nil {
			return err
		}
		l.logf("Pointed the game at this server (%s).", target)
	}
	cs.EqhostTarget = target
	if _, err := os.Stat(filepath.Join(l.layout().LoNData(), "archetypes", "storage.dat")); err != nil {
		copied, err := eqclient.CopyLoNData(dir, l.Paths.Server())
		switch {
		case err != nil:
			l.logf("Could not copy the Legends of Norrath card data: %v", err)
		case copied:
			cs.LoNDataCopied = true
			l.logf("Copied the Legends of Norrath card data to the server.")
		}
	}
	return l.saveInstalled()
}

// RestoreClient puts back every game file the launcher changed.
func (l *Launcher) RestoreClient() (msg string, err error) {
	err = l.Do(context.Background(), "Restoring the original game files", func(context.Context) error {
		if l.ServersRunning() || l.GamesRunning() > 0 {
			return fmt.Errorf("stop the server and close the game first")
		}
		dir := l.Settings.ClientDir
		if dir == "" {
			return fmt.Errorf("no game folder is set")
		}
		if l.gameRunningIn(dir) {
			return fmt.Errorf("EverQuest is running from %s; close it first", dir)
		}
		led, err := l.ledger(dir)
		if err != nil {
			return err
		}
		restored, removed, err := led.Restore(dir)
		if err != nil {
			return err
		}
		l.installed.Client = state.ClientState{Dir: dir}
		_ = l.saveInstalled()
		if restored+removed == 0 {
			msg = fmt.Sprintf("MultiEQ has not changed any files in %s.", dir)
		} else {
			msg = fmt.Sprintf("Restored %s and removed %s in %s.", files(restored), files(removed)+" it had added", dir)
		}
		for _, other := range eqclient.ChangedFolders(l.Paths.ClientBackup(), dir) {
			msg += fmt.Sprintf(" MultiEQ also changed %s in %s; choose that folder as the game folder to restore it.", files(other.Files), other.Dir)
		}
		l.logf("%s", msg)
		return nil
	})
	return msg, err
}

// PrepareClient patches and fills the game folder without opening the game.
// The spell files come from the database, so they are written now only when
// the server runs; otherwise at the next start.
func (l *Launcher) PrepareClient(ctx context.Context) error {
	return l.Do(ctx, "Preparing the game folder", func(ctx context.Context) error {
		if err := l.ensureClientDir(); err != nil {
			return err
		}
		if l.manifest == nil || !l.complete(l.manifest) {
			if err := l.preparePack(ctx); err != nil {
				return err
			}
		}
		if err := l.prepareClientProgram(ctx); err != nil {
			return err
		}
		if l.ServersRunning() {
			return l.prepareClientData(ctx, false)
		}
		l.status("The game folder is prepared; the spell files are added when the server starts")
		return nil
	})
}

// StartClient opens another EverQuest window. The server must be running.
func (l *Launcher) StartClient(ctx context.Context) error {
	return l.Do(ctx, "Opening EverQuest", func(ctx context.Context) error {
		if !l.ServersRunning() {
			return errors.New("start the server first, or press Play to start both")
		}
		if err := l.ensureClientDir(); err != nil {
			return err
		}
		if err := l.prepareClientProgram(ctx); err != nil {
			return err
		}
		if err := l.prepareClientData(ctx, false); err != nil {
			return err
		}
		return l.startGame()
	})
}

// StopClient closes every EverQuest window the launcher opened.
func (l *Launcher) StopClient() int {
	l.mu.Lock()
	games := append([]*procs.Proc(nil), l.games...)
	l.mu.Unlock()
	n := 0
	for _, g := range games {
		if !g.Exited() {
			g.Kill()
			n++
		}
	}
	l.changed()
	return n
}

// FocusGame brings an open EverQuest window to the front.
func (l *Launcher) FocusGame() bool {
	for _, pid := range l.GamePIDs() {
		if procs.Focus(pid) {
			return true
		}
	}
	return false
}

// gameCommand returns the program and arguments that open the game.
func (l *Launcher) gameCommand(dir string) (string, []string) {
	if l.GameCommand != nil {
		return l.GameCommand(dir)
	}
	return filepath.Join(dir, eqclient.ExeName), []string{"patchme"}
}

// startGame opens EverQuest, already pointed at this server.
func (l *Launcher) startGame() error {
	dir := l.Settings.ClientDir
	exe, args := l.gameCommand(dir)
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("%s is missing", exe)
	}
	l.status("Opening EverQuest")
	g, err := procs.Start(procs.Spec{Name: "EverQuest", Path: exe, Args: args, Dir: dir, Visible: true})
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.games = append(l.games, g)
	l.mu.Unlock()
	l.changed()
	// A game that cannot run (a missing or wrong DLL, a damaged file) closes
	// within moments of opening; say so rather than "EverQuest is open".
	settle := l.GameSettle
	if settle == 0 {
		settle = 3 * time.Second
	}
	select {
	case <-g.Done():
		if code := g.ExitCode(); code != 0 {
			go l.stopAfterGame(g)
			return fmt.Errorf("EverQuest closed right after it opened (%s). Check the game folder under Settings → Client; details are on the Logs page", exitText(code))
		}
	case <-time.After(settle):
	}
	l.logf("EverQuest is open. At the login screen, type any account name and password: the first login creates the account.")
	l.status("EverQuest is running")
	go l.stopAfterGame(g)
	return nil
}

// stopAfterGame stops the server once the last game window closes (when the
// setting says so). A task that is still running, such as an editor query,
// is waited for rather than skipped.
func (l *Launcher) stopAfterGame(g *procs.Proc) {
	<-g.Done()
	l.changed()
	time.Sleep(2 * time.Second)
	for i := 0; i < 300; i++ {
		l.mu.Lock()
		stopWithGame := l.Settings.StopServersWithGame
		l.mu.Unlock()
		if l.GamesRunning() > 0 || !stopWithGame || !l.ServersRunning() {
			return
		}
		if !l.Busy() {
			if i == 0 || l.ServerState() == Running {
				l.logf("The game was closed; stopping the server.")
			}
			err := l.StopServer(context.Background())
			if err == nil {
				return
			}
			if !errors.Is(err, ErrBusy) {
				l.logf("%v", err)
				return
			}
		}
		time.Sleep(time.Second)
	}
}
