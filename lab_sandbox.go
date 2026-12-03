//go:build !windows

package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

// labSandbox is one run's world (P3, part 1): a HOME-like root with the agent
// config dirs, the Hook's state and pairing dirs, and the scratch repo. The lab
// process itself runs with HOME, CLAUDE_CONFIG_DIR and CODEX_HOME pointing
// here, so the Hook's normal install code writes nowhere else.
type labSandbox struct {
	Root string
	// HookRoot holds the dirs the Hook checks for safe parents (State, Creds,
	// and Home, where the install writes the agent configs) when it refuses
	// them under Root (Root below a group-writable dir, e.g. /Volumes/Work): in
	// the user's private temp dir. "" when they are under Root.
	HookRoot string
	Home     string
	State    string
	Creds    string
	Repo     string
	// Profile, HostID and Pairing: the one pairing the phone has.
	Profile string
	HostID  string
	Pairing string
	Phone   *ecdh.PrivateKey
	// OldHostID: a second, plaintext pairing of the same phone that the app
	// forgot and the relay still accepts (scenario OldPairing,
	// iter-20261130-pairing-replace); "" when none. Its profile is labOldProfile.
	OldHostID string
	// Exe is the managed copy of this binary the hooks run.
	Exe string
	// RealHomes are the user's homes; RealRoots the dirs under them the lab
	// never writes; ClaudeReal the real Claude config dir (its login).
	RealHomes  []string
	RealRoots  []string
	ClaudeReal string
	// LabAuth is the lab-owned login dir of codex or agy ("" for claude).
	LabAuth string
}

// labRealHomes: $HOME as the lab found it, and the passwd home.
func labRealHomes() []string {
	var homes []string
	if h := os.Getenv("HOME"); h != "" {
		homes = append(homes, filepath.Clean(h))
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" && filepath.Clean(u.HomeDir) != filepath.Clean(os.Getenv("HOME")) {
		homes = append(homes, filepath.Clean(u.HomeDir))
	}
	return homes
}

// labClaudeReal is the user's real Claude config dir: CLAUDE_CONFIG_DIR as the
// lab found it, else ~/.claude.
func labClaudeReal(homes []string) string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" && filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	if len(homes) == 0 {
		return ""
	}
	return filepath.Join(homes[0], ".claude")
}

// labPaths is the run's guard input.
func (s *labSandbox) paths() labSandboxPaths {
	p := labSandboxPaths{Root: s.Root, Writes: map[string]string{
		"sandbox home":        s.Home,
		"claude config dir":   filepath.Join(s.Home, ".claude"),
		"codex home":          filepath.Join(s.Home, ".codex"),
		"agy config dir":      filepath.Join(s.Home, ".gemini"),
		"hook root":           s.HookRoot,
		"hook state dir":      s.State,
		"hook pairings dir":   s.Creds,
		"scratch repo":        s.Repo,
		"managed hook binary": s.Exe,
	}, LabAuth: map[string]string{}}
	for role, path := range p.Writes {
		if path == "" {
			delete(p.Writes, role)
		}
	}
	if s.LabAuth != "" {
		p.LabAuth["lab"] = s.LabAuth
	}
	return p
}

