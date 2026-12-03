//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The real agents (P3, part 3), headless, each in an hc terminal the lab
// creates and removes. Every agent process runs under sandbox-exec: it cannot
// reach the user's real Hook daemon, nor write the user's Hook state, pairings
// or hook configs, whatever config it loads.

// labAgent knows how to run one agent CLI in the sandbox.
type labAgent struct {
	Name string
	// Model is the cheapest model the lab asks for.
	Model string
	// Exit is what ends its TUI.
	Exit string
	// Login is the command that creates the lab-owned login ("" for Claude,
	// which reads its real config dir for the login only).
	Login func() string
	// Command is the shell command for one headless prompt.
	Command func(l *labLab, prompt string, o labPromptOptions) string
	// Ready reports whether the agent can run on this machine (CLI on PATH,
	// login present), and if not the line to show.
	Ready func(l *labLab) (bool, string)
	// TurnKind is the Hook input kind that starts a turn ("" = "prompt";
	// agy: "invocation").
	TurnKind string
}

// turnKind is the input kind a turn of this agent starts with.
func (a labAgent) turnKind() string {
	if a.TurnKind != "" {
		return a.TurnKind
	}
	return "prompt"
}

type labPromptOptions struct {
	// Tools the agent may use without asking (Claude: --allowedTools).
	Allow []string
	// Ask: no tool is pre-approved, so a tool use asks (approval scenario).
	Ask bool
	// Interactive: the agent's TUI, not its headless mode (a question or an
	// approval only exists there for some agents); the lab drives the keys.
	Interactive bool
}

// labAllowPrefixes: the command prefixes of Claude-style allow entries
// ("Bash(perl:*)" -> ["perl"]), for the agents whose rules match a prefix.
// Entries without ":*" (an exact command) are left out: they would allow more
// as a prefix.
func labAllowPrefixes(allow []string) [][]string {
	var out [][]string
	for _, a := range allow {
		inner, ok := strings.CutPrefix(a, "Bash(")
		if !ok {
			continue
		}
		inner, ok = strings.CutSuffix(inner, ":*)")
		if !ok || strings.ContainsAny(inner, "&|;<>`$()") || strings.TrimSpace(inner) == "" {
			continue
		}
		out = append(out, strings.Fields(inner))
	}
	return out
}

// labCodexRules writes codex's exec-policy rules for the scenario's
// pre-approved commands into the sandbox CODEX_HOME (rules/default.rules), so
// that they run without an escalation prompt, as Claude's --allowedTools do.
// codex's own sandbox cannot start inside sandbox-exec, so without a rule
// every command asks to run outside it.
func (l *labLab) labCodexRules(allow []string) error {
	prefixes := labAllowPrefixes(allow)
	if len(prefixes) == 0 {
		return nil
	}
	var b strings.Builder
	for _, p := range prefixes {
		q := make([]string, len(p))
		for i, w := range p {
			q[i] = strconv.Quote(w)
		}
		fmt.Fprintf(&b, "prefix_rule(pattern=[%s], decision=\"allow\")\n", strings.Join(q, ", "))
	}
	dir := filepath.Join(l.sb.Home, ".codex", "rules")
	if err := labGuard(l.sb.RealRoots, map[string]string{"codex rules": dir}); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "default.rules"), []byte(b.String()), 0600)
}

