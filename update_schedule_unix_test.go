//go:build linux || darwin

package main

import (
	"runtime"
	"testing"
)

func TestUpdateHelperLeavesTheService(t *testing.T) {
	cmd, err := updateHelperCommand("/opt/hook/shinphony-hook-x", "/state", "/creds", func(name string) (string, error) { return "/usr/bin/" + name, nil })
	if err != nil {
		t.Fatal(err)
	}
	tail := []string{"/opt/hook/shinphony-hook-x", "--state-dir", "/state", "--credentials-dir", "/creds", "check-update"}
	args := cmd.Args
	if runtime.GOOS == "linux" {
		head := []string{"/usr/bin/systemd-run", "--user", "--scope", "--quiet", "--collect", "--"}
		if len(args) != len(head)+len(tail) || cmd.Path != "/usr/bin/systemd-run" {
			t.Fatalf("args %q", args)
		}
		for i, a := range head {
			if args[i] != a {
				t.Fatalf("args %q", args)
			}
		}
		args = args[len(head):]
	}
	for i, a := range tail {
		if i >= len(args) || args[i] != a {
			t.Fatalf("args %q", cmd.Args)
		}
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatal("helper stays in the service's session")
	}
}

func TestUpdateHelperWithoutSystemdRunIsRefusedOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	_, err := updateHelperCommand("/x", "/s", "/c", func(string) (string, error) { return "", errNoSystemdRun })
	if err == nil {
		t.Fatal("a helper inside the service cgroup would be stopped with the service it replaces")
	}
}
