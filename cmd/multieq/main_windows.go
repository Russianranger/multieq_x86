//go:build windows

// MultiEQ.exe: the launcher window. Build with -ldflags "-H=windowsgui".
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/ui"
)

func fatal(text string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	box := user32.NewProc("MessageBoxW")
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("MultiEQ")
	box.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10)
	os.Exit(1)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-selftest" {
		selfTest()
		return
	}
	if err := procs.Init(); err != nil {
		// Without the job object leftovers are still cleaned up at the next launch.
		_ = err
	}
	l, err := app.Load(app.Options{})
	if err != nil {
		fatal("MultiEQ could not read its settings:\n\n" + err.Error())
	}
	if !app.ASCIIPath(l.Paths.Data) {
		fatal(fmt.Sprintf("The data folder %s contains characters the server programs cannot handle.\n\n"+
			"Edit dataDir in %%LOCALAPPDATA%%\\MultiEQ\\settings.json to a plain path such as C:\\MultiEQ.", l.Paths.Data))
	}
	if err := ui.Run(l, "MultiEQ · Triptych Triumvirate"); err != nil {
		fatal(err.Error())
	}
}

// selfTest opens and closes the window with throwaway settings (used by CI).
// The result goes to MultiEQ-selftest.txt in the temp folder, since a GUI
// program has no console.
func selfTest() {
	dir, err := os.MkdirTemp("", "multieq-selftest")
	report := filepath.Join(os.TempDir(), "MultiEQ-selftest.txt")
	if err == nil {
		var l *launch.Launcher
		l, err = app.Load(app.Options{DataDir: filepath.Join(dir, "data"), SettingsPath: filepath.Join(dir, "settings.json")})
		if err == nil {
			err = ui.SelfTest(l)
		}
		os.RemoveAll(dir)
	}
	if err != nil {
		os.WriteFile(report, []byte("FAIL: "+err.Error()+"\r\n"), 0o644)
		os.Exit(1)
	}
	os.WriteFile(report, []byte("PASS\r\n"), 0o644)
}
