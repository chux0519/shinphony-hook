package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestUpdateHelperLeavesTheService(t *testing.T) {
	cmd, err := updateHelperCommand(`C:\hook\shinphony-hook-x.exe`, `C:\state`, `C:\creds`, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`C:\hook\shinphony-hook-x.exe`, "--state-dir", `C:\state`, "--credentials-dir", `C:\creds`, "check-update"}
	for i, a := range want {
		if i >= len(cmd.Args) || cmd.Args[i] != a {
			t.Fatalf("args %q", cmd.Args)
		}
	}
	f := cmd.SysProcAttr.CreationFlags
	if f&windows.CREATE_BREAKAWAY_FROM_JOB == 0 || f&windows.CREATE_NO_WINDOW == 0 || f&windows.CREATE_NEW_PROCESS_GROUP == 0 || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("flags %#x", f)
	}
}

func TestSupervisorJobLetsTheUpdaterBreakAway(t *testing.T) {
	if supervisorJobLimits&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK == 0 || supervisorJobLimits&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE == 0 {
		t.Fatalf("limits %#x", supervisorJobLimits)
	}
}
