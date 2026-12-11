//go:build windows

// Package ui is the launcher window: one big Launch button, a status line, a
// progress bar, a log, and a few small buttons. Plain Win32, no extra modules.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/launch"
)

const className = "MultiEQLauncherWindow"

const (
	idOK         = 1 // the Enter key
	idLaunch     = 101
	idStop       = 102
	idFolder     = 103
	idLogs       = 104
	idMore       = 105
	idMenuTest   = 201
	idMenuStop   = 202
	idMenuReset  = 203
	idMenuData   = 204
	idMenuAbout  = 205
	idMenuBackup = 206

	wmAppRequest    = wmApp + 1
	wmAppLaunchDone = wmApp + 2
	wmAppStopDone   = wmApp + 3

	timerID     = 1
	selfTestID  = 2
	selfTestEnd = 3
)

type pickRequest struct {
	found []string
	reply chan string
}

// Window is the launcher window. It implements launch.UI.
type Window struct {
	l     *launch.Launcher
	title string

	hwnd, header, status, progress, launchBtn uintptr
	folderInfo, serverInfo                    uintptr
	stopBtn, folderBtn, logsBtn, moreBtn, log uintptr
	fonts                                     []uintptr
	dpi                                       int

	mu          sync.Mutex
	pendingLogs []string
	statusText  string
	statusDirty bool
	progDone    int64
	progTotal   int64
	progDirty   bool
	launchErr   error

	// UI-thread state
	launching  bool
	stopping   bool
	closing    bool
	marquee    bool
	cancel     context.CancelFunc
	requests   chan pickRequest
	lastFolder string
	lastServer string
	selfTest   bool
	selfErr    error
}

var current *Window

// Run shows the window and runs until it is closed. It must be called from
// the main goroutine.
func Run(l *launch.Launcher, title string) error { return run(l, title, false) }

// SelfTest opens the window, feeds it status, progress and log lines the way a
// launch does, and closes it again. CI runs it to catch Win32 mistakes.
func SelfTest(l *launch.Launcher) error { return run(l, "MultiEQ self test", true) }

func run(l *launch.Launcher, title string, selfTest bool) error {
	runtime.LockOSThread()
	if !selfTest && !singleInstance() {
		return nil
	}
	w := &Window{l: l, title: title, requests: make(chan pickRequest, 1), selfTest: selfTest}
	current = w
	l.UI = w
	enableVisualStyles()
	setDPIAware()
	pCoInitializeEx.Call(0, 2) // apartment threaded, for the folder dialog
	icc := initCommonControlsEx{ICC: iccProgress | iccStandard}
	icc.Size = uint32(unsafe.Sizeof(icc))
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))

	inst, _, _ := pGetModuleHandleW.Call(0)
	cursor, _, _ := pLoadCursorW.Call(0, 32512) // IDC_ARROW
	icon, _, _ := pLoadIconW.Call(0, 32512)     // IDI_APPLICATION
	brush, _, _ := pGetSysColorBrush.Call(colorBtnFace)
	wc := wndClassEx{
		WndProc: syscall.NewCallback(wndProc), Instance: inst, Icon: icon, IconSm: icon, Cursor: cursor,
		Background: brush, ClassName: utf16(className),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassEx: %v", err)
	}
	w.dpi = screenDPI()
	style := uintptr(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren)
	rc := rect{0, 0, int32(w.px(600)), int32(w.px(470))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	width, height := rc.Right-rc.Left, rc.Bottom-rc.Top
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	x, y := (int32(sw)-width)/2, (int32(sh)-height)/3
	hwnd, _, err := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16(className))), uintptr(unsafe.Pointer(utf16(title))), style,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0, 0, inst, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx: %v", err)
	}
	w.hwnd = hwnd
	w.createControls(inst)
	pSetTimer.Call(hwnd, timerID, 150, 0)
	if selfTest {
		pSetTimer.Call(hwnd, selfTestID, 500, 0)
	}
	pShowWindow.Call(hwnd, swShow)
	pUpdateWindow.Call(hwnd)

	w.Status("Ready. Press Launch to start the server and the game.")
	w.Log(fmt.Sprintf("MultiEQ %s. Data folder: %s", buildinfo.Version, l.Paths.Data))

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if d, _, _ := pIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&m))); d != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return w.selfErr
}

