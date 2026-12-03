package main

import (
	"testing"

	"net.potafree/shinphony/hook/internal/notifier"
)

// Lab finding (round 03, real agy with the lab login): a normal end comes as
// Stop with fullyIdle true and terminationReason "NO_TOOL_CALL" (enum names
// in upper case). The Hook only knew "model_stop" and dropped it, so an agy
// task never reached the phone as done.
func TestAgyStopReasonsAsTheRealAgySendsThem(t *testing.T) {
	get := env(map[string]string{})
	for reason, want := range map[string]string{
		"NO_TOOL_CALL": "stop", "MODEL_STOP": "stop", "model_stop": "stop",
		"ERROR": "failure", "error": "failure", "MAX_STEPS_EXCEEDED": "failure", "max_steps_exceeded": "failure",
	} {
		h := notifier.AgyHook{Event: "Stop", Session: "c-1", HasFullyIdle: true, FullyIdle: true, Termination: reason}
		e, ok := agentEventFromAgy(h, get)
		if !ok || e.Kind != want {
			t.Errorf("%s: kind %q ok %v, want %q", reason, e.Kind, ok, want)
		}
	}
	// Still: an unknown reason is no evidence of success.
	if e, ok := agentEventFromAgy(notifier.AgyHook{Event: "Stop", Session: "c-1", HasFullyIdle: true, FullyIdle: true, Termination: "SOMETHING_NEW"}, get); ok && e.Kind == "stop" {
		t.Error("an unknown reason counts as done")
	}
}