// newLabSandbox creates the run's dirs under work, after the guard accepts
// every one of them. hookWork, when not "", is where the Hook's state and
// pairings dirs go instead (labWorkDir).
func newLabSandbox(work, hookWork, name string, realHomes []string) (*labSandbox, error) {
	if !filepath.IsAbs(work) {
		return nil, errors.New("lab: --work must be an absolute path")
	}
	s := &labSandbox{RealHomes: realHomes, RealRoots: labRealRoots(realHomes...), ClaudeReal: labClaudeReal(realHomes),
		Profile: "lab", Pairing: "private"}
	if s.ClaudeReal != "" {
		// A CLAUDE_CONFIG_DIR elsewhere is real too.
		s.RealRoots = append(s.RealRoots, s.ClaudeReal)
	}
	stamp := name + "-" + time.Now().Format("20060102-150405")
	s.Root = filepath.Join(work, stamp)
	hook := s.Root
	if hookWork != "" {
		s.HookRoot = filepath.Join(hookWork, stamp)
		hook = s.HookRoot
	}
	s.Home = filepath.Join(hook, "home")
	s.State = filepath.Join(hook, "state")
	s.Creds = filepath.Join(hook, "pairings")
	s.Repo = filepath.Join(s.Root, "repo")
	if err := s.paths().check(s.RealRoots, s.ClaudeReal); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(s.Root, 0700); err != nil {
		return nil, err
	}
	if s.HookRoot != "" {
		if err := os.MkdirAll(hookWork, 0700); err != nil {
			return nil, err
		}
		if err := os.Mkdir(s.HookRoot, 0700); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{s.Home, filepath.Join(s.Home, ".claude"), filepath.Join(s.Home, ".codex"), s.Creds} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, err
		}
	}
	if err := prepareDir(s.State); err != nil {
		return nil, fmt.Errorf("lab: the Hook refuses %s as its state dir (%v)", s.State, err)
	}
	if err := prepareDir(s.Creds); err != nil {
		return nil, fmt.Errorf("lab: the Hook refuses %s as its pairings dir (%v)", s.Creds, err)
	}
	return s, nil
}

// labWorkDir says where the Hook's state and pairings dirs and the sandbox
// HOME go: under work ("") when the Hook accepts a private dir there, else
// under the user's private temp dir. The install code checks the agent
// config dirs under HOME the same way (checkConfigParents). The Hook refuses a private dir below a group- or
// world-writable ancestor (prepareDir: unsafe_parent), e.g. on /Volumes/Work
// (drwxrwxr-x, a shared volume whose permissions are not the lab's to change).
// Everything else of the run stays under work.
func labWorkDir(work string) (hookWork string, why error) {
	if err := os.MkdirAll(work, 0700); err != nil {
		return filepath.Join(labPrivateTemp(), "shinphony-lab"), err
	}
	probe, err := os.MkdirTemp(work, "probe-")
	if err != nil {
		return filepath.Join(labPrivateTemp(), "shinphony-lab"), err
	}
	defer os.RemoveAll(probe)
	os.Chmod(probe, 0700)
	if err = prepareDir(filepath.Join(probe, "state")); err == nil {
		return "", nil
	}
	return filepath.Join(labPrivateTemp(), "shinphony-lab"), err
}

// labPrivateTemp is the user's private temp dir (darwin: DARWIN_USER_TEMP_DIR).
func labPrivateTemp() string {
	if out, err := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output(); err == nil {
		if d := strings.TrimSpace(string(out)); filepath.IsAbs(d) {
			if r, err := filepath.EvalSymlinks(d); err == nil {
				return r
			}
		}
	}
	return os.TempDir()
}

// remove ends what still runs from the run's dirs (labStopProcs), then
// deletes them. It answers the processes it ended.
func (s *labSandbox) remove() []string {
	ended := labStopProcs([]string{s.HookRoot, s.Root})
	for _, d := range []string{s.HookRoot, s.Root} {
		if d != "" && labGuard(s.RealRoots, map[string]string{"removed": d}) == nil {
			os.RemoveAll(d)
		}
	}
	return ended
}

// enter points this process at the sandbox: every later os.UserHomeDir,
// CLAUDE_CONFIG_DIR and CODEX_HOME lookup (the install code, the daemon's
// joins) lands here. It returns the previous values for the agents that need
// the real ones (Claude's login).
func (s *labSandbox) enter() {
	os.Setenv("HOME", s.Home)
	os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(s.Home, ".claude"))
	os.Setenv("CODEX_HOME", filepath.Join(s.Home, ".codex"))
	// No net/http request leaves this process except to the local relay.
	http.DefaultTransport = &labTransport{}
	http.DefaultClient = &http.Client{Transport: http.DefaultTransport}
}

