//go:build !darwin && !windows

package main

// Linux and the other Unix targets have no Hook App host yet: the CLI answers
// not-installed and never starts anything.

func screenHostAppPath() (string, bool) { return "", false }

func launchScreenHost(string) error { return errScreenHostUnsupported }

func screenConsoleDesktop() string { return "none" }
