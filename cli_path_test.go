package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readCLIPath(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "cli.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err = json.Unmarshal(b, &m); err != nil {
		t.Fatalf("cli.json = %q", b)
	}
	return m
}

func managedName() string {
	n := managedPrefix + strings.Repeat("a", 64)
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

func TestWriteCLIPath(t *testing.T) {
	dir := privateTemp(t)
	first := filepath.Join(dir, managedName())
	if err := writeCLIPath(dir, first); err != nil {
		t.Fatal(err)
	}
	if m := readCLIPath(t, dir); m["v"] != float64(1) || m["path"] != first || len(m) != 2 {
		t.Fatalf("cli.json = %v", m)
	}
	if runtime.GOOS != "windows" {
		if err := privatePath(filepath.Join(dir, "cli.json"), false); err != nil {
			t.Fatalf("cli.json is not private: %v", err)
		}
	}
	second := filepath.Join(dir, managedPrefix+strings.Repeat("b", 64))
	if err := writeCLIPath(dir, second); err != nil {
		t.Fatal(err)
	}
	if m := readCLIPath(t, dir); m["path"] != second {
		t.Fatalf("not replaced: %v", m)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".cli") {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
}

func TestWriteCLIPathSurvivesStaleTemp(t *testing.T) {
	dir := privateTemp(t)
	os.WriteFile(filepath.Join(dir, ".cli.json.tmp"), []byte("junk"), 0600)
	exe := filepath.Join(dir, managedName())
	if err := writeCLIPath(dir, exe); err != nil {
		t.Fatal(err)
	}
	if m := readCLIPath(t, dir); m["path"] != exe {
		t.Fatalf("cli.json = %v", m)
	}
}

func TestWriteCLIPathNeedsAbsolutePath(t *testing.T) {
	dir := privateTemp(t)
	if err := writeCLIPath(dir, "shinphony-hook"); err == nil {
		t.Fatal("relative path accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "cli.json")); !os.IsNotExist(err) {
		t.Fatal("cli.json written for a relative path")
	}
}

func TestRecordServingCLIOnlyForTheManagedCopy(t *testing.T) {
	dir := privateTemp(t)
	other := privateTemp(t)
	// A development build or a binary elsewhere is not the installed CLI.
	for _, exe := range []string{
		filepath.Join(other, managedName()),
		filepath.Join(dir, "shinphony-hook"),
		filepath.Join(dir, managedPrefix+"short"),
	} {
		recordServingCLI(dir, exe)
		if _, err := os.Stat(filepath.Join(dir, "cli.json")); !os.IsNotExist(err) {
			t.Fatalf("recorded %s", exe)
		}
	}
	exe := filepath.Join(dir, managedName())
	recordServingCLI(dir, exe)
	if m := readCLIPath(t, dir); m["path"] != exe {
		t.Fatalf("cli.json = %v", m)
	}
}
