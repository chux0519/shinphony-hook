//go:build darwin

package main

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
)

// With the override only the bundle in that directory counts, even when an
// installed app exists in the real locations; an unusable override finds
// nothing at all.
func TestScreenHostAppPathHonoursTheOverride(t *testing.T) {
	_, user := fakeAppRoots(t)
	writeFakeApp(t, user, "Shinphony Hook.app", screenHostBundleID) // the user's app
	scratch := privateTemp(t)
	t.Setenv("SHINPHONY_HOOK_APP_DIR", scratch)
	if got, ok := screenHostAppPath(); ok {
		t.Fatalf("found %q outside the override", got)
	}
	want := writeFakeApp(t, scratch, "Shinphony Hook.app", screenHostBundleID)
	if got, ok := screenHostAppPath(); !ok || got != want {
		t.Fatalf("got %q %v, want %q", got, ok, want)
	}
	t.Setenv("SHINPHONY_HOOK_APP_DIR", "relative")
	if got, ok := screenHostAppPath(); ok {
		t.Fatalf("an invalid override fell back to %q", got)
	}
}

func TestAppInstallPathHonoursTheOverride(t *testing.T) {
	fakeAppRoots(t)
	scratch := privateTemp(t)
	t.Setenv("SHINPHONY_HOOK_APP_DIR", scratch)
	got, err := defaultAppSystem(privateTemp(t)).installPath()
	if err != nil || got != scratch+"/Shinphony Hook.app" {
		t.Fatalf("install path = %q, %v", got, err)
	}
	t.Setenv("SHINPHONY_HOOK_APP_DIR", "relative")
	if got, err = defaultAppSystem(privateTemp(t)).installPath(); err == nil {
		t.Fatalf("invalid override gave %q", got)
	}
}

// Under the override a separate instance is opened (-n): an app with the same
// bundle id may already run from the real location.
func TestLaunchUnderTheOverrideOpensANewInstance(t *testing.T) {
	fakeAppRoots(t)
	scratch := privateTemp(t)
	t.Setenv("SHINPHONY_HOOK_APP_DIR", scratch)
	app := writeFakeApp(t, scratch, "Shinphony Hook.app", screenHostBundleID)
	old := screenLaunchRun
	t.Cleanup(func() { screenLaunchRun = old })
	var ran [][]string
	screenLaunchRun = func(name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return nil, nil
	}
	if err := launchScreenHost("/tmp/state"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"/usr/bin/open", "-n", "-g", "-a", app, "--args", "--background", "--state-dir", "/tmp/state"}}
	if !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran %q, want %q", ran, want)
	}
}

func TestAppCLIRefusesAnInvalidOverride(t *testing.T) {
	t.Setenv("SHINPHONY_HOOK_APP_DIR", "relative")
	var out bytes.Buffer
	dir := privateTemp(t)
	for _, mode := range []string{"status", "check", "install", "update"} {
		out.Reset()
		if err := appCLI(dir, []string{mode, "--json"}, &out); err == nil || !strings.Contains(out.String(), "app_dir_invalid") {
			t.Fatalf("%s: %v %s", mode, err, out.String())
		}
	}
}

// The scratch quit only ends a process whose executable lies inside the
// override directory (here: this test process, which does not).
func TestQuitScratchAppRefusesOtherProcesses(t *testing.T) {
	scratch := privateTemp(t)
	if err := quitScratchApp(os.Getpid(), scratch, privateTemp(t)); err == nil || err.Error() != "not the scratch app" {
		t.Fatalf("quit = %v", err)
	}
}
