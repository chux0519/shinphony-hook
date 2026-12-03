//go:build linux || darwin

package main

import (
	"os"
	"testing"
)

func traceTestUnwritable(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
}

func traceTestUnappendable(t *testing.T, path string) { traceTestUnwritable(t, path) }

func traceTestUnreadable(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
}
