//go:build !windows

package procs

import (
	"os/exec"
	"syscall"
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
