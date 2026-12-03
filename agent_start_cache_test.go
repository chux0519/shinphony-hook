//go:build !windows

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Rule 3 (iter-20261120-p3-lab, lab finding B): a start time `ps` cannot read
// right now is unknown, not a different process. An event of the same agent
// process whose start time was read before keeps its route (from the bounded
// cache), and the trace says which source was used. The lab saw a Stop lose
// its route under CPU load (route.agent_start_unknown) between two events
// of the same live Claude process that had routes.
func TestRouteKeepsTheAgentStartWhenPsFailsAfterAnEarlierEvent(t *testing.T) {
	socket, f := fakeHcCore(t)
	f.mu.Lock()
	f.terminal = hcTerminal{Address: "t7", Name: "claude-x", State: "live", CreatedMS: 1763540000000, PID: os.Getpid()}
	f.mu.Unlock()
	src := &hookSource{Agent: "claude", Thread: "thread-start-cache", ParentPID: os.Getpid(), HcAddress: "t7", HcSocket: socket, HcSession: "default"}
	binary := strings.Repeat("d", 64)
	capture := func() (*localSnapshot, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return captureHcSnapshotWhy(ctx, src, "event-a", binary, true)
	}
	first, why := capture()
	if first == nil || first.AgentStart == "" {
		t.Fatalf("first capture: %v %q", first, why)
	}
	old := agentProcessStart
	defer func() { agentProcessStart = old }()
	agentProcessStart = func(context.Context, int) string { return "" } // ps fails
	second, why := capture()
	if second == nil {
		t.Fatalf("the second event of the same live process lost its route: %q", why)
	}
	if second.AgentStart != first.AgentStart || second.AgentStartSource != "cache" {
		t.Fatalf("start %q from %q, want %q from the cache", second.AgentStart, second.AgentStartSource, first.AgentStart)
	}
	if data := routeTraceData(second); data["agentStart"] != "cache" {
		t.Fatalf("route trace data %v does not name the source", data)
	}
	// Delivery-time validation: an unreadable start is not a mismatch.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := validateHcContext(ctx, first); err != nil {
		t.Fatalf("validation with ps failing: %v", err)
	}
	// Never read: still unknown, no route.
	other := *src
	other.Thread = "thread-never-read"
	src = &other
	if c, why := capture(); c != nil || why != "route.agent_start_unknown" {
		t.Fatalf("an agent never read got %v %q", c, why)
	}
}

// The cache is bounded.
func TestAgentStartCacheIsBounded(t *testing.T) {
	c := newAgentStartCache(4)
	for i := 0; i < 10; i++ {
		c.put(1000+i, "t", "start")
	}
	if n := c.len(); n != 4 {
		t.Fatalf("%d entries, want 4", n)
	}
	if _, ok := c.get(1009, "t"); !ok {
		t.Fatal("the newest entry is gone")
	}
	if _, ok := c.get(1000, "t"); ok {
		t.Fatal("the oldest entry is kept")
	}
}
