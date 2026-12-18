//go:build !windows

package procs

import (
	"os/exec"
	"syscall"
	"time"
)

// Init does nothing outside Windows.
func Init() error { return nil }

func sysProcAttr(bool) *syscall.SysProcAttr { return nil }

func startCmd(cmd *exec.Cmd, _ bool) (*exec.Cmd, error) { return cmd, cmd.Start() }

// List is only implemented on Windows.
func List([]string) ([]ProcessInfo, error) { return nil, nil }

// KillUnder is only implemented on Windows.
func KillUnder(string, []string, ...int) ([]ProcessInfo, error) { return nil, nil }

// PortOwners is only implemented on Windows.
func PortOwners([]int, []int) ([]PortUse, error) { return nil, nil }

// FreeSpace returns the bytes available on the file system holding path.
func FreeSpace(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// Focus is only implemented on Windows.
func Focus(int) bool { return false }

// Drives lists the file system roots.
func Drives() []string { return []string{"/"} }

// StartDetached starts a program that outlives the launcher.
func StartDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// WaitExit waits up to timeout for a process to end; true if it has.
func WaitExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}
