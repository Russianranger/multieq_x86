//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "MultiEQ is a Windows program. multieqctl is the console version for testing.")
	os.Exit(1)
}
