//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func stubScreenLaunch(t *testing.T, candidates []string, running bool) *[][]string {
	t.Helper()
	oldCandidates, oldRun, oldRunning, oldUser := screenAppCandidates, screenLaunchRun, screenAppRunning, screenUserID
	t.Cleanup(func() {
		screenAppCandidates, screenLaunchRun, screenAppRunning, screenUserID = oldCandidates, oldRun, oldRunning, oldUser
	})
	screenAppCandidates = func() []string { return candidates }
	screenAppRunning = func(string) bool { return running }
	screenUserID = func() (string, string, error) { return "someone", "EXAMPLE", nil }
	calls := &[][]string{}
	screenLaunchRun = func(name string, args ...string) ([]byte, error) {
		call := append([]string{filepath.Base(name)}, args...)
		// The task file exists only during the create call: keep its text.
		for i, a := range args {
			if a == "/xml" && i+1 < len(args) {
				b, err := os.ReadFile(args[i+1])
				if err != nil {
					t.Errorf("task file unreadable during create: %v", err)
				}
				call = append(call, "XML:"+decodeUTF16File(b))
			}
		}
		*calls = append(*calls, call)
		return nil, nil
	}
	return calls
}

func decodeUTF16File(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
	}
	return string(utf16.Decode(u))
}

func TestScreenHostAppPathTakesTheFirstRegularFile(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing", screenHostAppExe)
	asDir := filepath.Join(dir, "asdir", screenHostAppExe)
	if err := os.MkdirAll(asDir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real", screenHostAppExe)
	os.MkdirAll(filepath.Dir(real), 0o700)
	if err := os.WriteFile(real, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(dir, "later", screenHostAppExe)
	os.MkdirAll(filepath.Dir(later), 0o700)
	os.WriteFile(later, []byte("MZ"), 0o600)

	stubScreenLaunch(t, []string{missing, asDir, real, later}, false)
	if got, ok := screenHostAppPath(); !ok || got != real {
		t.Fatalf("got %q %v, want %q", got, ok, real)
	}
	stubScreenLaunch(t, []string{missing, asDir}, false)
	if got, ok := screenHostAppPath(); ok {
		t.Fatalf("found %q without an app", got)
	}
}

func TestScreenAppCandidatesDefault(t *testing.T) {
	t.Setenv("LOCALAPPDATA", `C:\Users\someone\AppData\Local`)
	got := defaultScreenAppCandidates(`C:\Users\someone\.shinphony-agent\shinphony-hook-abc.exe`)
	want := []string{
		`C:\Users\someone\.shinphony-agent\hook-app\shinphony_hook_app.exe`,
		`C:\Users\someone\AppData\Local\Programs\Shinphony Hook\shinphony_hook_app.exe`,
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
	t.Setenv("LOCALAPPDATA", "")
	if got := defaultScreenAppCandidates(`C:\h\hook.exe`); len(got) != 1 {
		t.Fatalf("without LOCALAPPDATA: %q", got)
	}
}

func TestLaunchScreenHostRegistersAndRunsTheTask(t *testing.T) {
	app := filepath.Join(t.TempDir(), screenHostAppExe)
	os.WriteFile(app, []byte("MZ"), 0o600)
	calls := stubScreenLaunch(t, []string{app}, false)
	if err := launchScreenHost(`C:\Users\someone\.shinphony-agent`); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls %q", *calls)
	}
	create, run := (*calls)[0], (*calls)[1]
	if create[0] != "schtasks.exe" || create[1] != "/create" || create[2] != "/tn" || create[3] != screenHostTaskName ||
		create[4] != "/xml" || create[6] != "/f" {
		t.Fatalf("create %q", create)
	}
	xml := create[len(create)-1]
	if !strings.Contains(xml, "<Command>"+app+"</Command>") || !strings.Contains(xml, `<UserId>EXAMPLE\someone</UserId>`) ||
		!strings.Contains(xml, `<Arguments>--background --state-dir &#34;C:\Users\someone\.shinphony-agent&#34;</Arguments>`) {
		t.Fatalf("task XML %s", xml)
	}
	if _, err := os.Stat(create[5]); !os.IsNotExist(err) {
		t.Fatalf("task file left behind: %v", err)
	}
	if strings.Join(run, " ") != "schtasks.exe /run /tn "+screenHostTaskName {
		t.Fatalf("run %q", run)
	}
}

func TestLaunchScreenHostLeavesARunningAppAlone(t *testing.T) {
	app := filepath.Join(t.TempDir(), screenHostAppExe)
	os.WriteFile(app, []byte("MZ"), 0o600)
	calls := stubScreenLaunch(t, []string{app}, true)
	if err := launchScreenHost(""); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatalf("a running app was launched again: %q", *calls)
	}
}

func TestLaunchScreenHostWithoutAppOrWithFailingSchtasks(t *testing.T) {
	stubScreenLaunch(t, nil, false)
	if err := launchScreenHost(""); err == nil {
		t.Fatal("launched without an app")
	}
	app := filepath.Join(t.TempDir(), screenHostAppExe)
	os.WriteFile(app, []byte("MZ"), 0o600)
	stubScreenLaunch(t, []string{app}, false)
	screenLaunchRun = func(string, ...string) ([]byte, error) { return []byte("ERROR: denied"), errors.New("exit 1") }
	if err := launchScreenHost(""); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err %v", err)
	}
}

// The real console session: whatever it is, the answer is one of the three.
func TestScreenConsoleDesktopLive(t *testing.T) {
	switch d := screenConsoleDesktop(); d {
	case "active", "locked", "none":
		t.Logf("console desktop: %s", d)
	default:
		t.Fatalf("desktop %q", d)
	}
}

// Live: SHINPHONY_LIVE_SCREEN_LAUNCH=1 builds a stand-in app, launches it from
// this (non-interactive) session through the scheduled task and checks that it
// ran in the console session; a second launch while it runs starts nothing.
// Removes the task afterwards. Needs a signed-in console user.
func TestLaunchScreenHostLive(t *testing.T) {
	if os.Getenv("SHINPHONY_LIVE_SCREEN_LAUNCH") != "1" {
		t.Skip("set SHINPHONY_LIVE_SCREEN_LAUNCH=1")
	}
	if screenConsoleDesktop() == "none" {
		t.Skip("nobody signed in at the console")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, screenHostAppExe)
	build := exec.Command("go", "build", "-ldflags", "-H=windowsgui", "-o", app, "./testdata/screenhoststub")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build stub: %v\n%s", err, out)
	}
	old := screenAppCandidates
	screenAppCandidates = func() []string { return []string{app} }
	t.Cleanup(func() {
		screenAppCandidates = old
		exec.Command(filepath.Join(windowsSystemDir(), "schtasks.exe"), "/delete", "/tn", screenHostTaskName, "/f").Run()
	})
	if err := launchScreenHost(""); err != nil {
		t.Fatal(err)
	}
	marker := app + ".ran"
	deadline := time.Now().Add(5 * time.Second)
	var b []byte
	for time.Now().Before(deadline) {
		if b, _ = os.ReadFile(marker); len(b) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	console := windows.WTSGetActiveConsoleSessionId()
	if string(b) != fmt.Sprint(console) {
		t.Fatalf("stub ran in session %q, console is %d", b, console)
	}
	if !screenAppRunning(app) {
		t.Fatal("running stub not found")
	}
	os.Remove(marker)
	if err := launchScreenHost(""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a second instance started while the first runs")
	}
	for screenAppRunning(app) && time.Now().Before(deadline.Add(5*time.Second)) {
		time.Sleep(100 * time.Millisecond)
	}
}
