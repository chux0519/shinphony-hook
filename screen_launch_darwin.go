//go:build darwin

package main

// Placeholder until the macOS launcher lands (open the Hook App bundle by its
// bundle id, desktop from the console owner). Until then: not installed.

func screenHostAppPath() (string, bool) { return "", false }

func launchScreenHost() error { return errScreenHostUnsupported }

func screenConsoleDesktop() string { return "none" }
