//go:build !darwin && !windows

package main

import (
	"errors"
	"time"
)

// No Hook App on Linux and the other targets yet: status says not installed
// and install/update refuse.
func defaultAppSystem(dir string) appSystem {
	no := errors.New("app_unsupported")
	return appSystem{
		installed:   func() (string, int64, bool) { return "", 0, false },
		installPath: func() (string, error) { return "", no },
		stagedApp:   func(d string) string { return d },
		verify:      func(string, appTarget) error { return no },
		quit:        func(string) error { return nil },
		start:       func(string) error { return no },
		health:      func(time.Time) bool { return false },
		mark:        func(string, int64) error { return nil },
		session:     func() bool { return false },
	}
}
