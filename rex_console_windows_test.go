//go:build windows

package main

import (
	"context"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRexCommandsOpenNoConsoleWindow(t *testing.T) {
	cmd := rexCommand(context.Background(), "--autostart=false", "events", "--all", "--json")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("rex.exe from the windowless worker would open a console window: %+v", cmd.SysProcAttr)
	}
}
