package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestScreenHostTaskXMLRunsTheAppInTheSignedInSession(t *testing.T) {
	xml := screenHostTaskXML(`C:\Users\someone\AppData\Local\Programs\Shinphony Hook\shinphony_hook_app.exe`, `EXAMPLE\someone`,
		`C:\Users\someone\.shinphony-agent`)
	for _, want := range []string{
		`<LogonType>InteractiveToken</LogonType>`,
		`<RunLevel>LeastPrivilege</RunLevel>`,
		`<UserId>EXAMPLE\someone</UserId>`,
		`<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
		`<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>`,
		`<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>`,
		`<Command>C:\Users\someone\AppData\Local\Programs\Shinphony Hook\shinphony_hook_app.exe</Command>`,
		`<WorkingDirectory>C:\Users\someone\AppData\Local\Programs\Shinphony Hook</WorkingDirectory>`,
		// In the background (no window for a phone's request), with the CLI's state folder.
		`<Arguments>--background --state-dir &#34;C:\Users\someone\.shinphony-agent&#34;</Arguments>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML lacks %s:\n%s", want, xml)
		}
	}
	// No trigger: start at sign-in is the app's own opt-in.
	if strings.Contains(xml, "<Triggers>") {
		t.Errorf("task XML has triggers:\n%s", xml)
	}
}

func TestScreenHostTaskXMLEscapes(t *testing.T) {
	xml := screenHostTaskXML(`C:\A&B <x>\app.exe`, `EXAMPLE\o'"`, `C:\s`)
	if strings.Contains(xml, `A&B <x>`) || !strings.Contains(xml, `A&amp;B &lt;x&gt;`) {
		t.Fatalf("path not escaped:\n%s", xml)
	}
	if !strings.Contains(xml, `<UserId>EXAMPLE\o&#39;&#34;</UserId>`) {
		t.Fatalf("user not escaped:\n%s", xml)
	}
}

func TestScreenHostTaskArguments(t *testing.T) {
	cases := map[string]string{
		`C:\Users\someone\.shinphony-agent`: `--background --state-dir "C:\Users\someone\.shinphony-agent"`,
		`C:\with space\state\`:              `--background --state-dir "C:\with space\state"`, // a trailing \ would escape the quote
		`C:\`:                               `--background --state-dir "C:\\"`,
		``:                                  `--background`,
		`relative\dir`:                      `--background`, // only absolute folders
		`C:\quote"in`:                       `--background`, // cannot be quoted safely
	}
	for in, want := range cases {
		if got := screenHostTaskArguments(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestScreenHostTaskXMLFileIsUTF16WithBOM(t *testing.T) {
	data := screenHostTaskFile("<Task/>")
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xFE {
		t.Fatalf("no UTF-16LE BOM: % x", data)
	}
	units := make([]uint16, (len(data)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(data[2+2*i:])
	}
	if got := string(utf16.Decode(units)); got != "<Task/>" {
		t.Fatalf("decoded %q", got)
	}
}

// wtsInfoEx builds a WTSINFOEXW buffer (level 1) as WTSQuerySessionInformation
// returns it: DWORD level, 4 bytes padding (the union holds LARGE_INTEGERs),
// then SessionId, SessionState, SessionFlags, WinStationName[33],
// UserName[21], DomainName[18], ...
func wtsInfoEx(id, state uint32, flags int32, station, user, domain string) []byte {
	buf := make([]byte, 8+wtsInfoExLevel1Size)
	binary.LittleEndian.PutUint32(buf[0:], 1)
	binary.LittleEndian.PutUint32(buf[8:], id)
	binary.LittleEndian.PutUint32(buf[12:], state)
	binary.LittleEndian.PutUint32(buf[16:], uint32(flags))
	put := func(off int, s string) {
		for i, u := range utf16.Encode([]rune(s)) {
			binary.LittleEndian.PutUint16(buf[off+2*i:], u)
		}
	}
	put(20, station)
	put(86, user)
	put(128, domain)
	return buf
}

func TestParseWTSInfoEx(t *testing.T) {
	s, err := parseWTSInfoEx(wtsInfoEx(1, wtsActive, wtsSessionStateUnlock, "Console", "someone", "EXAMPLE"))
	if err != nil {
		t.Fatal(err)
	}
	want := wtsSession{ID: 1, State: wtsActive, Flags: wtsSessionStateUnlock, Station: "Console", User: "someone", Domain: "EXAMPLE"}
	if s != want {
		t.Fatalf("got %+v, want %+v", s, want)
	}
	if _, err := parseWTSInfoEx(make([]byte, 40)); err == nil {
		t.Fatal("short buffer accepted")
	}
	bad := wtsInfoEx(1, wtsActive, 0, "", "", "")
	binary.LittleEndian.PutUint32(bad[0:], 2)
	if _, err := parseWTSInfoEx(bad); err == nil {
		t.Fatal("level 2 accepted")
	}
}

func TestScreenDesktopFromSession(t *testing.T) {
	me := wtsSession{ID: 1, State: wtsActive, Flags: wtsSessionStateUnlock, User: "someone", Domain: "EXAMPLE"}
	cases := []struct {
		name string
		s    wtsSession
		ok   bool
		want string
	}{
		{"active", me, true, "active"},
		{"locked", func() wtsSession { s := me; s.Flags = wtsSessionStateLock; return s }(), true, "locked"},
		{"unknown lock state", func() wtsSession { s := me; s.Flags = wtsSessionStateUnknown; return s }(), true, "active"},
		{"user name case", func() wtsSession { s := me; s.User = "SomeOne"; s.Domain = "example"; return s }(), true, "active"},
		{"another user", func() wtsSession { s := me; s.User = "other"; return s }(), true, "none"},
		{"another domain", func() wtsSession { s := me; s.Domain = "ELSEWHERE"; return s }(), true, "none"},
		{"nobody signed in", func() wtsSession { s := me; s.User = ""; s.State = wtsConnected; return s }(), true, "none"},
		{"disconnected", func() wtsSession { s := me; s.State = wtsDisconnected; return s }(), true, "none"},
		{"no console session", wtsSession{}, false, "none"},
	}
	for _, c := range cases {
		if got := screenDesktopFromSession(c.s, c.ok, "someone", "EXAMPLE"); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
