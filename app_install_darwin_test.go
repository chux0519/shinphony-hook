//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func fakeBundle(t *testing.T, id, version string) string {
	t.Helper()
	app := filepath.Join(privateTemp(t), screenHostAppName)
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0700); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
		`<key>CFBundleIdentifier</key><string>` + id + `</string>` +
		`<key>CFBundleVersion</key><string>` + version + `</string>` +
		`<key>CFBundleExecutable</key><string>Shinphony Hook</string></dict></plist>`
	os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0600)
	os.WriteFile(filepath.Join(app, "Contents", "MacOS", "Shinphony Hook"), []byte("#!/bin/sh\n"), 0700)
	return app
}

func TestAppBundleSequence(t *testing.T) {
	if got := appBundleSequence(fakeBundle(t, hookAppBundleID, "2026120301")); got != 2026120301 {
		t.Fatalf("sequence = %d", got)
	}
	if got := appBundleSequence(fakeBundle(t, hookAppBundleID, "1.0.0")); got != 0 {
		t.Fatalf("a non-release version = %d, want 0", got)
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
	app := fakeBundle(t, hookAppBundleID, "2026120301")
	if err := verifyMacApp(app, appTarget{BundleID: hookAppBundleID, TeamID: "ABCDE12345"}); err == nil {
		t.Fatal("unsigned bundle accepted")
	}
	other := fakeBundle(t, "net.example.other", "2026120301")
	if err := verifyMacApp(other, appTarget{BundleID: hookAppBundleID, TeamID: "ABCDE12345"}); err == nil {
		t.Fatal("other bundle id accepted")
	}
}

func TestAppQuitScriptQuotesThePath(t *testing.T) {
	got := appQuitScript(`/Users/x/Applications/A "B" \ C.app`)
	want := `tell application "/Users/x/Applications/A \"B\" \\ C.app" to quit`
	if got != want {
		t.Fatalf("script = %s", got)
	}
}
