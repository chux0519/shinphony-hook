//go:build windows

package main

import (
	"fmt"
	"io"
)

// The lab needs sandbox-exec and hc terminals: macOS (and later Linux) only.
func labCLI(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "lab: not available on Windows")
	return 2
}
