//go:build !linux

package procs

import "time"

// EndWine does nothing here: Windows programs need no Wine on Windows.
func EndWine(string, time.Duration) []string { return nil }
