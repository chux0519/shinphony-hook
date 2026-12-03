//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fakeBundle(t *testing.T, id, short, build string) string {
	t.Helper()
	app := filepath.Join(privateTemp(t), screenHostAppName)
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0700); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
		`<key>CFBundleIdentifier</key><string>` + id + `</string>` +
		`<key>CFBundleShortVersionString</key><string>` + short + `</string>` +
		`<key>CFBundleVersion</key><string>` + build + `</string>` +
		`<key>CFBundleExecutable</key><string>Shinphony Hook</string></dict></plist>`
	os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0600)
	os.WriteFile(filepath.Join(app, "Contents", "MacOS", "Shinphony Hook"), []byte("#!/bin/sh\n"), 0700)
	return app
}

func TestAppBundleVersion(t *testing.T) {
	if got := appBundleVersion(fakeBundle(t, hookAppBundleID, "0.1.0", "2")); got != "0.1.0+2" {
		t.Fatalf("version = %q", got)
	}
	if got := appBundleVersion(filepath.Join(privateTemp(t), "missing.app")); got != "" {
		t.Fatalf("missing bundle = %q", got)
	}
}

func TestAppRequirementNamesBundleAndTeam(t *testing.T) {
	want := `identifier "net.potafree.shinphony.hook" and anchor apple generic and certificate leaf[subject.OU] = "ABCDE12345"`
	if got := appRequirement("ABCDE12345"); got != want {
		t.Fatalf("requirement = %s", got)
	}
}

// An unsigned (or ad-hoc) bundle with the right id is refused: the designated
// requirement needs the Developer ID team.
func TestAppVerifyRefusesAnUnsignedBundle(t *testing.T) {
	tg := appTarget{BundleID: hookAppBundleID, TeamID: "ABCDE12345", Version: "0.1.0+2"}
	app := fakeBundle(t, hookAppBundleID, "0.1.0", "2")
	if err := verifyMacApp(app, tg); err == nil || err.Error() != "app_signature" {
		t.Fatalf("unsigned bundle: %v", err)
	}
	other := fakeBundle(t, "net.example.other", "0.1.0", "2")
	if err := verifyMacApp(other, tg); err == nil || err.Error() != "app_identity" {
		t.Fatalf("other bundle id: %v", err)
	}
}

// The unpacked bundle must be the version the signed metadata names.
func TestAppVerifyRefusesAnotherVersion(t *testing.T) {
	app := fakeBundle(t, hookAppBundleID, "0.1.0", "1")
	err := verifyMacApp(app, appTarget{BundleID: hookAppBundleID, TeamID: "ABCDE12345", Version: "0.1.0+2"})
	if err == nil || err.Error() != "app_version" {
		t.Fatalf("version mismatch: %v", err)
	}
}

// Quitting targets only the instance launched from the bundle being replaced:
// a quit event by name or bundle id would reach every app with that id (a
// second copy, e.g. a test install, quit during a real update).
func TestAppQuitTargetsTheInstanceAtThePath(t *testing.T) {
	old := screenLaunchRun
	t.Cleanup(func() { screenLaunchRun = old })
	var ran [][]string
	screenLaunchRun = func(name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return []byte("0 1\n"), nil
	}
	path := `/Users/x/Applications/A "B" \ C.app`
	if err := quitAppAt(path); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || ran[0][0] != "/usr/bin/osascript" || ran[0][1] != "-l" || ran[0][2] != "JavaScript" {
		t.Fatalf("ran %q", ran)
	}
	script, args := ran[0][4], ran[0][5:]
	if !reflect.DeepEqual(args, []string{path, hookAppBundleID}) {
		t.Fatalf("args %q: the path goes as an argument, never into the script", args)
	}
	for _, want := range []string{"runningApplicationsWithBundleIdentifier", "bundleURL", "stringByResolvingSymlinksInPath", "terminate"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %s", want)
		}
	}
	if strings.Contains(script, "tell application") {
		t.Fatal("a quit by application name reaches every instance")
	}
	// Still running after the wait: an error.
	screenLaunchRun = func(string, ...string) ([]byte, error) { return []byte("1 1\n"), nil }
	if err := quitAppAt(path); err == nil {
		t.Fatal("an instance that did not quit is not an error")
	}
}

// The script itself: for a bundle path nothing runs from, it terminates
// nothing (the id given is one no app has).
func TestAppQuitScriptRunsAndMatchesNothingElsewhere(t *testing.T) {
	out, err := screenLaunchRun("/usr/bin/osascript", "-l", "JavaScript", "-e", appQuitJXA,
		filepath.Join(privateTemp(t), "Nothing.app"), "net.example.no-such-app")
	if err != nil || strings.TrimSpace(string(out)) != "0 0" {
		t.Fatalf("script = %q, %v", out, err)
	}
}
