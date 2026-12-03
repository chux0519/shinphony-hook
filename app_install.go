package main

// `shinphony-hook app status|install|update --json`: the Hook App as a target
// of Hook's own signed (TUF) release (`app/darwin-universal`,
// `app/windows-<arch>`).
//
// install/update: the target is downloaded and hash-checked by TUF, unpacked
// beside the installed app, verified per OS (macOS: bundle id, Developer ID
// team and notarization), the running app is asked to quit, the folders are
// swapped (the previous app is kept as .<name>.old), the new app is started
// with this CLI's state dir and must report through status.json within 30 s;
// otherwise the previous app is put back and started. Never during a remote
// screen session. Every answer is one JSON object; failures are {"error": code}.

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const hookAppBundleID = "net.potafree.shinphony.hook"

var appTeamPattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// appTarget is the app target's custom metadata in the signed release.
type appTarget struct {
	Sequence   int64  `json:"sequence"`
	APIVersion int    `json:"apiVersion"`
	Platform   string `json:"platform"`
	BundleID   string `json:"bundleId"`
	TeamID     string `json:"teamId,omitempty"`
	MinHook    int64  `json:"minHook,omitempty"`
}

// appSystem is everything per OS (and what tests replace).
type appSystem struct {
	installed   func() (path string, sequence int64, ok bool)
	installPath func() (string, error)
	unpack      func(zip, dst string) error // nil: unzipApp
	stagedApp   func(unpacked string) string
	verify      func(app string, t appTarget) error
	quit        func(path string) error
	start       func(stateDir string) error
	health      func(since time.Time) bool
	mark        func(path string, sequence int64) error
	session     func() bool
}

func appPlatform() string {
	if runtime.GOOS == "darwin" {
		return "darwin-universal"
	}
	return runtime.GOOS + "-" + runtime.GOARCH
}

func appCLI(dir string, args []string, out io.Writer) error {
	return appCLIWith(dir, defaultAppSystem(dir), args, out)
}

const appUsage = "usage: app status|check|install|update --json"

func appCLIWith(dir string, sys appSystem, args []string, out io.Writer) error {
	if len(args) != 2 || args[1] != "--json" {
		return errors.New(appUsage)
	}
	enc := json.NewEncoder(out)
	fail := func(code string) error {
		enc.Encode(map[string]string{"error": code})
		return errors.New(code)
	}
	ud := filepath.Join(dir, "updates")
	path, seq, installed := sys.installed()
	mode := args[0]
	switch mode {
	case "status":
		res := map[string]any{"installed": installed, "platform": appPlatform()}
		if installed {
			res["path"], res["sequence"] = path, seq
		}
		var last map[string]any
		if readPrivateJSON(filepath.Join(ud, appLastName), &last) == nil {
			res["last"] = last
		}
		return enc.Encode(res)
	case "check", "install", "update":
	default:
		return errors.New(appUsage)
	}
	if mode == "install" && installed {
		return fail("app_installed")
	}
	if mode == "update" && !installed {
		return fail("app_not_installed")
	}
	if mode != "check" && sys.session() {
		return fail("screen_session_active")
	}
	if prepareDir(dir) != nil || prepareDir(ud) != nil {
		return fail("state-dir")
	}
	if _, err := os.Lstat(filepath.Join(dir, "updates-disabled")); err == nil || !os.IsNotExist(err) {
		return fail("service_uninstalled")
	}
	_ = ensureUpdatesConfigured(dir)
	var policy updatePolicy
	if readPrivateJSON(filepath.Join(ud, "policy.json"), &policy) != nil {
		return fail("update_not_configured")
	}
	unlock, err := lockDir(ud)
	if err != nil {
		return fail("update_busy")
	}
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	u, err := tufUpdater(ctx, ud, policy, updateHTTPClient)
	if err != nil {
		return fail("update_check_failed")
	}
	target, err := u.GetTargetInfo("app/" + appPlatform())
	if err != nil {
		return fail("app_release_missing")
	}
	var tg appTarget
	if target.Custom == nil || json.Unmarshal(*target.Custom, &tg) != nil || tg.Sequence <= 0 || tg.APIVersion != 1 ||
		tg.Platform != appPlatform() || tg.BundleID != hookAppBundleID ||
		(runtime.GOOS == "darwin" && !appTeamPattern.MatchString(tg.TeamID)) || (tg.TeamID != "" && !appTeamPattern.MatchString(tg.TeamID)) ||
		target.Length <= 0 || target.Length > 512*1024*1024 {
		return fail("incompatible_release")
	}
	if mode == "check" {
		res := map[string]any{"installed": installed, "available": tg.Sequence, "updateAvailable": !installed || tg.Sequence > seq}
		if installed {
			res["sequence"] = seq
		}
		return enc.Encode(res)
	}
	if tg.MinHook > sequence() {
		return fail("hook_too_old")
	}
	if installed && tg.Sequence <= seq {
		return enc.Encode(map[string]any{"updated": false, "sequence": seq})
	}
	// From here on the outcome is recorded: the app that asked may be gone.
	failed := fail
	fail = func(code string) error {
		result := "failed"
		if code == "app_unhealthy_rolled_back" {
			result = "rolled_back"
		}
		writeAppLast(ud, result, code, tg.Sequence)
		return failed(code)
	}
	zipPath, _, err := u.FindCachedTarget(target, "")
	if err == nil && zipPath == "" {
		zipPath, _, err = u.DownloadTarget(target, "", "")
	}
	if err != nil {
		return fail("app_download_failed")
	}

	dest, err := sys.installPath()
	if err != nil {
		return fail("app_location")
	}
	parent, name := filepath.Dir(dest), filepath.Base(dest)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return fail("app_location")
	}
	staging := filepath.Join(parent, "."+name+".new")
	old := filepath.Join(parent, "."+name+".old")
	os.RemoveAll(staging)
	defer os.RemoveAll(staging)
	unpack := sys.unpack
	if unpack == nil {
		unpack = unzipApp
	}
	if err = unpack(zipPath, staging); err != nil {
		return fail("app_unpack_failed")
	}
	app := sys.stagedApp(staging)
	if err = sys.verify(app, tg); err != nil {
		return fail("app_signature_refused")
	}

	if installed {
		_ = sys.quit(dest)
		os.RemoveAll(old)
		if err = os.Rename(dest, old); err != nil {
			sys.start(dir)
			return fail("app_swap_failed")
		}
	}
	if err = os.Rename(app, dest); err != nil {
		if installed {
			os.Rename(old, dest)
			sys.start(dir)
		}
		return fail("app_swap_failed")
	}
	_ = sys.mark(dest, tg.Sequence)
	since := time.Now()
	startErr := sys.start(dir)
	if startErr == nil && sys.health(since) {
		key := "installed"
		if installed {
			key = "updated"
		}
		writeAppLast(ud, key, "", tg.Sequence)
		return enc.Encode(map[string]any{key: true, "sequence": tg.Sequence, "path": dest})
	}
	// Not healthy: put the previous app back.
	_ = sys.quit(dest)
	os.RemoveAll(dest)
	if !installed {
		return fail("app_unhealthy")
	}
	if os.Rename(old, dest) == nil {
		_ = sys.mark(dest, seq)
		_ = sys.start(dir)
	}
	return fail("app_unhealthy_rolled_back")
}

