// Package buildinfo holds values stamped into the launcher at build time.
package buildinfo

// Version is set by the release workflow with
//
//	-ldflags "-X github.com/Russianranger/multieq_x86/internal/buildinfo.Version=1.2.3"
var Version = "0.0.0-dev"

// UserAgent identifies the launcher to GitHub, which rejects API calls without one.
func UserAgent() string { return "MultiEQ-Launcher/" + Version }
