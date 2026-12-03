package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only a state dir with the lab's marker records raw payloads; a user's state
// dir (no marker) gets nothing, and neither does a binary that is not managed.
func TestLabCaptureOnlyWithMarker(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, managedPrefix+strings.Repeat("a", 64))
	labCaptureAt(exe, "claude-hook-all", nil, []byte(`{"hook_event_name":"Stop"}`))
	if _, err := os.Stat(filepath.Join(dir, labCaptureFile)); !os.IsNotExist(err) {
		t.Fatalf("captured without the marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, labCaptureMarker), nil, 0600); err != nil {
		t.Fatal(err)
	}
	labCaptureAt(filepath.Join(dir, "shinphony-hook"), "claude-hook-all", nil, []byte(`{}`))
	if _, err := os.Stat(filepath.Join(dir, labCaptureFile)); !os.IsNotExist(err) {
		t.Fatal("captured for an unmanaged binary")
	}
	t.Setenv("HC_TERMINAL_ID", "t9")
	labCaptureAt(exe, "agy-hook", []string{"Stop"}, []byte(`{"a":1}`))
	raw, err := os.ReadFile(filepath.Join(dir, labCaptureFile))
	if err != nil {
		t.Fatal(err)
	}
	var p labRawPayload
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Kind != "agy-hook" || p.Raw != `{"a":1}` || p.Env["HC_TERMINAL_ID"] != "t9" || len(p.Args) != 1 {
		t.Fatalf("captured %+v", p)
	}
	if st, _ := os.Stat(filepath.Join(dir, labCaptureFile)); st.Mode().Perm() != 0600 {
		t.Fatalf("mode %v", st.Mode())
	}
}
