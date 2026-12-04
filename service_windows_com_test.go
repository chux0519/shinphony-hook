//go:build windows

package main

// Over SSH a standard user cannot reach CIM ("Cannot connect to CIM server.
// Access denied"), and the ScheduledTasks cmdlets and Get-CimInstance go
// through it: install-service failed with service_task_register_failed on a
// standard account paired from the phone. The task scheduler's COM API
// (Schedule.Service) works there, so the scripts use it and nothing from CIM.

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func serviceScriptsForTest(t *testing.T, name string, action windowsTaskAction) map[string]string {
	t.Helper()
	return map[string]string{
		"install":   windowsServiceTaskScript(name, action),
		"current":   windowsServiceTaskCurrentScript(name, action),
		"uninstall": windowsServiceUninstallScript(name),
	}
}

func TestWindowsServiceScriptsNeedNoCIM(t *testing.T) {
	action := windowsTaskActionFor(`C:\Users\you\.shinphony-agent\shinphony-hook-abc.exe`,
		`"C:\Users\you\.shinphony-agent\shinphony-hook-abc.exe"`, `--state-dir C:\Users\you\.shinphony-agent supervise`, fixtureHeadlessConhost, true)
	for kind, script := range serviceScriptsForTest(t, "net.potafree.shinphony.agent.0123456789ab", action) {
		for _, never := range []string{"ScheduledTask", "CimInstance", "WmiObject", "Win32_Process"} {
			if strings.Contains(script, never) {
				t.Fatalf("%s script uses %q (CIM, refused over SSH):\n%s", kind, never, script)
			}
		}
		if !strings.Contains(script, "Schedule.Service") {
			t.Fatalf("%s script does not use the task scheduler's COM API:\n%s", kind, script)
		}
	}
}

// The scripts against the real task scheduler, with a throwaway task that
// runs cmd.exe /c exit 0. Opt in: SHINPHONY_LIVE_TASKS=1.
func TestWindowsServiceTaskScriptsLiveLifecycle(t *testing.T) {
	if os.Getenv("SHINPHONY_LIVE_TASKS") != "1" {
		t.Skip("set SHINPHONY_LIVE_TASKS=1 to register a throwaway scheduled task")
	}
	var b [6]byte
	rand.Read(b[:])
	name := "net.potafree.shinphony.test." + hex.EncodeToString(b[:])
	schtasks := filepath.Join(windowsSystemDir(), "schtasks.exe")
	t.Cleanup(func() { exec.Command(schtasks, "/delete", "/tn", name, "/f").Run() })
	cmdExe := filepath.Join(windowsSystemDir(), "cmd.exe")
	action := windowsTaskAction{Program: cmdExe, Execute: cmdExe, Arguments: "/c exit 0"}
	run := func(script string) string {
		t.Helper()
		out, err := powershellReported(script)
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return out
	}
	// No task yet: the check and the removal succeed and find nothing (a
	// failed check would leave a stale task alone).
	if out := run(windowsServiceTaskCurrentScript(name, action)); strings.Contains(out, "shinphony_service_current") {
		t.Fatalf("no task is not current: %s", out)
	}
	run(windowsServiceUninstallScript(name))
	if out := run(windowsServiceTaskScript(name, action)); !strings.Contains(out, "shinphony_service_registered") {
		t.Fatalf("first install: %s", out)
	}
	if out := run(windowsServiceTaskCurrentScript(name, action)); !strings.Contains(out, "shinphony_service_current") {
		t.Fatalf("current: %s", out)
	}
	stale := action
	stale.Arguments = "/c exit 1"
	if out := run(windowsServiceTaskCurrentScript(name, stale)); strings.Contains(out, "shinphony_service_current") {
		t.Fatalf("another action is not current: %s", out)
	}
	if out := run(windowsServiceTaskScript(name, action)); !strings.Contains(out, "shinphony_service_started_existing") {
		t.Fatalf("second install starts the existing task: %s", out)
	}
	other := windowsTaskAction{Program: `C:\Elsewhere\shinphony-hook-` + strings.Repeat("ab", 32) + `.exe`, Execute: `C:\Elsewhere\x.exe`, Arguments: "supervise"}
	if out, err := powershellReported(windowsServiceTaskScript(name, other)); err == nil || !strings.Contains(out, "shinphony_service_other_binary") {
		t.Fatalf("a task of another binary is refused: %v %s", err, out)
	}
	run(windowsServiceUninstallScript(name))
	if exec.Command(schtasks, "/query", "/tn", name).Run() == nil {
		t.Fatal("uninstall left the task")
	}
}
