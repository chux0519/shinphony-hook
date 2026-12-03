//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lab never reaches the network: only the production relay's host is
// answered, and by the local relay.
func TestLabTransportOnlyReachesTheLocalRelay(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	client := &http.Client{Transport: newLabTransport(n)}
	for _, u := range []string{"https://notify.potafree.net/v1/events", "https://notify.potafree.net/production/v1/events"} {
		resp, err := client.Get(u)
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		resp.Body.Close()
	}
	if strings.Join(paths, " ") != "/v1/events /v1/events" {
		t.Fatalf("local relay got %v", paths)
	}
	for _, u := range []string{"https://downloads.potafree.net/agent", "https://example.com/", "http://127.0.0.1:" + port + "/v1/events", "https://notify.potafree.net.evil.example/v1/events"} {
		if resp, err := client.Get(u); err == nil {
			resp.Body.Close()
			t.Errorf("%s reached", u)
		}
	}
	if (&labTransport{}).port != 0 {
		t.Fatal("zero transport has a port")
	}
	if _, err := (&http.Client{Transport: &labTransport{}}).Get("https://notify.potafree.net/v1/events"); err == nil {
		t.Error("a transport without a relay sent the request")
	}
}

// Every agent process runs under this profile: it cannot write the user's
// Hook state, pairings or hook configs, nor connect to the user's daemon.
func TestLabProfileDeniesTheRealDirs(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec is macOS only")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("no sandbox-exec")
	}
	home := fakeHome(t)
	os.MkdirAll(filepath.Join(home, ".claude", "hooks"), 0700)
	profile, err := labProfile([]string{home}, "claude")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "lab.sb")
	os.WriteFile(p, []byte(profile), 0600)
	touch := func(target string) error {
		return exec.Command("/usr/bin/sandbox-exec", "-f", p, "/usr/bin/touch", target).Run()
	}
	for _, denied := range []string{
		filepath.Join(home, ".shinphony-agent", "state.db"),
		filepath.Join(home, ".shinphony-notify", "default.json"),
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "settings.local.json"),
		filepath.Join(home, ".claude", "hooks", "x.sh"),
		filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".codex", "hooks.json"),
		filepath.Join(home, ".gemini", "config", "hooks.json"),
	} {
		if touch(denied) == nil {
			t.Errorf("wrote %s under the profile", denied)
		}
	}
	for _, allowed := range []string{filepath.Join(home, ".claude", "projects-x"), filepath.Join(t.TempDir(), "ok")} {
		if err := touch(allowed); err != nil {
			t.Errorf("could not write %s: %v", allowed, err)
		}
	}
	// The user's daemon socket: a listener there is unreachable.
	sock := filepath.Join(mustEval(t, "/tmp"), socketName(filepath.Join(home, stateDirectoryName)))
	if err := os.MkdirAll(sock, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sock)
	ln, err := net.Listen("unix", filepath.Join(sock, "agent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	// curl exits 7 when it cannot connect, 52 when the listener hangs up.
	connect := func(sandboxed bool) int {
		args := []string{"-s", "--max-time", "3", "--unix-socket", filepath.Join(sock, "agent.sock"), "http://lab/"}
		cmd := exec.Command("/usr/bin/curl", args...)
		if sandboxed {
			cmd = exec.Command("/usr/bin/sandbox-exec", append([]string{"-f", p, "/usr/bin/curl"}, args...)...)
		}
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return 0
	}
	if code := connect(false); code == 7 {
		t.Fatalf("curl cannot reach the socket even outside the profile")
	}
	if code := connect(true); code != 7 {
		t.Errorf("connected to the user's daemon socket under the profile (curl exit %d)", code)
	}
}

func mustEval(t *testing.T, p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Claude reads only the sandbox settings: the user's settings source is off,
// MCP from the user's config too, and nothing is persisted as a session.
func TestLabClaudeCommandLoadsOnlyTheSandboxSettings(t *testing.T) {
	l := &labLab{agent: labAgents["claude"], sb: &labSandbox{Home: "/sandbox/home", RealHomes: []string{"/Users/u"}}}
	cmd := l.agent.Command(l, "it's a prompt", labPromptOptions{Allow: []string{"Bash(pwd)"}})
	for _, want := range []string{"--settings '/sandbox/home/.claude/settings.json'", "--setting-sources project", "--strict-mcp-config",
		"--model haiku", `'it'\''s a prompt'`, "--allowedTools 'Bash(pwd)'"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("claude command %q lacks %q", cmd, want)
		}
	}
	env := strings.Join(l.labEnv(), " ")
	if !strings.Contains(env, "-u CLAUDE_CONFIG_DIR") || !strings.Contains(env, "HOME=/Users/u") {
		t.Errorf("claude env %q", env)
	}
}

// A missing lab-owned login is a skip that says how to make it, never a
// failure, and never a fallback to the user's own login.
func TestLabMissingLoginSkipsWithTheCommand(t *testing.T) {
	t.Setenv("SHINPHONY_LAB_AUTH", t.TempDir())
	for name, want := range map[string]string{"codex": "codex login", "agy": " agy"} {
		a := labAgents[name]
		l := &labLab{agent: a}
		if _, err := exec.LookPath(name); err != nil {
			continue
		}
		ready, why := a.Ready(l)
		if ready || !strings.Contains(why, "run: ") || !strings.Contains(why, os.Getenv("SHINPHONY_LAB_AUTH")) || !strings.Contains(why, want) {
			t.Errorf("%s: ready %v, %q", name, ready, why)
		}
	}
	ok, skip, err := labRunOne(context.Background(), labAgents["codex"], labScenarios[0], labOptions{work: t.TempDir()}, []string{t.TempDir()}, io.Discard, io.Discard)
	if _, lerr := exec.LookPath("codex"); lerr == nil && (err != nil || !ok || !strings.Contains(skip, "run: ")) {
		t.Fatalf("labRunOne: ok %v skip %q err %v", ok, skip, err)
	}
}

// agy (round 03): the agent's shell keeps the real HOME, so its init (proxy,
// nvm) runs; only the agy process gets the sandbox HOME, where the lab login
// is linked. With the sandbox HOME for the whole shell, the init was missing
// and agy exited 71 with no hook payload.
func TestLabAgyHomeOnlyForTheAgyProcess(t *testing.T) {
	l := &labLab{agent: labAgents["agy"], sb: &labSandbox{Home: "/lab/run/home", RealHomes: []string{"/Users/someone"}}}
	env := strings.Join(l.labEnv(), " ")
	if !strings.Contains(env, "HOME=/Users/someone") || strings.Contains(env, "HOME=/lab/run/home") {
		t.Fatalf("shell env %q", env)
	}
	cmd := l.agent.Command(l, "Reply done", labPromptOptions{})
	if !strings.HasPrefix(cmd, "/usr/bin/env HOME='/lab/run/home' agy -p ") {
		t.Fatalf("agy command %q", cmd)
	}
}

// The trust prompt: which option the cursor is on (agy defaults to Yes,
// Claude to "No, exit").
func TestLabHighlighted(t *testing.T) {
	agy := "Do you trust the contents of this project?\n\n> Yes, I trust this folder\n  No, exit\n"
	claude := "Do you trust the files in this folder?\n ❯ 1. No, exit\n   2. Yes, I trust this folder\n"
	if !labHighlighted(agy, "Yes, I trust") || labHighlighted(claude, "Yes, I trust") || !labHighlighted(claude, "No, exit") {
		t.Fatal("cursor detection")
	}
	// codex 0.169: its second choice leaves for the Agent Command Center.
	codex := "Trust this folder? Codex can read, edit, and run files here\n› 1. Trust and continue\n  2. Back to Agent Command Center\n"
	if !labHighlighted(codex, "Trust") || labHighlighted(codex, "Back") {
		t.Fatal("codex cursor detection")
	}
}

// Round 03 (the integrity check): a change to a real
// config, a new file in the Hook's dirs, or a record of the run in the real
// Hook's trace fails the run.
func TestLabUntouchedCatchesChanges(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{".codex/config.toml", ".claude/settings.json", credentialsDirectoryName + "/p.json", stateDirectoryName + "/lifecycle/x"} {
		os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0700)
		os.WriteFile(filepath.Join(home, p), []byte("a"), 0600)
	}
	homes := []string{home}
	since := time.Now().Add(-time.Second)
	before := labSnapshot(homes)
	if p := labUntouched(before, labSnapshot(homes), homes, nil, since); len(p) != 0 {
		t.Fatalf("unchanged world: %v", p)
	}
	os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte("b"), 0600)
	os.WriteFile(filepath.Join(home, stateDirectoryName, "new-binary"), nil, 0600)
	p := labUntouched(before, labSnapshot(homes), homes, nil, since)
	if len(p) != 2 || !strings.Contains(strings.Join(p, " "), "config.toml changed") {
		t.Fatalf("changes: %v", p)
	}
	// A record of the run's event in the real trace.
	rec := traceRecord{V: 1, At: traceAt(time.Now()), Layer: "hook", Step: "input", Event: "ev-lab-1"}
	line, _ := json.Marshal(rec)
	os.WriteFile(filepath.Join(home, stateDirectoryName, traceFileName), append(line, '\n'), 0600)
	after := labSnapshot(homes)
	p = labUntouched(after, after, homes, []traceRecord{{Event: "ev-lab-1"}}, since)
	if len(p) != 1 || !strings.Contains(p[0], "real Hook traced") {
		t.Fatalf("trace: %v", p)
	}
}