// selfTestStep runs on the window thread during SelfTest.
func (w *Window) selfTestStep(id uintptr) {
	switch id {
	case selfTestID:
		pKillTimer.Call(w.hwnd, selfTestID)
		for name, h := range map[string]uintptr{"status": w.status, "progress": w.progress, "launch": w.launchBtn,
			"folder info": w.folderInfo, "server info": w.serverInfo, "stop": w.stopBtn, "folder": w.folderBtn,
			"logs": w.logsBtn, "more": w.moreBtn, "log": w.log} {
			if h == 0 {
				w.selfErr = fmt.Errorf("the %s control was not created", name)
			}
		}
		w.Status("Self test: status line")
		w.Progress(0, 0)
		w.tick()
		w.Progress(40, 100)
		for i := 0; i < 200; i++ {
			w.Log(fmt.Sprintf("self test log line %d with some text to wrap around the edge of the box", i))
		}
		w.tick()
		if n, _, _ := pGetWindowTextLengthW.Call(w.log); n < 1000 && w.selfErr == nil {
			w.selfErr = fmt.Errorf("the log box holds %d characters after 200 lines", n)
		}
		w.Progress(-1, 0)
		w.tick()
		pSetTimer.Call(w.hwnd, selfTestEnd, 300, 0)
	case selfTestEnd:
		pKillTimer.Call(w.hwnd, selfTestEnd)
		postMessage(w.hwnd, wmClose, 0, 0)
	}
}

func singleInstance() bool {
	_, _, err := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16(`Local\MultiEQ-Launcher`))))
	if errno, ok := err.(syscall.Errno); ok && errno == errAlreadyExt {
		if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(utf16(className))), 0); h != 0 {
			if iconic, _, _ := pIsIconic.Call(h); iconic != 0 {
				pShowWindow.Call(h, swRestore)
			}
			pSetForegroundWindow.Call(h)
		}
		return false
	}
	return true
}