// labAuthRoot holds the lab-owned logins (Astra, 2026-11-20): outside every
// real config dir, one per agent.
func labAuthRoot() string {
	if d := os.Getenv("SHINPHONY_LAB_AUTH"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "shinphony-lab", "auth")
	}
	return filepath.Join(home, ".shinphony-lab", "auth")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var labAgents = map[string]labAgent{
	"claude": {
		Name:  "claude",
		Model: "haiku",
		Exit:  "/exit",
		Command: func(l *labLab, prompt string, o labPromptOptions) string {
			// Our hooks come from the sandbox settings (written by the normal
			// install); --setting-sources project keeps the user's own settings
			// and hooks out. The real config dir is read for the login only.
			args := []string{"claude", "-p", shellQuote(prompt), "--model", l.agent.Model,
				"--settings", shellQuote(filepath.Join(l.sb.Home, ".claude", "settings.json")),
				"--setting-sources", "project", "--strict-mcp-config", "--no-session-persistence",
				// Not the user's default mode (auto would approve the approval
				// scenario's command without asking).
				"--permission-mode", "default"}
			if len(o.Allow) > 0 {
				args = append(args, "--allowedTools", shellQuote(strings.Join(o.Allow, ",")))
			}
			if o.Interactive {
				// The TUI with the prompt as its first message (claude [prompt]).
				var tui []string
				for _, a := range args[3:] {
					if a != "--no-session-persistence" {
						tui = append(tui, a)
					}
				}
				args = append(append([]string{"claude"}, tui...), "--", shellQuote(prompt))
			}
			return strings.Join(args, " ")
		},
		Ready: func(l *labLab) (bool, string) {
			if _, err := exec.LookPath("claude"); err != nil {
				return false, "claude is not on PATH"
			}
			return true, ""
		},
	},
	"codex": {
		Name:  "codex",
		Exit:  "/quit",
		Model: "gpt-6-luna",
		Login: func() string { return "CODEX_HOME=" + filepath.Join(labAuthRoot(), "codex") + " codex login" },
		Command: func(l *labLab, prompt string, o labPromptOptions) string {
			// codex exec: no approvals headless; the workspace sandbox lets the
			// scenario's shell commands run. --ephemeral: no session files.
			// workspace-write would also open $TMPDIR and /tmp, where the
			// lab's root lives: only the scratch repo is the workspace.
			ws := []string{"-s", "workspace-write", "-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true", "-c", "sandbox_workspace_write.exclude_slash_tmp=true"}
			args := append([]string{"codex", "exec", "--skip-git-repo-check", "--ephemeral", "-m", l.agent.Model}, ws...)
			if o.Interactive {
				// The TUI asks for approvals (approval scenario).
				// --no-daemon: without it the TUI starts a shared background
				// app-server (one per CODEX_HOME) that outlives the run and
				// execs the setuid /bin/ps. request_user_input exists outside
				// plan mode only behind default_mode_request_user_input (an
				// under-development flag in codex 0.169); without it codex
				// writes the question as text and no hook sees it.
				args = append([]string{"codex", "--no-daemon", "--enable", "default_mode_request_user_input",
					"-m", l.agent.Model, "-a", "on-request"}, ws...)
			}
			return strings.Join(append(args, shellQuote(prompt)), " ")
		},
		Ready: func(l *labLab) (bool, string) {
			if _, err := exec.LookPath("codex"); err != nil {
				return false, "codex is not on PATH"
			}
			if _, err := os.Stat(filepath.Join(labAuthRoot(), "codex", "auth.json")); err != nil {
				return false, "no lab-owned codex login; run: " + l.agent.Login()
			}
			return true, ""
		},
	},
	"agy": {
		Name:     "agy",
		TurnKind: "invocation",
		Exit:     "/exit",
		Model:    "gemini-3.8-flash-low",
		Login:    func() string { return "HOME=" + filepath.Join(labAuthRoot(), "agy") + " agy" },
		Command: func(l *labLab, prompt string, o labPromptOptions) string {
			// The shell keeps the real HOME (its init: proxy, nvm); only the agy
			// process gets the sandbox HOME, where its lab login is linked.
			args := []string{"/usr/bin/env", "HOME=" + shellQuote(l.sb.Home), "agy", "-p", shellQuote(prompt), "--model", l.agent.Model, "--print-timeout", "150s"}
			if o.Interactive {
				// The TUI with the prompt as its first turn: questions and
				// permission requests wait for the user (print mode answers
				// and approves them itself).
				args = []string{"/usr/bin/env", "HOME=" + shellQuote(l.sb.Home), "agy", "-i", shellQuote(prompt), "--model", l.agent.Model}
			} else if !o.Ask {
				args = append(args, "--dangerously-skip-permissions")
			}
			if o.Ask {
				// agy's default Agent Mode is Auto, which runs the command in
				// its terminal sandbox without asking. The Default mode
				// ("agentMode": "", for this session only) asks first.
				// The scenario's own pre-approved commands stay pre-approved
				// (Claude's --allowedTools): agy's command(...) allow rules,
				// which match a command prefix.
				settings := map[string]any{"agentMode": ""}
				if prefixes := labAllowPrefixes(o.Allow); len(prefixes) > 0 {
					var allow []string
					for _, p := range prefixes {
						allow = append(allow, "command("+strings.Join(p, " ")+")")
					}
					settings["permissions"] = map[string]any{"allow": allow}
				}
				raw, _ := json.Marshal(settings)
				args = append(args, "--settings", shellQuote(string(raw)))
			}
			return strings.Join(args, " ")
		},
		Ready: func(l *labLab) (bool, string) {
			if _, err := exec.LookPath("agy"); err != nil {
				return false, "agy is not on PATH"
			}
			if _, err := os.Stat(filepath.Join(labAuthRoot(), "agy", ".gemini", "antigravity-cli")); err != nil {
				return false, "no lab-owned agy login (sign in once, then /exit); run: " + l.agent.Login()
			}
			return true, ""
		},
	},
}

