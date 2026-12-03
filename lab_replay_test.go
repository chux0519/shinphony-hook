//go:build !windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The recorded set (P3, part 9): every run under testdata/lab replays
// through the real Hook (this test binary as the managed hook), the real relay
// code and the phone sink, with no agent, and passes the lab's checks with
// the pushes the real run got. Slow-ish (a relay per run): CI runs it without
// -race, like the generated corpora.
func TestLabReplayRecorded(t *testing.T) {
	if _, ok := relayOracle("lab_relay.mjs"); !ok {
		t.Skip("node or tool/lab_relay.mjs is missing (the relay runs on node)")
	}
	dirs, err := labRecordings(filepath.Join("testdata", "lab"))
	if err != nil {
		t.Fatal(err)
	}
	repo, _ := os.Getwd()
	for _, dir := range dirs {
		name := strings.TrimPrefix(dir, filepath.Join("testdata", "lab")+string(filepath.Separator))
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			ok, err := labReplay(dir, labReplayOptions{work: filepath.Join(os.TempDir(), "shinphony-lab-replay"), repo: repo, log: &out}, &out)
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if !ok {
				t.Fatalf("replay failed:\n%s", out.String())
			}
		})
	}
}

// Review rule M84: a recording names no real home, user, host or path.
func TestLabRecordingsAreRedacted(t *testing.T) {
	var files []string
	filepath.WalkDir(filepath.Join("testdata", "lab"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) == 0 {
		t.Fatal("no recordings under testdata/lab")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range labRedactionProblems(f, raw, labLocalNames()) {
			t.Error(p)
		}
	}
}

// The check itself catches what a leaked recording would hold.
func TestLabRedactionCheck(t *testing.T) {
	for _, leak := range []string{
		`{"cwd":"/Users/alice/repo"}`,
		`{"transcript_path":"/home/bob/.claude/projects/x.jsonl"}`,
		`{"cwd":"/private/var/folders/lp/x/T/shinphony-lab/run/repo"}`,
		`{"socket":"/Volumes/Work/x.sock"}`,
		`"env":{"HC_TERMINAL_SOCKET":"/tmp/hc/c.sock"}`,
	} {
		if len(labRedactionProblems("x", []byte(leak), nil)) == 0 {
			t.Errorf("not caught: %s", leak)
		}
	}
	if p := labRedactionProblems("x", []byte(`{"cwd":"<repo>/lib","path":"<home>/.claude/projects/<sandbox-dashed>-repo/a.jsonl"}`), nil); len(p) != 0 {
		t.Errorf("placeholders flagged: %v", p)
	}
	if len(labRedactionProblems("x", []byte(`{"title":"alice's laptop"}`), []string{"alice"})) == 0 {
		t.Error("a user name is not caught")
	}
}

// The redactor turns every form of the sandbox's paths into placeholders,
// and a replay maps them back onto its own sandbox.
func TestLabRedactorRoundTrip(t *testing.T) {
	root := filepath.Join(privateTemp(t), "lab-claude-finish-20261120-125211")
	sb := &labSandbox{Root: root, Repo: filepath.Join(root, "repo"), Home: filepath.Join(root, "home"), RealHomes: []string{"/Users/alice"}}
	red := newLabRedactor(sb, []string{"/Users/alice/.local/state/herdr-core/default/default.sock"})
	raw := `{"cwd":"` + sb.Repo + `/lib","transcript_path":"/Users/alice/.claude/projects/` + labDashed(sb.Repo) + `/s.jsonl","sock":"/Users/alice/.local/state/herdr-core/default/default.sock"}`
	got := red.text(raw)
	want := `{"cwd":"<repo>/lib","transcript_path":"<home>/.claude/projects/<sandbox-dashed>-repo/s.jsonl","sock":"<hc-socket>"}`
	if got != want {
		t.Fatalf("redacted\n%s\nwant\n%s", got, want)
	}
	replay := &labSandbox{Root: "/r", Repo: "/r/repo", Home: "/r/home"}
	l := &labLab{sb: replay}
	if back := l.replayMap("/s/c.sock")(got); back != `{"cwd":"/r/repo/lib","transcript_path":"/r/home/.claude/projects/-r-repo/s.jsonl","sock":"/s/c.sock"}` {
		t.Fatalf("mapped back: %s", back)
	}
}
