//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppStagedFolder(t *testing.T) {
	root := privateTemp(t)
	os.WriteFile(filepath.Join(root, screenHostAppExe), []byte("x"), 0600)
	if appStagedFolder(root) != root {
		t.Fatal("exe at the root not found")
	}
	nested := privateTemp(t)
	top := filepath.Join(nested, "Shinphony Hook")
	os.Mkdir(top, 0700)
	if appStagedFolder(nested) != top {
		t.Fatal("single top folder not used")
	}
}

// The Flutter runner's VERSIONINFO carries the pubspec version ("0.1.0+3") as
// ProductVersion; any versioned exe shows the reader works.
func TestAppExeProductVersion(t *testing.T) {
	sys := filepath.Join(os.Getenv("SystemRoot"), "System32", "kernel32.dll")
	if v := exeProductVersion(sys); v == "" || !strings.ContainsAny(v[:1], "0123456789") {
		t.Fatalf("kernel32.dll ProductVersion = %q", v)
	}
	dir := privateTemp(t)
	plain := filepath.Join(dir, screenHostAppExe)
	os.WriteFile(plain, []byte("not a PE file"), 0600)
	if v := exeProductVersion(plain); v != "" {
		t.Fatalf("no VERSIONINFO = %q", v)
	}
	if v := appExeVersion(privateTemp(t)); v != "" {
		t.Fatalf("no exe = %q", v)
	}
}
