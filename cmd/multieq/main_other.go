//go:build !linux

package main

import "github.com/Russianranger/multieq_x86/internal/web"

// platformMain handles command lines only some systems have.
func platformMain([]string) (bool, error) { return false, nil }

// setUpWindow adds what only some systems have to the window.
func setUpWindow(*web.Server) {}
