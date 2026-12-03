//go:build !windows

package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

func detachUpdater(exe, dir, creds string) error {
	c := exec.Command(exe, "--state-dir", dir, "--credentials-dir", creds, "check-update")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func updateHelperCommand(exe, dir, creds string, look func(string) (string, error)) (*exec.Cmd, error) {
	args := []string{exe, "--state-dir", dir, "--credentials-dir", creds, "check-update"}
	if runtime.GOOS == "linux" {
		run, err := look("systemd-run")
		if err != nil {
			return nil, errNoSystemdRun
		}
		args = append([]string{run, "--user", "--scope", "--quiet", "--collect", "--"}, args...)
	}
	c := exec.Command(args[0], args[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c, nil
}
