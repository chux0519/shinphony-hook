package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppDirOverride(t *testing.T) {
	t.Setenv("SHINPHONY_HOOK_APP_DIR", "")
	if _, set, _ := appDirOverride(); set {
		t.Fatal("unset is not an override")
	}
	dir := privateTemp(t)
	t.Setenv("SHINPHONY_HOOK_APP_DIR", dir)
	if got, set, err := appDirOverride(); !set || err != nil || got != dir {
		t.Fatalf("override = %q %v %v", got, set, err)
	}
	bad := map[string]string{
		"relative": "scratch/apps",
		"missing":  filepath.Join(dir, "missing"),
	}
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0600)
	bad["a file"] = file
	if runtime.GOOS != "windows" {
		link := filepath.Join(privateTemp(t), "link")
		os.Symlink(dir, link)
		bad["a symlink"] = link
	}
	for name, v := range bad {
		t.Setenv("SHINPHONY_HOOK_APP_DIR", v)
		// Set but unusable: an error, never a fallback to the real location.
		if _, set, err := appDirOverride(); !set || err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
