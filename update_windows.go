package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func detachUpdater(exe, dir, creds string) error {
	c := exec.Command(exe, "--state-dir", dir, "--credentials-dir", creds, "check-update")
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200, HideWindow: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func updateHelperCommand(exe, dir, creds string, _ func(string) (string, error)) (*exec.Cmd, error) {
	c := exec.Command(exe, "--state-dir", dir, "--credentials-dir", creds, "check-update")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_BREAKAWAY_FROM_JOB}
	return c, nil
}
