package desktop

import (
	"os"
	"strings"
)

// SystemEnv is an environment for the system's own programs. Steam gives what
// it starts its own libraries and its overlay (LD_LIBRARY_PATH, LD_PRELOAD);
// zenity, systemd-run and the browser can fail to start with them.
func SystemEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "LD_PRELOAD", "LD_LIBRARY_PATH", "PYTHONPATH", "PYTHONHOME", "QT_PLUGIN_PATH":
			continue
		}
		out = append(out, kv)
	}
	if v := os.Getenv("SYSTEM_LD_LIBRARY_PATH"); v != "" {
		out = append(out, "LD_LIBRARY_PATH="+v)
	}
	return out
}
