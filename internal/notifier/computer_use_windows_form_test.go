package notifier

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const windowsCUA = `C:\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`

func withProfile(t *testing.T, profile string) {
	t.Helper()
	previous := computerUseProfile
	computerUseProfile = func() string { return profile }
	t.Cleanup(func() { computerUseProfile = previous })
}

func TestWindowsComputerUseCommandIsNarrow(t *testing.T) {
	withProfile(t, `C:\Users\test user`)
	if !ComputerUseCommand([]string{windowsCUA, "turn-ended"}) {
		t.Fatal("the Windows Codex Computer Use callback is the known form")
	}
	if !ComputerUseCommand([]string{`c:\users\Test User\AppData\Local\OpenAI\Codex\runtimes\cua_node\fedcba9876543210\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"}) {
		t.Fatal("Windows paths compare without case")
	}
	for name, args := range map[string][]string{
		"other user":    {`C:\Users\other\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
		"short hex":     {`C:\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcde\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
		"not hex":       {`C:\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdeg\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
		"dot segment":   {`C:\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\..\..\..\..\evil\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
		"forward slash": {`C:/Users/test user/AppData/Local/OpenAI/Codex/runtimes/cua_node/0123456789abcdef/bin/node_modules/@oai/sky/bin/windows/codex-computer-use.exe`, "turn-ended"},
		"other exe":     {`C:\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\bin\node_modules\@oai\sky\bin\windows\other.exe`, "turn-ended"},
		"other arg":     {windowsCUA, "turn-started"},
		"extra arg":     {windowsCUA, "turn-ended", "x"},
		"no arg":        {windowsCUA},
		"relative":      {`AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
		"unc":           {`\\server\Users\test user\AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`, "turn-ended"},
	} {
		if ComputerUseCommand(args) {
			t.Errorf("%s: accepted %v", name, args)
		}
	}
	withProfile(t, "")
	if ComputerUseCommand([]string{windowsCUA, "turn-ended"}) {
		t.Fatal("no profile, no Windows form")
	}
}

func TestWindowsComputerUseIsChained(t *testing.T) {
	withProfile(t, `C:\Users\test user`)
	before := []byte("model = 'x'\nnotify = ['C:\\Users\\test user\\AppData\\Local\\OpenAI\\Codex\\runtimes\\cua_node\\0123456789abcdef\\bin\\node_modules\\@oai\\sky\\bin\\windows\\codex-computer-use.exe', 'turn-ended']\n")
	var doc struct{ Notify []any }
	if err := toml.Unmarshal(before, &doc); err != nil {
		t.Fatal(err)
	}
	after, err := chainComputerUse(before, `C:\Users\test user\.shinphony-agent\shinphony-hook-a.exe`, doc.Notify)
	if err != nil {
		t.Fatalf("the Windows Computer Use notify is chained, not refused: %v", err)
	}
	var out struct{ Notify []string }
	if err = toml.Unmarshal(after, &out); err != nil || len(out.Notify) != 3 || out.Notify[1] != "codex-notify-chain" {
		t.Fatalf("bad chain: %v %v", out.Notify, err)
	}
	got, err := DecodeComputerUseChain(out.Notify[2])
	if err != nil || !reflect.DeepEqual(got, []string{windowsCUA, "turn-ended"}) {
		t.Fatalf("round trip: %v %v", got, err)
	}
	raw, _ := json.Marshal([]string{`C:\Users\test user\AppData\Local\Other\tool.exe`, "turn-ended"})
	if _, err = DecodeComputerUseChain(base64.RawURLEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("any other callback is still refused")
	}
}
