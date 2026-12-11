//go:build windows

package ui

import (
	"syscall"
	"unsafe"
)

// Thin wrappers over the Win32 calls the window uses. Only the standard
// library's syscall package is used, so the launcher builds with no modules.

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")

	pRegisterClassExW         = user32.NewProc("RegisterClassExW")
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDefWindowProcW           = user32.NewProc("DefWindowProcW")
	pGetMessageW              = user32.NewProc("GetMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessageW         = user32.NewProc("DispatchMessageW")
	pIsDialogMessageW         = user32.NewProc("IsDialogMessageW")
	pPostMessageW             = user32.NewProc("PostMessageW")
	pSendMessageW             = user32.NewProc("SendMessageW")
	pShowWindow               = user32.NewProc("ShowWindow")
	pUpdateWindow             = user32.NewProc("UpdateWindow")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pSetWindowTextW           = user32.NewProc("SetWindowTextW")
	pGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	pEnableWindow             = user32.NewProc("EnableWindow")
	pMessageBoxW              = user32.NewProc("MessageBoxW")
	pLoadCursorW              = user32.NewProc("LoadCursorW")
	pLoadIconW                = user32.NewProc("LoadIconW")
	pSetTimer                 = user32.NewProc("SetTimer")
	pKillTimer                = user32.NewProc("KillTimer")
	pSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	pAdjustWindowRectEx       = user32.NewProc("AdjustWindowRectEx")
	pGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	pFindWindowW              = user32.NewProc("FindWindowW")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pIsIconic                 = user32.NewProc("IsIconic")
	pGetDC                    = user32.NewProc("GetDC")
	pReleaseDC                = user32.NewProc("ReleaseDC")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenuW              = user32.NewProc("AppendMenuW")
	pTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pGetWindowRect            = user32.NewProc("GetWindowRect")
	pSetWindowLongPtrW        = user32.NewProc("SetWindowLongPtrW")
	pGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	pGetSysColorBrush         = user32.NewProc("GetSysColorBrush")
	pCreateFontW              = gdi32.NewProc("CreateFontW")
	pGetDeviceCaps            = gdi32.NewProc("GetDeviceCaps")
	pGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	pCreateMutexW             = kernel32.NewProc("CreateMutexW")
	pCreateActCtxW            = kernel32.NewProc("CreateActCtxW")
	pActivateActCtx           = kernel32.NewProc("ActivateActCtx")
	pInitCommonControlsEx     = comctl32.NewProc("InitCommonControlsEx")
	pSHBrowseForFolderW       = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW     = shell32.NewProc("SHGetPathFromIDListW")
	pShellExecuteW            = shell32.NewProc("ShellExecuteW")
	pCoInitializeEx           = ole32.NewProc("CoInitializeEx")
	pCoTaskMemFree            = ole32.NewProc("CoTaskMemFree")
	pSetProcessDpiAwarenessCt = user32.NewProc("SetProcessDpiAwarenessContext")
)

const (
	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsChild        = 0x40000000
	wsVisible      = 0x10000000
	wsTabStop      = 0x00010000
	wsVScroll      = 0x00200000
	wsBorder       = 0x00800000
	wsClipChildren = 0x02000000
	wsExClientEdge = 0x00000200

	bsPushButton    = 0x0
	bsDefPushButton = 0x1
	esMultiline     = 0x0004
	esAutoVScroll   = 0x0040
	esReadOnly      = 0x0800
	ssLeft          = 0x0
	ssEndEllipsis   = 0x4000
	ssPathEllipsis  = 0x8000
	ssNoPrefix      = 0x0080
	pbsSmooth       = 0x01
	pbsMarquee      = 0x08

	wmCreate         = 0x0001
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorStatic = 0x0138
	wmApp            = 0x8000
	wmUser           = 0x0400

	emSetSel       = 0x00B1
	emReplaceSel   = 0x00C2
	emSetLimitText = 0x00C5
	emScrollCaret  = 0x00B7
	pbmSetRange32  = wmUser + 6
	pbmSetPos      = wmUser + 2
	pbmSetMarquee  = wmUser + 10

	swHide    = 0
	swShow    = 5
	swRestore = 9

	mbOK          = 0x0
	mbYesNo       = 0x4
	mbIconError   = 0x10
	mbIconWarn    = 0x30
	mbIconInfo    = 0x40
	mbDefButton2  = 0x100
	idYes         = 6
	mfString      = 0x0
	mfChecked     = 0x8
	mfSeparator   = 0x800
	tpmReturnCmd  = 0x0100
	tpmLeftAlign  = 0x0
	tpmTopAlign   = 0x0
	gwlStyle      = -16
	colorBtnFace  = 15
	logPixelsY    = 90
	errAlreadyExt = 183

	bifReturnOnlyFSDirs = 0x0001
	bifNewDialogStyle   = 0x0040
	bifNoNewFolder      = 0x0200

	iccProgress = 0x00000020
	iccStandard = 0x00004000
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct{ X, Y int32 }

type msg struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

type rect struct{ Left, Top, Right, Bottom int32 }

type browseInfo struct {
	Owner       uintptr
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Callback    uintptr
	LParam      uintptr
	Image       int32
}

type initCommonControlsEx struct {
	Size uint32
	ICC  uint32
}

type actCtx struct {
	Size                  uint32
	Flags                 uint32
	Source                *uint16
	ProcessorArchitecture uint16
	LangID                uint16
	AssemblyDirectory     *uint16
	ResourceName          *uint16
	ApplicationName       *uint16
	Module                uintptr
}

func utf16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("?")
	}
	return p
}

func sendMessage(h uintptr, m uint32, w, l uintptr) uintptr {
	r, _, _ := pSendMessageW.Call(h, uintptr(m), w, l)
	return r
}

func postMessage(h uintptr, m uint32, w, l uintptr) {
	pPostMessageW.Call(h, uintptr(m), w, l)
}

func setText(h uintptr, s string) {
	pSetWindowTextW.Call(h, uintptr(unsafe.Pointer(utf16(s))))
}

func enable(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	pEnableWindow.Call(h, v)
}

func show(h uintptr, on bool) {
	if on {
		pShowWindow.Call(h, swShow)
	} else {
		pShowWindow.Call(h, swHide)
	}
}

func messageBox(owner uintptr, title, text string, flags uint32) int {
	r, _, _ := pMessageBoxW.Call(owner, uintptr(unsafe.Pointer(utf16(text))), uintptr(unsafe.Pointer(utf16(title))), uintptr(flags))
	return int(r)
}

func loword(v uintptr) uint16 { return uint16(v & 0xffff) }
func hiword(v uintptr) uint16 { return uint16((v >> 16) & 0xffff) }
