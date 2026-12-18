//go:build windows

package msvc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// msiexecAdmin unpacks an installer with an administrative install, which
// copies its files into target without installing anything (and works without
// administrator rights when target is writable).
func msiexecAdmin(ctx context.Context, msi, target string) error {
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "msiexec.exe")
	cmd := exec.CommandContext(ctx, exe)
	// msiexec parses its own command line: the property needs its value quoted,
	// not the whole argument, so the line is written out by hand.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:    fmt.Sprintf(`"%s" /a "%s" /quiet /qn TARGETDIR="%s"`, exe, msi, filepath.Clean(target)),
		HideWindow: true,
	}
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			switch ee.ExitCode() {
			case 1625:
				return fmt.Errorf("Windows policy does not allow unpacking installers on this PC (msiexec 1625)")
			case 1618:
				return fmt.Errorf("another installation is in progress; wait for it to finish and try again (msiexec 1618)")
			}
			return fmt.Errorf("msiexec failed with code %d", ee.ExitCode())
		}
		return err
	}
	return nil
}
