//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Windows: the app folder is the one screenHostAppPath finds (hook-app\ next
// to the Hook, or %LOCALAPPDATA%\Programs\Shinphony Hook); a fresh install
// goes to the per-user folder.
func defaultAppSystem(dir string) appSystem {
	return appSystem{
		installed: func() (string, bool) {
			exe, ok := screenHostAppPath()
			if !ok {
				return "", false
			}
			return filepath.Dir(exe), true
		},
		version: func(string) string { return "" }, // recorded at install
		installPath: func() (string, error) {
			if over, set, err := appDirOverride(); set {
				if err != nil {
					return "", err
				}
				return filepath.Join(over, "Shinphony Hook"), nil
			}
			if exe, ok := screenHostAppPath(); ok {
				return filepath.Dir(exe), nil
			}
			local := os.Getenv("LOCALAPPDATA")
			if local == "" || !filepath.IsAbs(local) {
				return "", errors.New("no LOCALAPPDATA")
			}
			return filepath.Join(local, "Programs", "Shinphony Hook"), nil
		},
		stagedApp: appStagedFolder,
		verify: func(app string, t appTarget) error {
			info, err := os.Lstat(filepath.Join(app, screenHostAppExe))
			if err != nil || !info.Mode().IsRegular() || t.BundleID != hookAppBundleID {
				return errors.New("app_identity")
			}
			return nil
		},
		quit: func(string) error {
			s, known, running := defaultScreenEnv(resolveStateDir(dir)).readHost()
			if !known || !running {
				return nil
			}
			pid := strconv.Itoa(s.PID)
			// Without /F taskkill asks the window to close (WM_CLOSE).
			screenLaunchRun("taskkill.exe", "/PID", pid)
			for i := 0; i < 20; i++ {
				if _, _, running = defaultScreenEnv(resolveStateDir(dir)).readHost(); !running {
					return nil
				}
				time.Sleep(500 * time.Millisecond)
			}
			_, err := screenLaunchRun("taskkill.exe", "/F", "/PID", pid)
			return err
		},
		start:   launchScreenHost,
		health:  func(since time.Time) bool { return appHealthy(dir, since) },
		session: func() bool { return appSessionActive(dir) },
	}
}

// appStagedFolder: the zip holds the runner folder either at its root or in
// one top folder.
func appStagedFolder(unpacked string) string {
	if _, err := os.Lstat(filepath.Join(unpacked, screenHostAppExe)); err == nil {
		return unpacked
	}
	entries, err := os.ReadDir(unpacked)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(unpacked, entries[0].Name())
	}
	return unpacked
}
