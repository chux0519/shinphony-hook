//go:build darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
		// Only the instance launched from this bundle path; another copy
		// with the same bundle id (a test install) keeps running.
		quit:    quitAppAt,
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

// appQuitJXA (JavaScript for Automation; argv: bundle path, bundle id) asks
// the running apps with this bundle id whose bundle is at that path to quit
// (NSRunningApplication.terminate: a normal quit, so applicationWillTerminate
// runs), waits up to 4 s re-reading the running apps, and prints
// "<still running> <matched>".
const appQuitJXA = `ObjC.import('AppKit');
function run(argv) {
  const want = $(argv[0]).stringByResolvingSymlinksInPath.js;
  // Re-read each time: a terminated app's object does not update while we wait.
  function mine() {
    return $.NSRunningApplication.runningApplicationsWithBundleIdentifier(argv[1]).js.filter(function (a) {
      const u = a.bundleURL;
      return !u.isNil() && u.path.stringByResolvingSymlinksInPath.js === want;
    });
  }
  const matched = mine();
  matched.forEach(function (a) { a.terminate; });
  let left = matched.length;
  for (let i = 0; i < 16 && left > 0; i++) {
    delay(0.25);
    left = mine().length;
  }
  return left + ' ' + matched.length;
}`

// quitAppAt quits the Hook App instance running from the bundle at path, if
// any, and waits for it to end.
func quitAppAt(path string) error {
	for try := 0; try < 4; try++ {
		out, err := screenLaunchRun("/usr/bin/osascript", "-l", "JavaScript", "-e", appQuitJXA, path, hookAppBundleID)
		if err != nil {
			return err
		}
		fields := strings.Fields(string(out))
		if len(fields) == 2 && fields[0] == "0" {
			return nil
		}
	}
	return errors.New("app did not quit")
}
