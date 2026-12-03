//go:build linux || darwin

package main

import (
	"errors"
	"os/exec"
)

func supervise(dir, creds string) error { return errors.New("use_native_service_manager") }

// detachOwnConsole has nothing to do outside Windows: a service has no console
// window there.
func detachOwnConsole() {}

func noConsoleWindow(*exec.Cmd) {}
