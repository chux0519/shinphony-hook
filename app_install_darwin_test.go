//go:build darwin

package main

import (
	"os"
	"path/filepath"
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

func TestAppQuitScriptQuotesThePath(t *testing.T) {
	got := appQuitScript(`/Users/x/Applications/A "B" \ C.app`)
	want := `tell application "/Users/x/Applications/A \"B\" \\ C.app" to quit`
	if got != want {
		t.Fatalf("script = %s", got)
	}
}
