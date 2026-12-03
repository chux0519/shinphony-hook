//go:build windows

package notifier

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWindowsComputerUseFollowsACodexUpdate(t *testing.T) {
	profile := t.TempDir()
	withProfile(t, profile)
	exe := func(hex string) string {
		return profile + windowsComputerUseRoot + hex + windowsComputerUseExe
	}
	place := func(hex string, at time.Time) {
		if err := os.MkdirAll(filepath.Dir(exe(hex)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe(hex), []byte("x"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(exe(hex), at, at); err != nil {
			t.Fatal(err)
		}
	}
	recorded := []string{exe("0123456789abcdef"), "turn-ended"}
	if ResolveComputerUse(recorded) != nil {
		t.Fatal("no Computer Use on disk: only our hook runs")
	}
	place("0123456789abcdef", time.Now().Add(-time.Hour))
	if got := ResolveComputerUse(recorded); !reflect.DeepEqual(got, recorded) {
		t.Fatalf("the recorded callback runs as it is: %v", got)
	}
	if err := os.RemoveAll(filepath.Join(profile, `AppData\Local\OpenAI\Codex\runtimes\cua_node\0123456789abcdef`)); err != nil {
		t.Fatal(err)
	}
	place("1111111111111111", time.Now().Add(-time.Minute))
	place("2222222222222222", time.Now())
	if err := os.MkdirAll(filepath.Join(profile, `AppData\Local\OpenAI\Codex\runtimes\cua_node\not-a-runtime\bin`), 0700); err != nil {
		t.Fatal(err)
	}
	if got := ResolveComputerUse(recorded); !reflect.DeepEqual(got, []string{exe("2222222222222222"), "turn-ended"}) {
		t.Fatalf("after a Codex update the newest runtime's callback runs: %v", got)
	}
}
