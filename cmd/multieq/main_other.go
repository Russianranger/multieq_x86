//go:build !linux

package main

import (
	"os"
	"strconv"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/web"
)

// platformMain handles command lines only some systems have.
func platformMain([]string) (bool, error) { return false, nil }

// setUpWindow adds what only some systems have to the window.
func setUpWindow(*web.Server) {}

// relaunch starts the updated program, which waits for this one to exit and
// opens a window of its own.
func relaunch(*web.Server, *app.Install) func(exe string) error {
	return func(exe string) error {
		return procs.StartDetached(exe, "-restart-after", strconv.Itoa(os.Getpid()))
	}
}
