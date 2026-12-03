package main

// Platform-independent pieces of the Windows screen host launcher
// (screen_launch_windows.go), kept here so they are tested on every OS.

import (
	"encoding/binary"
	"errors"
	"html"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// screenHostTaskName is the scheduled task that starts the Hook App in the
// signed-in user's desktop session (a process started from an SSH session
// has no desktop to capture).
const screenHostTaskName = `Shinphony Hook App`

// screenHostTaskXML is the task definition: run exe as userID with the
// interactive token of the signed-in session, limited rights, no trigger (start
// at sign-in is the app's own opt-in), no time limit, one instance.
func screenHostTaskXML(exe, userID, stateDir string) string {
	esc := html.EscapeString
	dir := exe
	if i := strings.LastIndexAny(exe, `\/`); i > 0 {
		dir = exe[:i]
	} else {
		dir = filepath.Dir(exe)
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Starts the Shinphony Hook App in the signed-in session for remote screen requests.</Description>
  </RegistrationInfo>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(userID) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc(exe) + `</Command>
      <Arguments>` + esc(screenHostTaskArguments(stateDir)) + `</Arguments>
      <WorkingDirectory>` + esc(dir) + `</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`
}

// screenHostTaskArguments: the app starts in the background (a phone's
// request opens no window) with the CLI's state folder, when that is an
// absolute Windows path that quotes safely on a command line.
func screenHostTaskArguments(stateDir string) string {
	const base = "--background"
	abs := len(stateDir) >= 3 && stateDir[1] == ':' && stateDir[2] == '\\' &&
		((stateDir[0] >= 'A' && stateDir[0] <= 'Z') || (stateDir[0] >= 'a' && stateDir[0] <= 'z'))
	if !abs || strings.ContainsAny(stateDir, "\"\r\n") {
		return base
	}
	dir := strings.TrimRight(stateDir, `\`)
	if len(dir) == 2 { // a drive root: "C:\\" ends as C:\ after command-line parsing
		dir += `\\`
	}
	return base + ` --state-dir "` + dir + `"`
}

// screenHostTaskFile encodes the XML as schtasks /xml reads it: UTF-16LE
// with a byte order mark.
func screenHostTaskFile(xml string) []byte {
	units := utf16.Encode([]rune(xml))
	out := make([]byte, 2+2*len(units))
	out[0], out[1] = 0xFF, 0xFE
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[2+2*i:], u)
	}
	return out
}

// WTSINFOEX_LEVEL1_W up to and including DomainName: SessionId, SessionState,
// SessionFlags (4 bytes each), WinStationName[33], UserName[21],
// DomainName[18] (UTF-16). The union starts at offset 8 in WTSINFOEXW.
const wtsInfoExLevel1Size = 12 + 2*(33+21+18)

// WTS_CONNECTSTATE_CLASS values and WTSINFOEX_LEVEL1 SessionFlags.
const (
	wtsActive       = 0
	wtsConnected    = 1
	wtsDisconnected = 4

	wtsSessionStateUnknown = -1
	wtsSessionStateLock    = 0
	wtsSessionStateUnlock  = 1
)

type wtsSession struct {
	ID      uint32
	State   uint32
	Flags   int32
	Station string
	User    string
	Domain  string
}

// parseWTSInfoEx reads a WTSINFOEXW (level 1) as WTSQuerySessionInformation
// returns it for WTSSessionInfoEx.
func parseWTSInfoEx(buf []byte) (wtsSession, error) {
	if len(buf) < 8+wtsInfoExLevel1Size {
		return wtsSession{}, errors.New("WTSINFOEX: short buffer")
	}
	if level := binary.LittleEndian.Uint32(buf); level != 1 {
		return wtsSession{}, errors.New("WTSINFOEX: not level 1")
	}
	d := buf[8:]
	str := func(off, chars int) string {
		units := make([]uint16, 0, chars)
		for i := 0; i < chars; i++ {
			u := binary.LittleEndian.Uint16(d[off+2*i:])
			if u == 0 {
				break
			}
			units = append(units, u)
		}
		return string(utf16.Decode(units))
	}
	return wtsSession{
		ID:      binary.LittleEndian.Uint32(d[0:]),
		State:   binary.LittleEndian.Uint32(d[4:]),
		Flags:   int32(binary.LittleEndian.Uint32(d[8:])),
		Station: str(12, 33),
		User:    str(12+66, 21),
		Domain:  str(12+66+42, 18),
	}, nil
}

// screenDesktopFromSession: active when the console session is this user's
// and connected, locked when its lock state says so (an unknown state counts
// as active; a running host reports locked itself), none otherwise.
func screenDesktopFromSession(s wtsSession, ok bool, user, domain string) string {
	if !ok || s.State != wtsActive || s.User == "" {
		return "none"
	}
	if !strings.EqualFold(s.User, user) || !strings.EqualFold(s.Domain, domain) {
		return "none"
	}
	if s.Flags == wtsSessionStateLock {
		return "locked"
	}
	return "active"
}