// enableVisualStyles activates common controls 6 (themed buttons and progress
// bar) through a manifest written to the temp folder.
func enableVisualStyles() {
	const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency><dependentAssembly>
    <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
  </dependentAssembly></dependency>
</assembly>`
	path := filepath.Join(os.TempDir(), "multieq-common-controls.manifest")
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		return
	}
	ctx := actCtx{Source: utf16(path)}
	ctx.Size = uint32(unsafe.Sizeof(ctx))
	h, _, _ := pCreateActCtxW.Call(uintptr(unsafe.Pointer(&ctx)))
	if h == 0 || h == ^uintptr(0) {
		return
	}
	var cookie uintptr
	pActivateActCtx.Call(h, uintptr(unsafe.Pointer(&cookie)))
}

func setDPIAware() {
	if pSetProcessDpiAwarenessCt.Find() == nil {
		if r, _, _ := pSetProcessDpiAwarenessCt.Call(^uintptr(1)); r != 0 { // DPI_AWARENESS_CONTEXT_SYSTEM_AWARE (-2)
			return
		}
	}
	pSetProcessDPIAware.Call()
}

func screenDPI() int {
	dc, _, _ := pGetDC.Call(0)
	if dc == 0 {
		return 96
	}
	defer pReleaseDC.Call(0, dc)
	v, _, _ := pGetDeviceCaps.Call(dc, logPixelsY)
	if v == 0 {
		return 96
	}
	return int(v)
}

func (w *Window) px(v int) int { return v * w.dpi / 96 }

func (w *Window) font(points int, weight int, face string) uintptr {
	h, _, _ := pCreateFontW.Call(uintptr(-int32(points*w.dpi/72)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16(face))))
	w.fonts = append(w.fonts, h)
	return h
}

func (w *Window) child(inst uintptr, class, text string, style uintptr, exStyle uintptr, x, y, cx, cy int, id int, font uintptr) uintptr {
	h, _, _ := pCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(text))), wsChild|wsVisible|style,
		uintptr(w.px(x)), uintptr(w.px(y)), uintptr(w.px(cx)), uintptr(w.px(cy)), w.hwnd, uintptr(id), inst, 0)
	sendMessage(h, wmSetFont, font, 1)
	return h
}

func (w *Window) createControls(inst uintptr) {
	normal := w.font(9, 400, "Segoe UI")
	header := w.font(15, 600, "Segoe UI")
	big := w.font(13, 700, "Segoe UI")
	mono := w.font(9, 400, "Consolas")

	w.header = w.child(inst, "STATIC", "Triptych Triumvirate", ssLeft|ssNoPrefix, 0, 16, 12, 568, 30, 0, header)
	w.status = w.child(inst, "STATIC", "", ssLeft|ssNoPrefix|ssEndEllipsis, 0, 16, 48, 568, 20, 0, normal)
	w.progress = w.child(inst, "msctls_progress32", "", pbsSmooth, 0, 16, 72, 568, 14, 0, normal)
	show(w.progress, false)
	w.launchBtn = w.child(inst, "BUTTON", "Launch", wsTabStop|bsDefPushButton, 0, 16, 98, 200, 54, idLaunch, big)
	w.folderInfo = w.child(inst, "STATIC", "", ssLeft|ssNoPrefix|ssPathEllipsis, 0, 232, 104, 352, 20, 0, normal)
	w.serverInfo = w.child(inst, "STATIC", "", ssLeft|ssNoPrefix|ssEndEllipsis, 0, 232, 128, 352, 20, 0, normal)
	w.stopBtn = w.child(inst, "BUTTON", "Stop server", wsTabStop|bsPushButton, 0, 16, 166, 120, 28, idStop, normal)
	w.folderBtn = w.child(inst, "BUTTON", "Game folder…", wsTabStop|bsPushButton, 0, 144, 166, 120, 28, idFolder, normal)
	w.logsBtn = w.child(inst, "BUTTON", "Open logs", wsTabStop|bsPushButton, 0, 272, 166, 120, 28, idLogs, normal)
	w.moreBtn = w.child(inst, "BUTTON", "More ▾", wsTabStop|bsPushButton, 0, 464, 166, 120, 28, idMore, normal)
	w.log = w.child(inst, "EDIT", "", wsTabStop|wsVScroll|esMultiline|esReadOnly|esAutoVScroll, wsExClientEdge, 16, 206, 568, 248, 0, mono)
	sendMessage(w.log, emSetLimitText, 4<<20, 0)
	w.refresh()
}

// --- launch.UI, called from any goroutine ---

// Status implements launch.UI.
func (w *Window) Status(s string) {
	w.mu.Lock()
	w.statusText, w.statusDirty = s, true
	w.mu.Unlock()
}

// Progress implements launch.UI.
func (w *Window) Progress(done, total int64) {
	w.mu.Lock()
	w.progDone, w.progTotal, w.progDirty = done, total, true
	w.mu.Unlock()
}

// Log implements launch.UI.
func (w *Window) Log(line string) {
	w.mu.Lock()
	if len(w.pendingLogs) < 5000 {
		w.pendingLogs = append(w.pendingLogs, line)
	}
	w.mu.Unlock()
}

// PickClientFolder implements launch.UI. It runs the questions on the window's
// thread and waits for the answer.
func (w *Window) PickClientFolder(found []string) string {
	req := pickRequest{found: found, reply: make(chan string, 1)}
	w.requests <- req
	postMessage(w.hwnd, wmAppRequest, 0, 0)
	return <-req.reply
}

// --- window thread ---

func wndProc(hwnd, m, wparam, lparam uintptr) uintptr {
	w := current
	if w == nil || w.hwnd == 0 {
		r, _, _ := pDefWindowProcW.Call(hwnd, m, wparam, lparam)
		return r
	}
	switch uint32(m) {
	case wmCommand:
		w.command(int(loword(wparam)))
		return 0
	case wmTimer:
		if wparam != timerID {
			w.selfTestStep(wparam)
			return 0
		}
		w.tick()
		return 0
	case wmAppRequest:
		select {
		case req := <-w.requests:
			req.reply <- w.askForClientFolder(req.found)
		default:
		}
		return 0
	case wmAppLaunchDone:
		w.launchDone()
		return 0
	case wmAppStopDone:
		w.stopping = false
		if w.closing {
			pDestroyWindow.Call(w.hwnd)
		}
		w.refresh()
		return 0
	case wmClose:
		w.close()
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, m, wparam, lparam)
	return r
}

func (w *Window) command(id int) {
	switch id {
	case idLaunch, idOK:
		w.startLaunch()
	case idStop:
		w.stopServers()
	case idFolder:
		if dir := w.browse("Choose the EverQuest (Rain of Fear 2) folder: the one that contains eqgame.exe."); dir != "" {
			if err := w.l.SetClientDir(dir); err != nil {
				messageBox(w.hwnd, w.title, err.Error(), mbOK|mbIconWarn)
			} else {
				w.Log("Game folder set to " + dir)
			}
			w.refresh()
		}
	case idLogs:
		w.open(w.l.Paths.Logs())
	case idMore:
		w.moreMenu()
	case idMenuTest:
		w.l.Settings.IncludeTestBuilds = !w.l.Settings.IncludeTestBuilds
		if gh, ok := w.l.Source.(*launch.GitHubSource); ok {
			gh.IncludePrerelease = w.l.Settings.IncludeTestBuilds
		}
		w.saveSettings()
	case idMenuStop:
		w.l.Settings.StopServersWithGame = !w.l.Settings.StopServersWithGame
		w.saveSettings()
	case idMenuData:
		w.open(w.l.Paths.Data)
	case idMenuBackup:
		w.open(w.l.Paths.Backups())
	case idMenuReset:
		w.restoreClient()
	case idMenuAbout:
		messageBox(w.hwnd, w.title, fmt.Sprintf(
			"MultiEQ %s\n\nRuns the Triptych Triumvirate EverQuest server on this PC and opens the game.\n\n"+
				"Server packs: github.com/%s\nData folder: %s\nGame folder: %s",
			buildinfo.Version, w.l.Settings.ReleaseRepo, w.l.Paths.Data, orNone(w.l.ClientDir())), mbOK|mbIconInfo)
	}
}

func orNone(s string) string {
	if s == "" {
		return "not chosen yet"
	}
	return s
}

func (w *Window) saveSettings() {
	if err := w.l.SaveSettings(); err != nil {
		messageBox(w.hwnd, w.title, "Could not save the settings: "+err.Error(), mbOK|mbIconWarn)
	}
}

func (w *Window) moreMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	add := func(id int, text string, checked bool) {
		flags := uintptr(mfString)
		if checked {
			flags |= mfChecked
		}
		pAppendMenuW.Call(menu, flags, uintptr(id), uintptr(unsafe.Pointer(utf16(text))))
	}
	add(idMenuStop, "Stop the server when EverQuest closes", w.l.Settings.StopServersWithGame)
	add(idMenuTest, "Use test builds of the server", w.l.Settings.IncludeTestBuilds)
	pAppendMenuW.Call(menu, mfSeparator, 0, 0)
	add(idMenuData, "Open the data folder", false)
	add(idMenuBackup, "Open the database backups", false)
	add(idMenuReset, "Restore the original game files…", false)
	pAppendMenuW.Call(menu, mfSeparator, 0, 0)
	add(idMenuAbout, "About MultiEQ", false)
	var rc rect
	pGetWindowRect.Call(w.moreBtn, uintptr(unsafe.Pointer(&rc)))
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmReturnCmd|tpmLeftAlign|tpmTopAlign, uintptr(rc.Left), uintptr(rc.Bottom), 0, w.hwnd, 0)
	if cmd != 0 {
		w.command(int(cmd))
	}
}

func (w *Window) restoreClient() {
	if w.launching || w.l.ServersRunning() {
		messageBox(w.hwnd, w.title, "Stop the server and close EverQuest first.", mbOK|mbIconInfo)
		return
	}
	if messageBox(w.hwnd, w.title, "Put back every game file MultiEQ changed (eqgame.exe, eqhost.txt, the UI and spell files)?\n\n"+
		"The game will no longer work with the Triptych server until you press Launch again.", mbYesNo|mbIconWarn|mbDefButton2) != idYes {
		return
	}
	msg, err := w.l.RestoreClient()
	if err != nil {
		messageBox(w.hwnd, w.title, err.Error(), mbOK|mbIconError)
		return
	}
	w.Log(msg)
	messageBox(w.hwnd, w.title, msg, mbOK|mbIconInfo)
}

func (w *Window) open(path string) {
	os.MkdirAll(path, 0o755)
	pShellExecuteW.Call(w.hwnd, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(path))), 0, 0, swShow)
}

func (w *Window) startLaunch() {
	if w.launching || w.stopping || w.closing {
		return
	}
	w.launching = true
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.refresh()
	go func() {
		err := w.l.Launch(ctx, launch.Options{})
		w.mu.Lock()
		w.launchErr = err
		w.mu.Unlock()
		postMessage(w.hwnd, wmAppLaunchDone, 0, 0)
	}()
}

func (w *Window) launchDone() {
	w.launching = false
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.mu.Lock()
	err := w.launchErr
	w.launchErr = nil
	w.mu.Unlock()
	if w.closing {
		w.finishClose()
		return
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, launch.ErrBusy) {
		w.Status("Could not start. See the message and the log below.")
		w.Log("ERROR: " + err.Error())
		w.tick()
		messageBox(w.hwnd, w.title, sentence(err.Error()), mbOK|mbIconError)
	}
	w.refresh()
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

func (w *Window) stopServers() {
	if w.stopping || w.launching {
		return
	}
	w.stopping = true
	w.refresh()
	go func() {
		w.l.StopServers(context.Background())
		postMessage(w.hwnd, wmAppStopDone, 0, 0)
	}()
}

func (w *Window) close() {
	busy := w.launching || w.l.ServersRunning()
	if busy {
		text := "Closing MultiEQ stops the Triptych server."
		if n := w.l.GamesRunning(); n > 0 {
			text += " EverQuest will lose its connection."
		}
		if messageBox(w.hwnd, w.title, text+"\n\nClose anyway?", mbYesNo|mbIconWarn|mbDefButton2) != idYes {
			return
		}
	}
	w.closing = true
	if w.launching {
		w.Status("Cancelling…")
		if w.cancel != nil {
			w.cancel() // launchDone continues the close
		}
		return
	}
	w.finishClose()
}

func (w *Window) finishClose() {
	if !w.l.ServersRunning() && !w.stopping {
		pDestroyWindow.Call(w.hwnd)
		return
	}
	if !w.stopping {
		w.stopServers()
	}
}

// askForClientFolder runs on the window thread for PickClientFolder.
func (w *Window) askForClientFolder(found []string) string {
	for _, dir := range found {
		if messageBox(w.hwnd, w.title, "Is this your EverQuest (Rain of Fear 2) game folder?\n\n"+dir, mbYesNo|mbIconInfo) == idYes {
			return dir
		}
	}
	if len(found) == 0 {
		messageBox(w.hwnd, w.title, "MultiEQ needs to know where EverQuest (Rain of Fear 2) is installed.\n\n"+
			"In the next window, choose the folder that contains eqgame.exe.", mbOK|mbIconInfo)
	}
	for {
		dir := w.browse("Choose the EverQuest (Rain of Fear 2) folder: the one that contains eqgame.exe.")
		if dir == "" {
			return ""
		}
		if err := eqclient.Validate(dir); err != nil {
			messageBox(w.hwnd, w.title, sentence(err.Error()), mbOK|mbIconWarn)
			continue
		}
		return dir
	}
}

func (w *Window) browse(title string) string {
	name := make([]uint16, 260)
	bi := browseInfo{Owner: w.hwnd, DisplayName: &name[0], Title: utf16(title), Flags: bifReturnOnlyFSDirs | bifNewDialogStyle | bifNoNewFolder}
	pidl, _, _ := pSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return ""
	}
	defer pCoTaskMemFree.Call(pidl)
	path := make([]uint16, 1024)
	if r, _, _ := pSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&path[0]))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(path)
}

// tick moves queued status, progress and log lines into the controls.
func (w *Window) tick() {
	w.mu.Lock()
	logs := w.pendingLogs
	w.pendingLogs = nil
	status, sd := w.statusText, w.statusDirty
	w.statusDirty = false
	done, total, pd := w.progDone, w.progTotal, w.progDirty
	w.progDirty = false
	w.mu.Unlock()

	if sd {
		setText(w.status, status)
	}
	if pd {
		w.setProgress(done, total)
	}
	if len(logs) > 0 {
		w.appendLog(strings.Join(logs, "\r\n") + "\r\n")
	}
	w.refresh()
}

func (w *Window) setProgress(done, total int64) {
	if done < 0 {
		show(w.progress, false)
		return
	}
	marquee := total <= 0
	if marquee != w.marquee {
		idx := int32(gwlStyle)
		style, _, _ := pGetWindowLongPtrW.Call(w.progress, uintptr(idx))
		if marquee {
			style |= pbsMarquee
		} else {
			style &^= pbsMarquee
		}
		pSetWindowLongPtrW.Call(w.progress, uintptr(idx), style)
		w.marquee = marquee
	}
	if marquee {
		sendMessage(w.progress, pbmSetMarquee, 1, 30)
	} else {
		sendMessage(w.progress, pbmSetMarquee, 0, 0)
		sendMessage(w.progress, pbmSetRange32, 0, 1000)
		pos := int64(0)
		if total > 0 {
			pos = done * 1000 / total
		}
		sendMessage(w.progress, pbmSetPos, uintptr(pos), 0)
	}
	show(w.progress, true)
}

func (w *Window) appendLog(text string) {
	n, _, _ := pGetWindowTextLengthW.Call(w.log)
	if n > 1<<20 {
		setText(w.log, "(Older lines are in logs\\launcher.log and the console logs.)\r\n")
		n, _, _ = pGetWindowTextLengthW.Call(w.log)
	}
	sendMessage(w.log, emSetSel, n, n)
	p := utf16(text)
	sendMessage(w.log, emReplaceSel, 0, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	sendMessage(w.log, emScrollCaret, 0, 0)
}

// refresh updates the buttons and the info text to match what is running.
func (w *Window) refresh() {
	running := w.l.ServersRunning()
	games := w.l.GamesRunning()
	idle := !w.launching && !w.stopping && !w.closing
	enable(w.launchBtn, idle)
	enable(w.stopBtn, idle && running)
	enable(w.folderBtn, idle)

	server := "stopped"
	switch {
	case w.launching:
		server = "starting…"
	case w.stopping:
		server = "stopping…"
	case running && games == 1:
		server = "running · EverQuest is open"
	case running && games > 1:
		server = fmt.Sprintf("running · %d EverQuest windows open", games)
	case running:
		server = "running"
	}
	folder := "Game folder: " + orNone(w.l.ClientDir())
	if folder != w.lastFolder {
		setText(w.folderInfo, folder)
		w.lastFolder = folder
	}
	server = "Server: " + server
	if server != w.lastServer {
		setText(w.serverInfo, server)
		w.lastServer = server
	}
}
