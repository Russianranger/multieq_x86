// Package desktop shows the launcher window and keeps one launcher per
// MultiEQ folder. The window is the launcher's web page in a Microsoft Edge
// app window (no tabs or address bar) with a browser profile of its own; when
// Edge is missing, Chrome is tried, then the default browser. On Linux any
// browser made from Chromium does.
package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// RunFile records the running launcher, so a second start opens its window
// instead of starting another launcher.
type RunFile struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	Token   string    `json:"token"`
	Started time.Time `json:"started"`
}

// URL is the running launcher's window address.
func (r RunFile) URL() string {
	return "http://127.0.0.1:" + strconv.Itoa(r.Port) + "/#t=" + r.Token
}

// WriteRunFile saves the running launcher's address (readable by this user only).
func WriteRunFile(path string, r RunFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RemoveRunFile forgets the running launcher, if the file is still ours.
func RemoveRunFile(path string, pid int) {
	if r, err := readRunFile(path); err == nil && r.PID == pid {
		os.Remove(path)
	}
}

// TakeOver reads and removes the address that a launcher left for the one that
// follows it. An old one is of no use: nothing waits there any more.
func TakeOver(path string) (RunFile, bool) {
	r, err := readRunFile(path)
	os.Remove(path)
	return r, err == nil && r.Port != 0 && r.Token != "" && time.Since(r.Started) < 5*time.Minute
}

func readRunFile(path string) (RunFile, error) {
	var r RunFile
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	return r, err
}

// Existing returns the launcher already running for this folder, if it answers.
func Existing(path string) (RunFile, bool) {
	r, err := readRunFile(path)
	if err != nil || r.Port == 0 || r.Token == "" || r.PID == os.Getpid() {
		return r, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/api/ping", r.Port), nil)
	req.Header.Set("X-MultiEQ-Token", r.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return r, false
	}
	res.Body.Close()
	return r, res.StatusCode == http.StatusOK
}

// WindowArgs are the browser arguments for the launcher window.
func WindowArgs(url, profile string, headless bool) []string {
	args := []string{
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-sync",
		"--disable-features=Translate,msEdgeSidebarV2,msHubApps,msUndersideButton",
		// The window must keep its connection while minimized or covered:
		// it is how the launcher knows the window is still open.
		"--disable-background-timer-throttling",
		"--disable-renderer-backgrounding",
		"--disable-backgrounding-occluded-windows",
		"--window-size=1280,900",
	}
	if headless {
		return append(args, "--headless=new", "--disable-gpu", url)
	}
	return append(args, "--app="+url)
}

// skipFirstRun marks the window's browser profile as set up, so Edge does not
// show its welcome pages in the launcher window ("First Run" is the file
// Chromium-based browsers check; --no-first-run alone is not always enough).
func skipFirstRun(profile string) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return
	}
	marker := filepath.Join(profile, "First Run")
	if _, err := os.Stat(marker); os.IsNotExist(err) {
		os.WriteFile(marker, nil, 0o600)
	}
}

// Browser is a program that can show the window.
type Browser struct {
	Name string
	Path string
	// OwnProfile: it cannot use a profile folder of the launcher's choosing.
	OwnProfile bool
}

// OpenWindow shows url in an app window with its own profile, or in the
// default browser when no suitable browser is installed. It returns the
// browser it used ("" for the default browser).
func OpenWindow(url, profile string) (string, error) {
	if b, ok := FindBrowser(); ok {
		args := []string{"--app=" + url}
		if !b.OwnProfile {
			skipFirstRun(profile)
			args = WindowArgs(url, profile, false)
		}
		cmd := exec.Command(b.Path, args...)
		prepare(cmd)
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			return b.Name, nil
		}
	}
	return "", OpenDefault(url)
}
