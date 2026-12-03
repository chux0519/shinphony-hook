package main

import (
	"context"
	"strconv"
	"sync"
)

// agentProcessStart reads a process's start time ("" when it cannot be read
// now). A variable so a test can make `ps` fail.
var agentProcessStart = processStart

// agentStartCache keeps the start times read for agent processes, by pid and
// thread, so a moment when `ps` cannot answer (CPU load, the capture budget)
// is unknown rather than "a different process" (rule 3). Bounded: the oldest
// entry goes first.
type agentStartCache struct {
	mu    sync.Mutex
	limit int
	order []string
	byKey map[string]string
}

func newAgentStartCache(limit int) *agentStartCache {
	return &agentStartCache{limit: limit, byKey: map[string]string{}}
}

func agentStartKey(pid int, thread string) string { return strconv.Itoa(pid) + "\x00" + thread }

func (c *agentStartCache) put(pid int, thread, start string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := agentStartKey(pid, thread)
	if _, ok := c.byKey[k]; !ok {
		c.order = append(c.order, k)
	}
	c.byKey[k] = start
	for len(c.order) > c.limit {
		delete(c.byKey, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *agentStartCache) get(pid int, thread string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.byKey[agentStartKey(pid, thread)]
	return s, ok
}

func (c *agentStartCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byKey)
}

var agentStarts = newAgentStartCache(512)

// agentStartTime is the agent process's start time and where it came from:
// "ps" (read now, and remembered), "cache" (read for an earlier event of the
// same pid and thread), or "" (unknown).
func agentStartTime(ctx context.Context, pid int, thread string) (string, string) {
	if s := agentProcessStart(ctx, pid); s != "" {
		agentStarts.put(pid, thread, s)
		return s, "ps"
	}
	if s, ok := agentStarts.get(pid, thread); ok {
		return s, "cache"
	}
	return "", ""
}

// agentStartMatches: the agent process still has the start time recorded
// with its route. A start `ps` cannot read now is checked against the one
// read before (unknown is not a mismatch); the caller still requires the
// process to be live under the pane, which a gone pid fails.
func agentStartMatches(ctx context.Context, pid int, thread, want string) bool {
	if s := agentProcessStart(ctx, pid); s != "" {
		return s == want
	}
	s, ok := agentStarts.get(pid, thread)
	return ok && s == want
}
