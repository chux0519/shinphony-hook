package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// The lab's record seam (P3, parts 4 and 9). A state dir the lab made holds the
// marker file; only there does the hook binary append each raw hook payload it
// got, with the terminal facts it read, so a run can be replayed without the
// agent. A user's state dir never has the marker: nothing is written there.
const (
	labCaptureMarker = "lab-capture"
	labCaptureFile   = "lab-raw.jsonl"
)

// labReplayHookEnv, when set, makes a test binary run main(): a lab replay in
// a Go test runs the test binary as the managed hook binary.
const labReplayHookEnv = "SHINPHONY_LAB_HOOK_MAIN"

// labRawPayload is one line of lab-raw.jsonl.
type labRawPayload struct {
	At   string            `json:"at"`
	Kind string            `json:"kind"`
	Args []string          `json:"args,omitempty"`
	Raw  string            `json:"raw"`
	Env  map[string]string `json:"env,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
	PPID int               `json:"ppid"`
}

// labCaptureEnv are the variables the hook reads for route facts.
var labCaptureEnv = []string{"HC_TERMINAL_ID", "HC_TERMINAL_SOCKET", "HC_SESSION", "TMUX", "TMUX_PANE", "CODEX_HOME"}

func labCapture(kind string, args []string, raw []byte) {
	if exe, err := os.Executable(); err == nil {
		labCaptureAt(exe, kind, args, raw)
	}
}

func labCaptureAt(exe, kind string, args []string, raw []byte) {
	if _, ok := managedBinaryDigest(exe); !ok {
		return
	}
	dir := filepath.Dir(exe)
	if st, err := os.Lstat(filepath.Join(dir, labCaptureMarker)); err != nil || !st.Mode().IsRegular() {
		return
	}
	p := labRawPayload{At: time.Now().UTC().Format(time.RFC3339Nano), Kind: kind, Args: args, Raw: string(raw), Env: map[string]string{}, PPID: os.Getppid()}
	for _, k := range labCaptureEnv {
		if v, ok := os.LookupEnv(k); ok {
			p.Env[k] = v
		}
	}
	p.Cwd, _ = os.Getwd()
	line, err := json.Marshal(p)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, labCaptureFile), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(line, '\n'))
}
