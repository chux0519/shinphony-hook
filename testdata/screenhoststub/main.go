//go:build windows

// screenhoststub stands in for the Hook App in the live launch test: it writes
// its session id next to itself and stays up a few seconds.
package main

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func main() {
	exe, _ := os.Executable()
	var session uint32
	windows.ProcessIdToSessionId(uint32(os.Getpid()), &session)
	os.WriteFile(exe+".ran", []byte(fmt.Sprint(session)), 0o600)
	time.Sleep(4 * time.Second)
}
