package main

// iter-20261130-pairing-replace in the F5 model: two pairings of one phone
// (an old plaintext one the phone forgot, the relay still accepts, and the
// current one); the user retires the old one after an input. From the next
// input on the phone gets one notification per event, and nothing goes to the
// retired pairing.
import (
	"fmt"
	"strings"
	"testing"
)

func genUserRetireScenario(seed int64) genScenario {
	s := genScenarioFor(seed)
	now := worldPairing{Profile: "ssh-pair-now", HostID: fmt.Sprintf("mac-%d-now", seed), Pairing: "private", Fate: "current"}
	old := worldPairing{Profile: "default", HostID: fmt.Sprintf("mac-%d-old", seed), Pairing: "plain", Stale: true, Fate: "forgotten"}
	s.Pairings = []worldPairing{now, old}
	for i := range s.Pairings {
		s.Pairings[i].Host = traceHost(s.Pairings[i].HostID)
	}
	s.Follow, s.Taps, s.Faults, s.Resolved, s.RouteLost = s.Pairings[0].Host, nil, nil, nil, nil
	s.UserRetired = []genUserRetire{{Host: s.Pairings[1].Host, After: 1}}
	return s
}

func TestGeneratedUserRetire(t *testing.T) {
	relay := startReplayRelay(t)
	if relay == nil {
		t.Skip("node is not installed: the relay half cannot run")
	}
	ran := 0
	for seed := int64(1); seed <= 6; seed++ {
		s := genUserRetireScenario(seed)
		if len(s.Inputs) < 3 {
			continue
		}
		ran++
		m := genModel(s)
		if got := m.retiredAt[s.Pairings[1].Host]; got != 1 {
			t.Fatalf("seed %d: model retires at %d", seed, got)
		}
		run := genRun(t, relay, s)
		if fails := genCheck(s, m, run); len(fails) > 0 {
			t.Fatalf("seed %d:\n%s", seed, strings.Join(fails, "\n"))
		}
		per, perOld := map[int]int{}, map[int]int{}
		for _, d := range run.deliveries {
			if d.code == "accepted" {
				per[d.input]++
				if d.host == s.Pairings[1].Host {
					perOld[d.input]++
				}
			}
		}
		for k := range s.Inputs {
			if k > 1 && (per[k] > 1 || perOld[k] > 0) {
				t.Errorf("seed %d input %d: %d notifications (%d to the retired pairing), want at most 1", seed, k, per[k], perOld[k])
			}
			if k <= 1 && per[k] > 0 && perOld[k] != 1 {
				t.Errorf("seed %d input %d: the old pairing got %d before the retire", seed, k, perOld[k])
			}
		}
		var by []any
		for _, r := range run.trace {
			if r.Reason == "deliver.pairing_retired" {
				by = append(by, r.Data["by"])
			}
		}
		if len(by) != 1 || by[0] != "user" {
			t.Errorf("seed %d: retire records %v", seed, by)
		}
		// The checker has teeth: a model without the retire fails the run.
		s.UserRetired = nil
		if fails := genCheck(s, genModel(s), run); len(fails) == 0 {
			t.Errorf("seed %d: the checker accepted a retire the model did not make", seed)
		}
	}
	if ran == 0 {
		t.Fatal("no scenario had three inputs")
	}
}