// labEnv is the environment of an agent's shell: the real HOME for Claude
// (its login), the sandbox for the others, never the lab process's overrides.
func (l *labLab) labEnv() []string {
	env := []string{"-u", "CLAUDE_CONFIG_DIR", "-u", "CODEX_HOME", "-u", "SHINPHONY_LAB_AUTH"}
	switch l.agent.Name {
	case "claude":
		env = append(env, "HOME="+l.sb.RealHomes[0])
	case "codex":
		env = append(env, "HOME="+l.sb.RealHomes[0], "CODEX_HOME="+filepath.Join(l.sb.Home, ".codex"))
	case "agy":
		// The real HOME for the shell's init; the agy command sets the
		// sandbox HOME for itself (its Command).
		env = append(env, "HOME="+l.sb.RealHomes[0])
	}
	return env
}

// labProfile is the sandbox-exec profile every agent runs under.
//
// For agy (whose process gets the sandbox HOME) it also denies exec of
// /usr/bin/security: agy keeps its sign-in in the macOS keychain through that
// tool (go-keyring), and with a HOME that has no keychain a write there makes
// macOS show a "Keychain Not Found" dialog on the user's screen. Denied, agy
// falls back to its file token (antigravity-oauth-token in the lab login).
// No lab run may show a system dialog.
const labKeychainTool = "/usr/bin/security"

func labProfile(realHomes []string, agent string) (string, error) {
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		return "", err
	}
	q := func(p string) string { return strconv.Quote(p) }
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	for _, home := range realHomes {
		state := filepath.Join(home, stateDirectoryName)
		// The user's Hook daemon: no hook in a lab run can reach it.
		b.WriteString(fmt.Sprintf("(deny network-outbound (remote unix-socket (path-literal %s)))\n", q(filepath.Join(tmp, socketName(state), "agent.sock"))))
		for _, d := range []string{state, filepath.Join(home, credentialsDirectoryName), filepath.Join(home, ".claude", "hooks"), filepath.Join(home, ".gemini", "config")} {
			b.WriteString(fmt.Sprintf("(deny file-write* (subpath %s))\n", q(d)))
		}
		for _, f := range []string{filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, ".codex", "hooks.json")} {
			b.WriteString(fmt.Sprintf("(deny file-write* (literal %s))\n", q(f)))
		}
		b.WriteString(fmt.Sprintf("(deny file-write* (regex %s))\n", q("^"+regexpQuote(filepath.Join(home, ".claude"))+"/settings[^/]*\\.json$")))
	}
	if agent == "agy" {
		b.WriteString(fmt.Sprintf("(deny process-exec (literal %s))\n", q(labKeychainTool)))
	}
	return b.String(), nil
}

func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// labMux runs commands in terminals the lab creates and removes.
type labMux struct {
	hc string
	// env is the user's environment: hc finds its server under the real HOME.
	env     []string
	parent  string
	created []string
	// manifest lists every terminal created, for `lab --cleanup` after a
	// run that could not clean up (lab_cleanup.go).
	manifest *labManifest
}

func labLookHc() (string, error) {
	hc, err := exec.LookPath("hc")
	if err != nil {
		return "", errors.New("hc is not on PATH: the lab runs agents in hc terminals")
	}
	return hc, nil
}

func newLabMux(home string) (*labMux, error) {
	hc, err := labLookHc()
	if err != nil {
		return nil, err
	}
	parent := os.Getenv("HC_TERMINAL_ID")
	if parent == "" {
		return nil, errors.New("HC_TERMINAL_ID is not set: run the lab from an hc terminal (its agents' terminals are children of it)")
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "HOME" && k != "CLAUDE_CONFIG_DIR" && k != "CODEX_HOME" {
			env = append(env, kv)
		}
	}
	return &labMux{hc: hc, parent: parent, env: append(env, "HOME="+home)}, nil
}