// install copies this binary into the state dir and installs the agent's hooks
// with the normal setup code, then checks that every config the install wrote
// is inside the sandbox.
func (s *labSandbox) install(agent string) error {
	exe, err := serviceExecutable(s.State)
	if err != nil {
		return fmt.Errorf("lab: managed binary: %v", err)
	}
	s.Exe = exe
	if err = os.WriteFile(filepath.Join(s.State, labCaptureMarker), nil, 0600); err != nil {
		return err
	}
	m := notifier.Manager{Directory: s.Creds}
	err = configureSetupAgents(m, agent, exe)
	var notice setupNotice
	if errors.As(err, &notice) && string(notice) == "codex_hooks_need_review" {
		// The lab is the user here: it reviews its own sandbox hooks, through
		// Codex's app-server, in the sandbox CODEX_HOME.
		_, untrusted, terr := codexHookTrust(true)
		if terr != nil || untrusted > 0 {
			return fmt.Errorf("lab: codex hook trust: %v (untrusted %d)", terr, untrusted)
		}
		err = nil
	}
	if err != nil {
		return fmt.Errorf("lab: install %s hooks: %v", agent, err)
	}
	written, err := m.AgentConfigPaths(agent)
	if err != nil {
		return err
	}
	all := map[string]string{}
	for n, p := range written {
		all[fmt.Sprintf("%s config %d", agent, n)] = p
		if !labUnder(p, s.Root) && (s.HookRoot == "" || !labUnder(p, s.HookRoot)) {
			return fmt.Errorf("lab refused: the %s install wrote %s, outside the sandbox", agent, p)
		}
	}
	return labGuard(s.RealRoots, all)
}

// pair writes the one pairing: the relay's host token and, unless plain, the
// phone's E2E key (the lab's own test key, made per run).
func (s *labSandbox) pair(token string) error {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	s.Phone = key
	c := map[string]any{"schema": 1, "lane": "sandbox", "hostId": s.HostID, "hostToken": token}
	if s.Pairing != "plain" {
		c["e2e"] = map[string]any{"v": 1, "pub": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())}
	}
	if s.Pairing == "private+lines" {
		c["liveActivityLines"] = true
	}
	raw, _ := json.Marshal(c)
	return os.WriteFile(filepath.Join(s.Creds, s.Profile+".json"), raw, 0600)
}

// labOldProfile is the old pairing's profile (scenario OldPairing).
const labOldProfile = "old"

// pairOld writes the old plaintext pairing of the same phone.
func (s *labSandbox) pairOld(token string) error {
	raw, _ := json.Marshal(map[string]any{"schema": 1, "lane": "sandbox", "hostId": s.OldHostID, "hostToken": token})
	return os.WriteFile(filepath.Join(s.Creds, labOldProfile+".json"), raw, 0600)
}

// labHostID names the sandbox host to the relay.
func labHostID(root string) string {
	sum := sha256.Sum256([]byte(root))
	return "lab-" + hex.EncodeToString(sum[:6])
}

// scratchRepo is the fixture project: a git repo with a subfolder.
func (s *labSandbox) scratchRepo() error {
	files := map[string]string{
		"README.md":     "# lab-fixture\n\nA tiny project the Shinphony lab runs agents in.\n",
		"main.go":       "package main\n\nfunc main() { println(add(1, 2)) }\n\nfunc add(a, b int) int { return a + b }\n",
		"lib/notes.md":  "# lib\n\nThe subfolder the subfolder-question scenario changes into.\n",
		"lib/helper.go": "package lib\n\n// Double returns twice n.\nfunc Double(n int) int { return 2 * n }\n",
		".gitignore":    "*.log\n",
	}
	for name, body := range files {
		p := filepath.Join(s.Repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.name=lab", "-c", "user.email=lab@example.invalid", "commit", "-q", "-m", "fixture"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = s.Repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("lab: git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	return nil
}
