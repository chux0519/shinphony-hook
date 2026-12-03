//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppStagedFolderAndMarker(t *testing.T) {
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
	sys := defaultAppSystem(privateTemp(t))
	if err := sys.mark(root, 2026120301); err != nil || appMarkerSequence(root) != 2026120301 {
		t.Fatal("marker round trip")
	}
	os.WriteFile(filepath.Join(root, appMarkerName), []byte("junk"), 0600)
	if appMarkerSequence(root) != 0 {
		t.Fatal("bad marker read as a release")
	}
}
