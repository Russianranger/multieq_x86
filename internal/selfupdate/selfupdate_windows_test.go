//go:build windows

package selfupdate

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The test binary stands in for MultiEQ.exe: it prints a version for
// -version, or keeps running.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Print("9.9.9\r\n")
		os.Exit(0)
	}
	if os.Getenv("SELFUPDATE_SLEEP") != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func copyProgram(t *testing.T, dst string) {
	t.Helper()
	in, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	out.Close()
}

// A download is checked by running it as MultiEQ.exe.new, which is not a
// .exe name.
func TestRunVersionOfADownloadedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "MultiEQ.exe.new")
	copyProgram(t, path)
	v, err := runVersion(context.Background(), path)
	if err != nil || v != "9.9.9\r\n" {
		t.Fatalf("version %q, %v", v, err)
	}
}

// Windows lets the running program be renamed out of the way, and the old
// file is removed once the program has exited.
func TestSwapWhileTheProgramRuns(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "MultiEQ.exe")
	copyProgram(t, exe)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "SELFUPDATE_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	prepared := exe + ".new"
	copyProgram(t, prepared)
	u := &Updater{Exe: exe}
	if _, err := u.Swap(prepared); err != nil {
		t.Fatalf("swap while running: %v", err)
	}
	if err := os.Remove(exe + ".old"); err == nil {
		t.Fatal("the running program's file could be deleted; the test proves nothing")
	}
	cmd.Process.Kill()
	cmd.Wait()
	Cleanup(exe, 10*time.Second)
	if _, err := os.Stat(exe + ".old"); err == nil {
		t.Fatal("the old program was not removed after it exited")
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatal("the new program is missing")
	}
}
