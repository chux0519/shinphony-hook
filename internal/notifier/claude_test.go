package notifier

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestClaudeInstallRoundTrip(t *testing.T) {
	s := fixtureStore(t)
	p := filepath.Join(s.dir, "settings.json")
	exe := filepath.Join(s.dir, "a b", "notify")
	original := []byte(`{"custom":9007199254740993,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"other"}]}]}}`)
	os.WriteFile(p, original, 0600)
	for i := 0; i < 2; i++ {
		if e := s.configureAgent("claude", p, exe, true, proposedClaude); e != nil {
			t.Fatal(e)
		}
	}
	raw, _ := os.ReadFile(p)
	var doc map[string]json.RawMessage
	json.Unmarshal(raw, &doc)
	if string(doc["custom"]) != "9007199254740993" {
		t.Fatal("changed unknown number")
	}
	var hooks map[string][]json.RawMessage
	json.Unmarshal(doc["hooks"], &hooks)
	if len(hooks["Stop"]) != 2 || len(hooks["Notification"]) != 1 {
		t.Fatal("lost hooks or duplicated install")
	}
	if e := s.uninstallAgent("claude"); e != nil {
		t.Fatal(e)
	}
	raw, _ = os.ReadFile(p)
	if string(raw) != string(original) {
		t.Fatal("not exact restore")
	}
}
func TestClaudeEvents(t *testing.T) {
	for _, tc := range []struct{ raw, status string }{
		{`{"hook_event_name":"Stop","session_id":"s"}`, ""},
		{`{"hook_event_name":"Notification","session_id":"s","notification_type":"permission_prompt"}`, "attention"},
		{`{"hook_event_name":"Stop","session_id":"s","stop_hook_active":true}`, ""},
		{`{"hook_event_name":"SubagentStop","session_id":"s"}`, ""},
		{`{"hook_event_name":"Notification","session_id":"s","notification_type":"idle_prompt"}`, ""},
	} {
		e, ok := claudeEvent([]byte(tc.raw))
		if ok != (tc.status != "") || e.Status != tc.status {
			t.Fatal(tc, e, ok)
		}
	}
}
func TestClaudeConflicts(t *testing.T) {
	for _, raw := range []string{`null`, `{"hooks":null}`, `{"disableAllHooks":true}`, `{"hooks":{"Stop":42}}`,
		`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"python3 scripts/notify.py send completed"}]}]}}`} {
		if _, e := proposedClaude([]byte(raw), "/bin/notify"); e == nil {
			t.Fatal(raw)
		}
	}
	// Our name elsewhere (permission rules, project paths) is not a conflict.
	if _, e := proposedClaude([]byte(`{"permissions":{"allow":["Read(/src/ShinphonyAgent/**)"]}}`), "/bin/notify"); e != nil {
		t.Fatal(e)
	}
}

// Claude Code and other tools (MemSpace) rewrite settings.json after install.
// Our hooks are re-added or removed in place; other changes survive.
func TestClaudeMergesForeignEdits(t *testing.T) {
	s := fixtureStore(t)
	p := filepath.Join(s.dir, "settings.json")
	os.WriteFile(p, []byte(`{"theme":"dark"}`), 0600)
	cfg := func(exe string) {
		t.Helper()
		if e := s.configureAgentWith("claude", p, exe, true, proposedClaude, stripClaude); e != nil {
			t.Fatal(e)
		}
	}
	cfg(filepath.Join(s.dir, "agent-1"))
	// Another tool rewrote the file and dropped our hooks (seen on a user machine).
	other := `{"theme":"light","model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"memspace hook claude"}]}]}}`
	os.WriteFile(p, []byte(other), 0600)
	cfg(filepath.Join(s.dir, "shinphony-hook-2"))
	cfg(filepath.Join(s.dir, "shinphony-hook-2"))
	raw, _ := os.ReadFile(p)
	text := string(raw)
	if strings.Count(text, "claude-hook-all") != len(claudeHookEvents) || strings.Contains(text, "agent-1") || !strings.Contains(text, "memspace hook claude") || !strings.Contains(text, `"light"`) {
		t.Fatal(text)
	}
	// Edited again while ours is present: still exactly one set of hooks.
	var doc map[string]any
	json.Unmarshal(raw, &doc)
	doc["model"] = "sonnet"
	edited, _ := json.Marshal(doc)
	os.WriteFile(p, edited, 0600)
	cfg(filepath.Join(s.dir, "shinphony-hook-3"))
	raw, _ = os.ReadFile(p)
	if strings.Count(string(raw), "claude-hook-all") != len(claudeHookEvents) || !strings.Contains(string(raw), "shinphony-hook-3") {
		t.Fatal(string(raw))
	}
	// Uninstall after a further edit removes only ours.
	json.Unmarshal(raw, &doc)
	doc["theme"] = "dark-daltonized"
	edited, _ = json.Marshal(doc)
	os.WriteFile(p, edited, 0600)
	if e := s.uninstallAgentWith("claude", stripClaude); e != nil {
		t.Fatal(e)
	}
	raw, _ = os.ReadFile(p)
	if strings.Contains(string(raw), "claude-hook-all") || !strings.Contains(string(raw), "memspace hook claude") || !strings.Contains(string(raw), "dark-daltonized") {
		t.Fatal(string(raw))
	}
	if _, e := s.installRecord("claude"); !os.IsNotExist(e) {
		t.Fatal("record left behind")
	}
}

