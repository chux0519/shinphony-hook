//go:build !darwin && !linux && !windows

package main

import "time"

// No portable start time here: a host is never reported running.
func screenProcessStart(int) (time.Time, bool) { return time.Time{}, false }
