//go:build darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// macOS: the app is a Developer ID signed, notarized bundle; its version is
// "<CFBundleShortVersionString>+<CFBundleVersion>" (its own build number). A
// fresh install goes to ~/Applications.
func defaultAppSystem(dir string) appSystem {
	return appSystem{
		installed: screenHostAppPath,
		version:   appBundleVersion,
		installPath: func() (string, error) {
			if over, set, err := appDirOverride(); set {
				if err != nil {
					return "", err
				}
				return filepath.Join(over, screenHostAppName), nil
			}
			if app, ok := screenHostAppPath(); ok && unix.Access(filepath.Dir(app), unix.W_OK) == nil {
				return app, nil
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			return filepath.Join(home, "Applications", screenHostAppName), nil
		},
		// ditto keeps the bundle exactly as signed (links, attributes).
		unpack: func(zip, dst string) error {
			if err := os.MkdirAll(dst, 0700); err != nil {
				return err
			}
			_, err := screenLaunchRun("/usr/bin/ditto", "-x", "-k", zip, dst)
			return err
		},
		stagedApp: func(d string) string { return filepath.Join(d, screenHostAppName) },
		verify:    verifyMacApp,
		quit: func(path string) error {
			host, known, running := defaultScreenEnv(resolveStateDir(dir)).readHost()
			if !known || !running {
				return nil // not running: nothing to quit
			}
			if over, set, _ := appDirOverride(); set {
				// Tests/CI: a quit event by path could reach the user's app
				// (same bundle id); end this host's own process instead.
				return quitScratchApp(host.PID, over, dir)
			}
			// The quit event goes through NSApp.terminate, so the host stops cleanly.
			_, err := screenLaunchRun("/usr/bin/osascript", "-e", appQuitScript(path))
			for i := 0; i < 30; i++ {
				if _, _, running := defaultScreenEnv(resolveStateDir(dir)).readHost(); !running {
					return nil
				}
				time.Sleep(500 * time.Millisecond)
			}
			if err == nil {
				err = errors.New("app did not quit")
			}
			return err
		},
		start:   launchScreenHost,
		health:  func(since time.Time) bool { return appHealthy(dir, since) },
		session: func() bool { return appSessionActive(dir) },
	}
}

// appBundleVersion is "<CFBundleShortVersionString>+<CFBundleVersion>", or ""
// when the bundle does not say.
func appBundleVersion(app string) string {
	path := filepath.Join(app, "Contents", "Info.plist")
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 1<<20 {
		return ""
	}
	if bytes.HasPrefix(data, []byte("bplist")) {
		if data, err = screenLaunchRun("/usr/bin/plutil", "-convert", "xml1", "-o", "-", path); err != nil {
			return ""
		}
	}
	root, err := decodePlist(data)
	if err != nil {
		return ""
	}
	dict, _ := root.(map[string]any)
	short, _ := dict["CFBundleShortVersionString"].(string)
	build, _ := dict["CFBundleVersion"].(string)
	if short == "" || build == "" {
		return ""
	}
	return short + "+" + build
}

// appRequirement: the designated requirement a release must satisfy.
func appRequirement(team string) string {
	return `identifier "` + hookAppBundleID + `" and anchor apple generic and certificate leaf[subject.OU] = "` + team + `"`
}

// verifyMacApp: the bundle id, the signature against the designated
// requirement (Developer ID of the pinned team) and Gatekeeper's notarization
// assessment; the bundle must be the version the signed metadata names.
func verifyMacApp(app string, t appTarget) error {
	if bundleIdentifier(app) != hookAppBundleID || t.BundleID != hookAppBundleID || !appTeamPattern.MatchString(t.TeamID) {
		return errors.New("app_identity")
	}
	if appBundleVersion(app) != t.Version {
		return errors.New("app_version")
	}
	if _, err := screenLaunchRun("/usr/bin/codesign", "--verify", "--deep", "--strict", "-R="+appRequirement(t.TeamID), app); err != nil {
		return errors.New("app_signature")
	}
	if _, err := screenLaunchRun("/usr/sbin/spctl", "--assess", "--type", "execute", app); err != nil {
		return errors.New("app_notarization")
	}
	return nil
}

// appQuitScript asks the app at this path to quit.
func appQuitScript(path string) string {
	q := strings.ReplaceAll(strings.ReplaceAll(path, `\`, `\\`), `"`, `\"`)
	return `tell application "` + q + `" to quit`
}

// quitScratchApp ends the app process pid when its executable lies inside the
// override directory, then waits for its host to stop.
func quitScratchApp(pid int, over, dir string) error {
	out, err := screenLaunchRun("/bin/ps", "-o", "comm=", "-p", strconv.Itoa(pid))
	exe := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(exe, over+"/") {
		return errors.New("not the scratch app")
	}
	if err = syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for i := 0; i < 20; i++ {
		if _, _, running := defaultScreenEnv(resolveStateDir(dir)).readHost(); !running {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("scratch app did not stop")
}
