//go:build windows

package desktop

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	kernel32    = syscall.NewLazyDLL("kernel32.dll")
	shell32     = syscall.NewLazyDLL("shell32.dll")
	pMessageBox = user32.NewProc("MessageBoxW")
	pCreateMutx = kernel32.NewProc("CreateMutexW")
	pShellExec  = shell32.NewProc("ShellExecuteW")
	pAllowFG    = user32.NewProc("AllowSetForegroundWindow")
)

// FindBrowser looks for Microsoft Edge, then Google Chrome.
func FindBrowser() (Browser, bool) {
	var dirs []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, v)
		}
	}
	for _, c := range []struct{ name, rel string }{
		{"Microsoft Edge", `Microsoft\Edge\Application\msedge.exe`},
		{"Google Chrome", `Google\Chrome\Application\chrome.exe`},
	} {
		for _, d := range dirs {
			p := filepath.Join(d, c.rel)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return Browser{Name: c.name, Path: p}, true
			}
		}
		if p := appPath(filepath.Base(c.rel)); p != "" {
			return Browser{Name: c.name, Path: p}, true
		}
	}
	return Browser{}, false
}

// appPath reads HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\<exe>.
func appPath(exe string) string {
	var key syscall.Handle
	sub, _ := syscall.UTF16PtrFromString(`SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\` + exe)
	if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, sub, 0, syscall.KEY_READ, &key) != nil {
		return ""
	}
	defer syscall.RegCloseKey(key)
	buf := make([]uint16, 1024)
	n := uint32(len(buf) * 2)
	var typ uint32
	if syscall.RegQueryValueEx(key, nil, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	p := syscall.UTF16ToString(buf)
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		return p
	}
	return ""
}

func prepare(cmd *exec.Cmd) {
	// The browser shows its own window; let it come to the front.
	pAllowFG.Call(uintptr(^uint32(0))) // ASFW_ANY
}

func shellOpen(target string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	pAllowFG.Call(uintptr(^uint32(0)))
	r, _, _ := pShellExec.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if r <= 32 {
		return errors.New("Windows could not open " + target)
	}
	return nil
}

// OpenDefault opens url in the default browser.
func OpenDefault(url string) error { return shellOpen(url) }

// OpenFolder shows a folder in File Explorer.
func OpenFolder(path string) error {
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return errors.New(path + " does not exist yet")
	}
	return shellOpen(path)
}

// Alert shows a message box (for problems before the window exists).
func Alert(title, text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	pMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10|0x10000) // MB_ICONERROR|MB_SETFOREGROUND
}

// Lock makes sure only one launcher starts for a folder at a time. It reports
// false when another launcher holds the lock.
func Lock(name string) bool {
	n, _ := syscall.UTF16PtrFromString(`Local\MultiEQ-` + name)
	h, _, err := pCreateMutx.Call(0, 0, uintptr(unsafe.Pointer(n)))
	if h == 0 {
		return true // cannot tell; carry on
	}
	if errno, ok := err.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		syscall.CloseHandle(syscall.Handle(h))
		return false
	}
	return true // the handle stays open until the launcher exits
}
