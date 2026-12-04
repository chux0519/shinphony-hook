//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
		version: appExeVersion,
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
			return terminateHostProcess(s.PID, s.StartedAt, 10*time.Second)
		},
		start:   launchScreenHost,
		health:  func(since time.Time) bool { return appHealthy(dir, since) },
		session: func() bool { return appSessionActive(dir) },
	}
}

// terminateHostProcess ends the Hook App by a handle and waits until it has
// exited. taskkill.exe cannot be used: from an SSH session (another session
// than the app's console session) it is refused with "Access denied", even
// with /F, while TerminateProcess on a handle of the same user's process is
// allowed. The handle's creation time must match the status file's start, so
// a reused PID is never ended.
func terminateHostProcess(pid int, startedAtMillis int64, wait time.Duration) error {
	if pid <= 0 {
		return errors.New("no process")
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return err
	}
	if d := time.Unix(0, created.Nanoseconds()).Sub(time.UnixMilli(startedAtMillis)); d > screenStartSlack || d < -screenStartSlack {
		return errors.New("another process has this pid")
	}
	if err = windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	ev, err := windows.WaitForSingleObject(h, uint32(wait.Milliseconds()))
	if err != nil {
		return err
	}
	if ev != windows.WAIT_OBJECT_0 {
		return errors.New("the app did not exit")
	}
	return nil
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

// appExeVersion: the ProductVersion of the app's exe ("0.1.0+3": the Flutter
// runner's VERSIONINFO carries the pubspec version), "" when it has none.
func appExeVersion(app string) string {
	return exeProductVersion(filepath.Join(app, screenHostAppExe))
}

// exeProductVersion reads the StringFileInfo ProductVersion of a PE file in
// its first listed language (GetFileVersionInfoW, VerQueryValueW).
func exeProductVersion(path string) string {
	var zero windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &zero)
	if err != nil || size == 0 || size > 1<<20 {
		return ""
	}
	buf := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])) != nil {
		return ""
	}
	var trans *[2]uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&trans), &n) != nil || n < 4 || trans == nil {
		return ""
	}
	var val *uint16
	sub := fmt.Sprintf(`\StringFileInfo\%04x%04x\ProductVersion`, trans[0], trans[1])
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), sub, unsafe.Pointer(&val), &n) != nil || n == 0 || val == nil {
		return ""
	}
	return strings.TrimSpace(windows.UTF16PtrToString(val))
}
