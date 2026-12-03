//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestAgentGetenvReadsTheAgentProcessOnWindows(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentEnvWindowsHelperProcess$")
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "SHINPHONY_ENV_HELPER=1", "REX_BLOCK=" + testRexBlock, "TERM_PROGRAM=rex",
		"HC_TERMINAL_ID=t3", `HC_TERMINAL_SOCKET=\\.\pipe\hc-default`, "SECRET_TOKEN=nope"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(500 * time.Millisecond)
	ctx := context.Background()
	empty := func(string) string { return "" }
	get := agentGetenv(ctx, cmd.Process.Pid, empty)
	if get("REX_BLOCK") != testRexBlock || get("HC_TERMINAL_ID") != "t3" || get("HC_TERMINAL_SOCKET") != `\\.\pipe\hc-default` {
		t.Fatalf("agent env not read: %v", processEnv(ctx, cmd.Process.Pid))
	}
	if s := hookSourceFromEnv("codex", "a1431400-0000-4000-8000-000000000001", cmd.Process.Pid, get); s.RexBlock != testRexBlock {
		t.Fatalf("codex hook source without its block: %+v", s)
	}
	if get("SECRET_TOKEN") != "" || len(processEnv(ctx, cmd.Process.Pid)) != 3 {
		t.Fatalf("only terminal keys may be read: %v", processEnv(ctx, cmd.Process.Pid))
	}
	if len(processEnv(ctx, 1)) != 0 || len(processEnv(ctx, 4)) != 0 || len(processEnv(ctx, os.Getpid()+1_000_000)) != 0 {
		t.Fatal("system / missing process yields nothing")
	}
}

func TestAgentEnvWindowsHelperProcess(t *testing.T) {
	if os.Getenv("SHINPHONY_ENV_HELPER") != "1" {
		t.Skip("helper process only")
	}
	time.Sleep(5 * time.Second)
}
