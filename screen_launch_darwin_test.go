package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func consoleUsersPlist(users ...string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>IOConsoleLocked</key>
	<false/>
	<key>IOConsoleUsers</key>
	<array>` + strings.Join(users, "") + `</array>
	<key>IOKitBuildVersion</key>
	<string>example</string>
</dict>
</plist>`)
}

func consoleUser(uid int, onConsole, locked bool) string {
	b := func(v bool) string {
		if v {
			return "<true/>"
		}
		return "<false/>"
	}
	s := "<dict>"
	if locked {
		s += "<key>CGSSessionScreenIsLocked</key><true/><key>CGSSessionScreenLockedTime</key><integer>1700000000</integer>"
	}
	s += "<key>kCGSSessionOnConsoleKey</key>" + b(onConsole)
	s += "<key>kCGSSessionUserIDKey</key><integer>" + strconv.Itoa(uid) + "</integer>"
	s += "<key>kCGSSessionUserNameKey</key><string>example</string></dict>"
	return s
}

func TestConsoleDesktopFromConsoleUsers(t *testing.T) {
	cases := []struct {
		name  string
		users []string
		want  string
	}{
		{"on console", []string{consoleUser(501, true, false)}, "active"},
		{"on console, locked", []string{consoleUser(501, true, true)}, "locked"},
		{"switched away (fast user switching)", []string{consoleUser(501, false, true), consoleUser(502, true, false)}, "none"},
		{"someone else at the console", []string{consoleUser(502, true, false)}, "none"},
		{"nobody logged in", nil, "none"},
	}
	for _, c := range cases {
		got, err := consoleDesktopFromIOReg(consoleUsersPlist(c.users...), 501)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := consoleDesktopFromIOReg([]byte("not a plist"), 501); err == nil {
		t.Error("malformed ioreg output must be an error, not a guess")
	}
}

func TestScreenConsoleDesktopFallsBackToConsoleOwner(t *testing.T) {
	old, oldOwner := screenLaunchRun, consoleOwner
	t.Cleanup(func() { screenLaunchRun, consoleOwner = old, oldOwner })
	screenLaunchRun = func(name string, args ...string) ([]byte, error) { return nil, errors.New("no ioreg") }
	consoleOwner = func() (int, bool) { return os.Getuid(), true }
	if got := screenConsoleDesktop(); got != "active" {
		t.Fatalf("console owned by this user: got %q", got)
	}
	consoleOwner = func() (int, bool) { return os.Getuid() + 1, true }
	if got := screenConsoleDesktop(); got != "none" {
		t.Fatalf("console owned by someone else: got %q", got)
	}
}

func TestScreenConsoleDesktopReadsIOReg(t *testing.T) {
	old := screenLaunchRun
	t.Cleanup(func() { screenLaunchRun = old })
	var ran []string
	screenLaunchRun = func(name string, args ...string) ([]byte, error) {
		ran = append([]string{name}, args...)
		return consoleUsersPlist(consoleUser(os.Getuid(), true, true)), nil
	}
	if got := screenConsoleDesktop(); got != "locked" {
		t.Fatalf("got %q", got)
	}
	if want := []string{"/usr/sbin/ioreg", "-n", "Root", "-d1", "-a"}; !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran %q, want %q", ran, want)
	}
}

func writeFakeApp(t *testing.T, dir, name, bundleID string) string {
	t.Helper()
	app := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Join(app, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleName</key><string>Example</string>` +
		`<key>CFBundleIdentifier</key><string>` + bundleID + `</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return app
}

func fakeAppRoots(t *testing.T) (system, user string) {
	t.Helper()
	root := t.TempDir()
	system, user = filepath.Join(root, "Applications"), filepath.Join(root, "home", "Applications")
	for _, d := range []string{system, user} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := screenAppRoots
	screenAppRoots = func() []string { return []string{system, user} }
	t.Cleanup(func() { screenAppRoots = old })
	return system, user
}

func TestScreenHostAppPathFindsTheBundleByID(t *testing.T) {
	system, user := fakeAppRoots(t)
	if _, ok := screenHostAppPath(); ok {
		t.Fatal("nothing installed")
	}
	writeFakeApp(t, system, "Other.app", "net.example.other")
	writeFakeApp(t, system, "Shinphony Hook Copy.app", "net.example.hook")
	if _, ok := screenHostAppPath(); ok {
		t.Fatal("only the Hook App's bundle id counts")
	}
	want := writeFakeApp(t, user, "Renamed.app", screenHostBundleID)
	if got, ok := screenHostAppPath(); !ok || got != want {
		t.Fatalf("~/Applications: got %q %v, want %q", got, ok, want)
	}
	want = writeFakeApp(t, system, "Shinphony Hook.app", screenHostBundleID)
	if got, ok := screenHostAppPath(); !ok || got != want {
		t.Fatalf("/Applications comes first: got %q %v, want %q", got, ok, want)
	}
}

func TestScreenHostAppPathIgnoresLinkedBundles(t *testing.T) {
	system, _ := fakeAppRoots(t)
	real := writeFakeApp(t, t.TempDir(), "Elsewhere.app", screenHostBundleID)
	if err := os.Symlink(real, filepath.Join(system, "Shinphony Hook.app")); err != nil {
		t.Fatal(err)
	}
	if got, ok := screenHostAppPath(); ok {
		t.Fatalf("a link into another directory is not an installed app: %q", got)
	}
}

func TestLaunchScreenHostOpensTheInstalledAppByPath(t *testing.T) {
	_, user := fakeAppRoots(t)
	old := screenLaunchRun
	t.Cleanup(func() { screenLaunchRun = old })
	var ran [][]string
	screenLaunchRun = func(name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return nil, nil
	}
	state := "/tmp/hook state"
	if err := launchScreenHost(state); err == nil {
		t.Fatal("nothing installed: an error, and no open by bundle id that could wake a dev build")
	}
	if len(ran) != 0 {
		t.Fatalf("ran %q without an installed app", ran)
	}
	writeFakeApp(t, t.TempDir(), "Shinphony Hook.app", screenHostBundleID) // a dev build elsewhere
	installed := writeFakeApp(t, user, "Shinphony Hook.app", screenHostBundleID)
	if err := launchScreenHost(state); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"/usr/bin/open", "-g", "-a", installed, "--args", "--background", "--state-dir", state}}
	if !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran %q, want %q", ran, want)
	}
	screenLaunchRun = func(string, ...string) ([]byte, error) {
		return []byte("Unable to find application"), errors.New("exit status 1")
	}
	if err := launchScreenHost(state); err == nil {
		t.Fatal("a failed open is an error")
	}
}

func TestScreenHostBundleID(t *testing.T) {
	if screenHostBundleID != "net.potafree.shinphony.hook" {
		t.Fatal(screenHostBundleID)
	}
}