func (m *labMux) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.hc, args...)
	cmd.Env = m.env
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out, fmt.Errorf("hc %s: %v: %s", args[0], err, strings.TrimSpace(string(ee.Stderr)))
		}
		return out, fmt.Errorf("hc %s: %v", args[0], err)
	}
	return out, nil
}

// start opens a terminal running argv in cwd, a child of parent (the lab's
// own terminal when empty).
func (m *labMux) start(ctx context.Context, name, parent, cwd string, argv []string) (labTerminal, error) {
	if parent == "" {
		parent = m.parent
	}
	args := append([]string{"run", "--bg", "--json", "--no-notify", "--parent", parent, "--name", name, "--cwd", cwd, "--"}, argv...)
	out, err := m.run(ctx, args...)
	if err != nil {
		return labTerminal{}, err
	}
	var t struct {
		Address   string `json:"address"`
		Name      string `json:"name"`
		CreatedMS int64  `json:"created_ms"`
	}
	if err = json.Unmarshal(out, &t); err != nil || t.Address == "" {
		return labTerminal{}, fmt.Errorf("hc run: unreadable answer %q", out)
	}
	m.created = append(m.created, t.Address)
	if t.CreatedMS == 0 {
		if r, gerr := m.get(context.Background(), t.Address); gerr == nil {
			t.CreatedMS = r.CreatedMS
		}
	}
	if err = m.manifest.addTerminal(labCreated{Address: t.Address, Name: t.Name, Parent: parent, CreatedMS: t.CreatedMS}); err != nil {
		return labTerminal{Mux: "hc", Address: t.Address, Name: t.Name, Parent: parent}, fmt.Errorf("lab: cleanup manifest: %v", err)
	}
	return labTerminal{Mux: "hc", Address: t.Address, Name: t.Name, Parent: parent}, nil
}

// state is the terminal's state ("live", "finished") and exit code.
func (m *labMux) state(ctx context.Context, address string) (string, *int, error) {
	out, err := m.run(ctx, "get", address, "--json")
	if err != nil {
		return "", nil, err
	}
	var t struct {
		State string `json:"state"`
		Exit  *int   `json:"exit_code"`
	}
	if err = json.Unmarshal(out, &t); err != nil {
		return "", nil, err
	}
	return t.State, t.Exit, nil
}

// wait waits for the terminal's program to end, up to the deadline; on the
// deadline it ends the program and says so.
func (m *labMux) wait(ctx context.Context, t *labTerminal, deadline time.Time) {
	for {
		state, exit, err := m.state(ctx, t.Address)
		if err == nil && state != "live" {
			t.Exit = exit
			return
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.TimedOut = true
			m.run(context.Background(), "kill", t.Address)
			return
		}
		time.Sleep(time.Second)
	}
}

func (m *labMux) keys(ctx context.Context, address string, keys ...string) error {
	_, err := m.run(ctx, append([]string{"keys", address}, keys...)...)
	return err
}

// send pastes text into the terminal and presses enter.
func (m *labMux) send(ctx context.Context, address, text string) error {
	// Without the sender's HC_TERMINAL_ID: hc send from a terminal wraps the
	// text as a message (<hc from="t7">…</hc>), and "/exit" must reach the
	// agent as typed.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.hc, "send", address, text)
	for _, kv := range m.env {
		if !strings.HasPrefix(kv, "HC_TERMINAL_ID=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("hc send: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *labMux) screen(ctx context.Context, address string) string {
	out, _ := m.run(ctx, "read", address)
	return string(out)
}

// kill ends a terminal and says whether it is no longer live.
func (m *labMux) kill(a string) bool {
	m.run(context.Background(), "kill", a)
	for n := 0; n < 10; n++ {
		if s, _, e := m.state(context.Background(), a); e != nil || s != "live" {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// cleanup ends and removes only the terminals this lab created. It answers
// whether every one is gone (the manifest may then go).
func (m *labMux) cleanup() bool {
	ok := true
	for i := len(m.created) - 1; i >= 0; i-- {
		a := m.created[i]
		if state, _, err := m.state(context.Background(), a); err == nil && state == "live" {
			if !m.kill(a) {
				ok = false
				continue
			}
		}
		m.run(context.Background(), "rm", a)
	}
	m.created = nil
	return ok
}
