package main

import "testing"

// `version` named every build "0.1.0-dev", releases included: a Hook on a
// computer could not be told apart from a local build. A release names its
// sequence, the tag it was built from; a local build stays marked dev.
func TestVersionNamesTheReleaseOrDev(t *testing.T) {
	for seq, want := range map[string]string{"2026120401": "hook-v2026120401", "0": "0.1.0-dev", "": "0.1.0-dev"} {
		withSequence(t, seq)
		if got := hookVersion(); got != want {
			t.Fatalf("sequence %q: version %q, want %q", seq, got, want)
		}
	}
}
