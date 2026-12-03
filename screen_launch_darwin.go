//go:build darwin

package main

// Placeholder until the macOS launcher lands (open the Hook App bundle by its
// bundle id, desktop from the console owner). Until then: not installed.

func screenHostAppPath() (string, bool) { return "", false }

func launchScreenHost() error { return errScreenHostUnsupported }

func screenConsoleDesktop() string { return "none" }

const screenHostBundleID = ""

var (
	screenLaunchRun = func(name string, args ...string) ([]byte, error) { return nil, nil }
	screenAppRoots  = func() []string { return nil }
	consoleOwner    = func() (int, bool) { return 0, false }
)

func consoleDesktopFromIOReg(out []byte, uid int) (string, error) { return "", nil }