const appLastName = "app-last.json"

// writeAppLast records the outcome of the last app install/update for the
// restarted app (`app status` → last).
func writeAppLast(ud, result, code string, seq int64) {
	b, _ := json.Marshal(map[string]any{"result": result, "code": code, "sequence": seq, "at": time.Now().Unix()})
	tmp := filepath.Join(ud, "."+appLastName+".tmp")
	os.Remove(tmp)
	f, err := createPrivateFile(tmp)
	if err != nil {
		return
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(ud, appLastName))
	}
	if err != nil {
		os.Remove(tmp)
	}
}

// unzipApp unpacks a release zip into dst, refusing anything that would land
// outside it. Symlinks inside the tree (macOS frameworks) are kept as links
// when they stay inside.
func unzipApp(src, dst string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	if err = os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	root, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	inside := func(p string) bool {
		return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
	}
	for _, f := range r.File {
		target := filepath.Join(root, filepath.FromSlash(f.Name))
		if !inside(target) {
			return errors.New("zip entry outside the app")
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err = os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		case mode&os.ModeSymlink != 0:
			rc, e := f.Open()
			if e != nil {
				return e
			}
			link, e := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if e != nil {
				return e
			}
			resolved := filepath.Join(filepath.Dir(target), string(link))
			if filepath.IsAbs(string(link)) || !inside(resolved) {
				return errors.New("zip link outside the app")
			}
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err = os.Symlink(string(link), target); err != nil {
				return err
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		perm := os.FileMode(0600)
		if mode&0111 != 0 {
			perm = 0700
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(w, io.LimitReader(rc, 512*1024*1024))
		rc.Close()
		if e := w.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// appHealthy: the app's host rewrote status.json from a process that started
// after `since` and is alive, within 30 s.
func appHealthy(dir string, since time.Time) bool {
	env := defaultScreenEnv(resolveStateDir(dir))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if s, known, running := env.readHost(); known && running && time.UnixMilli(s.StartedAt).After(since.Add(-2*time.Second)) {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// appSessionActive: a running host says a remote screen session is open.
func appSessionActive(dir string) bool {
	s, known, running := defaultScreenEnv(resolveStateDir(dir)).readHost()
	return known && running && s.Session
}