// agy's process has the sandbox HOME: it may never reach the keychain tool
// (a keychain write there shows a system dialog); the other agents keep it
// (Claude's login lives in the real keychain).
func TestLabProfileKeepsAgyFromTheKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec is macOS only")
	}
	home := fakeHome(t)
	for _, agent := range []string{"claude", "codex", "agy"} {
		profile, err := labProfile([]string{home}, agent)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(profile, `(deny process-exec (literal "/usr/bin/security"))`); got != (agent == "agy") {
			t.Errorf("%s: keychain tool denied = %v", agent, got)
		}
		if agent != "agy" {
			continue
		}
		p := filepath.Join(t.TempDir(), "lab.sb")
		os.WriteFile(p, []byte(profile), 0600)
		// The exec itself is refused: the tool never runs, so it cannot
		// touch any keychain (here: just its usage text).
		out, err := exec.Command("/usr/bin/sandbox-exec", "-f", p, labKeychainTool, "help").CombinedOutput()
		if err == nil {
			t.Fatalf("agy profile ran %s: %s", labKeychainTool, out)
		}
		if out, err := exec.Command("/usr/bin/sandbox-exec", "-f", p, "/usr/bin/true").CombinedOutput(); err != nil {
			t.Fatalf("agy profile refuses other tools: %v %s", err, out)
		}
	}
}