func TestStripClaudeUntouched(t *testing.T) {
	for _, raw := range []string{``, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x"}]}]}}`, "{\n  \"a\": 1\n}"} {
		if out, e := stripClaude([]byte(raw)); e != nil || string(out) != raw {
			t.Fatal(raw, string(out), e)
		}
	}
}

// Lab finding A (iter-20261120-p3-lab): Claude's answer in the terminal fires
// only PostToolUse, so it is installed for every tool. The user's own
// PostToolUse hooks stay; install is idempotent; strip restores the file
// byte for byte.
func TestClaudeInstallsPostToolUseForEveryTool(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("not installed on Windows (TestClaudeTargetPerOS)")
	}
	s := fixtureStore(t)
	p := filepath.Join(s.dir, "settings.json")
	exe := filepath.Join(s.dir, "notify")
	original := []byte(`{"hooks":{"PostToolUse":[{"matcher":"Edit|Write","hooks":[{"type":"command","command":"prettier --write"}]}]}}`)
	os.WriteFile(p, original, 0600)
	var once []byte
	for i := 0; i < 2; i++ {
		if e := s.configureAgent("claude", p, exe, true, proposedClaude); e != nil {
			t.Fatal(e)
		}
		raw, _ := os.ReadFile(p)
		if i == 1 && string(raw) != string(once) {
			t.Fatalf("a second install changed the file:\n%s\n%s", once, raw)
		}
		once = raw
	}
	var doc struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	json.Unmarshal(once, &doc)
	ours, theirs := "", false
	for _, g := range doc.Hooks["PostToolUse"] {
		for _, h := range g.Hooks {
			if strings.HasSuffix(h.Command, " claude-hook-all") {
				ours = g.Matcher
			}
			theirs = theirs || (h.Command == "prettier --write" && g.Matcher == "Edit|Write")
		}
	}
	if ours != "*" || !theirs {
		t.Fatalf("PostToolUse: ours matcher %q, the user's kept %v: %s", ours, theirs, once)
	}
	if e := s.uninstallAgent("claude"); e != nil {
		t.Fatal(e)
	}
	if raw, _ := os.ReadFile(p); string(raw) != string(original) {
		t.Fatalf("not an exact restore:\n%s", raw)
	}
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// Per OS: PostToolUse ('*') only where a hook is a direct exec; Windows runs
// each handler through PowerShell, so it is not installed there. Each target
// is idempotent and strips back to the original bytes, and strip removes our
// handlers from every event (an upgrade or downgrade across the change).
func TestClaudeTargetPerOS(t *testing.T) {
	original := []byte(`{"hooks":{"PostToolUse":[{"matcher":"Edit|Write","hooks":[{"type":"command","command":"prettier --write"}]}]}}`)
	for _, goos := range []string{"darwin", "linux", "windows"} {
		target := claudeTarget(goos)
		once, err := target.propose(original, "/opt/shinphony/shinphony-hook")
		if err != nil {
			t.Fatal(goos, err)
		}
		// A reinstall is strip then propose, as configureAgent does.
		stripped, err := target.strip(once)
		if err != nil {
			t.Fatal(goos, err)
		}
		twice, err := target.propose(stripped, "/opt/shinphony/shinphony-hook")
		if err != nil || !sameJSON(twice, once) {
			t.Fatalf("%s: a second install changed the file: %v", goos, err)
		}
		var doc struct {
			Hooks map[string][]struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		json.Unmarshal(once, &doc)
		ours := false
		for _, g := range doc.Hooks["PostToolUse"] {
			for _, h := range g.Hooks {
				ours = ours || strings.Contains(h.Command, "claude-hook-all")
			}
		}
		if ours != (goos != "windows") {
			t.Fatalf("%s: our PostToolUse installed = %v", goos, ours)
		}
		for _, strip := range []hookTarget{target, claudeTarget("darwin"), claudeTarget("windows")} {
			back, err := strip.strip(once)
			if err != nil || !sameJSON(back, original) {
				t.Fatalf("%s: strip did not restore the original: %s %v", goos, back, err)
			}
		}
	}
}
