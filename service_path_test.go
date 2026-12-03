package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSameServicePathWindowsIgnoresSlashesCaseAndTrailingSeparators(t *testing.T) {
	same := [][2]string{
		{`C:\Users\alice\.shinphony-notify`, `C:/Users/alice/.shinphony-notify`},
		{`C:\Users\alice\.shinphony-notify`, `c:\users\ALICE\.shinphony-notify\`},
		{`C:\Users\alice\.shinphony-agent\bin\hook.exe`, `C:/Users/alice/.shinphony-agent/./bin/hook.exe`},
		{`C:\Users\alice\.shinphony-agent`, `C:\Users\alice\x\..\.shinphony-agent`},
	}
	for _, p := range same {
		if !sameServicePath("windows", p[0], p[1]) {
			t.Errorf("windows: %q and %q should be the same path", p[0], p[1])
		}
	}
	differ := [][2]string{
		{`C:\Users\alice\.shinphony-notify`, `C:\Users\other\.shinphony-notify`},
		{`C:\Users\alice\.shinphony-notify`, `D:\Users\alice\.shinphony-notify`},
		{`C:\Users\alice\.shinphony-notify`, ``},
	}
	for _, p := range differ {
		if sameServicePath("windows", p[0], p[1]) {
			t.Errorf("windows: %q and %q must differ", p[0], p[1])
		}
	}
}

func TestSameServicePathPosixIsCleanedButCaseSensitive(t *testing.T) {
	if !sameServicePath("linux", "/home/u/.shinphony-notify/", "/home/u/./.shinphony-notify") {
		t.Error("cleaned posix paths should match")
	}
	if sameServicePath("linux", "/home/u/.shinphony-notify", "/home/U/.shinphony-notify") {
		t.Error("posix paths are case-sensitive")
	}
	if sameServicePath("darwin", `/Users/u/a\b`, "/Users/u/a/b") {
		t.Error("a backslash is a file name character on posix")
	}
}

func TestServiceDirOfIsTheExecutablesFolder(t *testing.T) {
	if !sameServiceDir("windows", `C:/Users/alice/.shinphony-agent/hook.exe`, `C:\Users\alice\.shinphony-agent`) {
		t.Error("windows: the running executable's folder is the state folder")
	}
	if sameServiceDir("windows", `C:/Users/alice/elsewhere/hook.exe`, `C:\Users\alice\.shinphony-agent`) {
		t.Error("windows: another folder is not the state folder")
	}
	if !sameServiceDir("linux", "/home/u/.shinphony-agent/hook", "/home/u/.shinphony-agent/") {
		t.Error("posix: same folder")
	}
}

func TestSameServicePathOnThisPlatform(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".shinphony-notify")
	if !sameServicePath(runtime.GOOS, dir, filepath.Clean(dir+string(filepath.Separator))) {
		t.Fatalf("%q with a trailing separator should match", dir)
	}
	slashed := filepath.ToSlash(dir)
	if got, want := sameServicePath(runtime.GOOS, dir, slashed), true; got != want {
		t.Fatalf("%q vs %q: got %v", dir, slashed, got)
	}
	upper := strings.ToUpper(dir)
	if got, want := sameServicePath(runtime.GOOS, dir, upper), runtime.GOOS == "windows"; got != want {
		t.Fatalf("%q vs %q on %s: got %v, want %v", dir, upper, runtime.GOOS, got, want)
	}
	exe := filepath.Join(dir, "hook.exe")
	if !sameServiceDir(runtime.GOOS, filepath.ToSlash(exe), dir) {
		t.Fatalf("%q is inside %q", exe, dir)
	}
}
