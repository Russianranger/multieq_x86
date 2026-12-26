//go:build linux

package procs

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// EndWine ends everything that runs in a Wine prefix: the Windows programs in
// it and Wine's own. Wine's server is asked first, since it closes the others
// and saves the registry; what is left after grace is killed. It returns the
// names of the programs there were (their first 15 characters).
//
// They do not end with the program that started them: a killed Proton leaves
// the game running, and the next Proton for the prefix waits for it.
func EndWine(prefix string, grace time.Duration) []string {
	var names []string
	found := inPrefix(prefix)
	asked := false
	for pid, name := range found {
		names = append(names, name)
		if strings.HasPrefix(name, "wineserver") {
			// As "wineserver -k" does. SIGTERM would end the server alone.
			asked = syscall.Kill(pid, syscall.SIGINT) == nil || asked
		}
	}
	if !asked {
		grace = 0
	}
	for deadline := time.Now().Add(grace); len(found) > 0; found = inPrefix(prefix) {
		if time.Now().After(deadline) {
			for pid := range found {
				syscall.Kill(pid, syscall.SIGKILL)
			}
			for pid := range found {
				WaitExit(pid, 5*time.Second)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return names
}

// inPrefix finds the programs of a prefix, by the environment they were
// started with, and their names.
func inPrefix(prefix string) map[int]string {
	out := map[int]string{}
	prefix = filepath.Clean(prefix)
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		env, err := os.ReadFile("/proc/" + e.Name() + "/environ")
		if err != nil {
			continue // another user's, or gone
		}
		for _, kv := range bytes.Split(env, []byte{0}) {
			v, ok := bytes.CutPrefix(kv, []byte("WINEPREFIX="))
			if !ok || filepath.Clean(string(v)) != prefix {
				continue
			}
			comm, err := os.ReadFile("/proc/" + e.Name() + "/comm")
			if err == nil {
				out[pid] = strings.TrimSpace(string(comm))
			}
			break
		}
	}
	return out
}
