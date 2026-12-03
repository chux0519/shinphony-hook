//go:build windows

package main

// Placeholder until the Windows launcher lands (start the Hook App in the
// signed-in interactive session, desktop from the WTS session state). Until
// then: not installed.

func screenHostAppPath() (string, bool) { return "", false }

func launchScreenHost() error { return errScreenHostUnsupported }

func screenConsoleDesktop() string { return "none" }
