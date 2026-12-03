//go:build windows

package main

import (
	"os"
	"path/filepath"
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