// A scenario's pre-approved commands (Claude's --allowedTools) stay
// pre-approved for codex (an exec-policy prefix rule in the sandbox
// CODEX_HOME) and agy (a command(...) allow rule for the session only), and
// nothing else is: exact entries and compound commands are left out.
func TestLabAllowRulesForCodexAndAgy(t *testing.T) {
	allow := []string{"Bash(perl:*)", "Bash(pwd)", "Bash(cd lib && pwd)", "Bash(rm -rf:*)", "Bash(a;b:*)"}
	got := fmt.Sprint(labAllowPrefixes(allow))
	if got != "[[perl] [rm -rf]]" {
		t.Fatalf("prefixes = %s", got)
	}
	home := t.TempDir()
	l := &labLab{agent: labAgents["codex"], sb: &labSandbox{Home: home}}
	if err := l.labCodexRules([]string{"Bash(perl:*)"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".codex", "rules", "default.rules"))
	if string(raw) != "prefix_rule(pattern=[\"perl\"], decision=\"allow\")\n" {
		t.Fatalf("codex rules = %q", raw)
	}
	a := &labLab{agent: labAgents["agy"], sb: &labSandbox{Home: "/lab/home"}}
	cmd := a.agent.Command(a, "x", labPromptOptions{Interactive: true, Ask: true, Allow: []string{"Bash(perl:*)"}})
	if !strings.Contains(cmd, `--settings '{"agentMode":"","permissions":{"allow":["command(perl)"]}}'`) {
		t.Fatalf("agy command %q", cmd)
	}
}
