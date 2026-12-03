package main

// <state>/cli.json names the current Hook binary for the Hook App, which
// otherwise would have to guess among the managed shinphony-hook-<sha256>
// copies. Rewritten atomically by install, apply-update and service start.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

const cliPathName = "cli.json"

var managedBinaryName = regexp.MustCompile(`^` + regexp.QuoteMeta(managedPrefix) + `[0-9a-f]{64}(\.exe)?$`)

func writeCLIPath(dir, exe string) error {
	if !filepath.IsAbs(exe) {
		return errors.New("absolute_cli_path_required")
	}
	b, _ := json.Marshal(struct {
		V    int    `json:"v"`
		Path string `json:"path"`
	}{1, exe})
	tmp := filepath.Join(dir, "."+cliPathName+".tmp")
	os.Remove(tmp) // left by a crash; the directory is private
	f, err := createPrivateFile(tmp)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, cliPathName))
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// recordServingCLI records the binary a starting service runs, when that is
// the managed copy in its own state directory (not a development build).
func recordServingCLI(dir, exe string) {
	if !managedBinaryName.MatchString(filepath.Base(exe)) {
		return
	}
	want, e1 := filepath.EvalSymlinks(dir)
	got, e2 := filepath.EvalSymlinks(filepath.Dir(exe))
	if e1 != nil || e2 != nil || want != got {
		return
	}
	_ = writeCLIPath(dir, exe)
}
