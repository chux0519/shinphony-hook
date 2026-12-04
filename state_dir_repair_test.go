package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStateDirectoryErrorNamesTheReason(t *testing.T) {
	for in, want := range map[string]string{
		"unsafe_acl":                   "unsafe_state_directory_acl",
		"unsafe_owner":                 "unsafe_state_directory_owner",
		"unsafe_reparse_path":          "unsafe_state_directory_reparse",
		"unsafe_path":                  "unsafe_state_directory_path",
		"unsafe_links":                 "unsafe_state_directory_links",
		"unsafe_parent":                "unsafe_state_directory_parent",
		"unsafe_permissions":           "unsafe_state_directory_permissions",
		"local_absolute_path_required": "unsafe_state_directory",
		"open C:\\Users\\x: denied":    "unsafe_state_directory",
	} {
		got := stateDirectoryError(errors.New(in)).Error()
		if got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
		if !strings.HasPrefix(got, unsafeStateDirectory) {
			t.Errorf("%q does not start with %s: the service log check reads that prefix", got, unsafeStateDirectory)
		}
	}
}

func TestStateDirRepairOnlyUnderTheStateAndCredentialsDirs(t *testing.T) {
	root := t.TempDir()
	state, creds := filepath.Join(root, "state"), filepath.Join(root, "creds")
	defer setPrivateRepairRoots(state, creds)()
	for path, want := range map[string]bool{
		state:                                    true,
		filepath.Join(state, "state.db"):         true,
		filepath.Join(creds, "x", "y"):           true,
		filepath.Join(state, "..", "other"):      false,
		state + "2":                              false,
		filepath.Join(root, "other", "state.db"): false,
		root:                                     false,
		"state.db":                               false,
	} {
		if got := privateRepairAllowed(path); got != want {
			t.Errorf("privateRepairAllowed(%q) = %v, want %v", path, got, want)
		}
	}
	clear := setPrivateRepairRoots()
	allowed := privateRepairAllowed(state)
	clear()
	if allowed {
		t.Fatal("no roots: nothing may be repaired")
	}
}

func TestStateDirRepairIsTraced(t *testing.T) {
	defer func() { stateDirRepairs.pending, stateDirRepairs.sink = nil, nil }()
	at := time.Date(2026, 11, 27, 1, 2, 3, 0, time.UTC)
	stateDirRepairs.now = func() time.Time { return at }
	defer func() { stateDirRepairs.now = time.Now }()

	noteStateDirRepair([]string{"CodexSandboxUsers"}, 0)
	store := newMemoryTrace()
	store.now = func() time.Time { return at }
	stop := traceStateDirRepairs(store)
	noteStateDirRepair([]string{"Users", "CodexSandboxUsers"}, 3)
	stop()
	recs := store.records()
	if len(recs) != 2 {
		t.Fatalf("records = %+v, want the pending repair and the live one", recs)
	}
	for i, want := range []map[string]any{{"removed": []any{"CodexSandboxUsers"}, "files": 0.0}, {"removed": []any{"Users", "CodexSandboxUsers"}, "files": 3.0}} {
		r := recs[i]
		if r.Layer != "hook" || r.Step != "state_dir" || r.Outcome != "ok" || r.Reason != "state_dir.repaired" || r.Session != "" || !traceEventRE.MatchString(r.Event) || !strings.HasPrefix(r.Event, "in-") {
			t.Fatalf("record %d = %+v", i, r)
		}
		if !reflect.DeepEqual(r.Data, want) {
			t.Fatalf("record %d data = %#v, want only the removed names and the file count %v", i, r.Data, want)
		}
	}
	if !knownTraceReason("hook", "state_dir", "state_dir.repaired") {
		t.Fatal("state_dir.repaired is not in the closed list")
	}
	noteStateDirRepair([]string{"Users"}, 1)
	if len(stateDirRepairs.pending) != 1 {
		t.Fatal("after the service stopped a repair is kept for the next store")
	}
}

func TestStateDirRepairOfACommandIsWrittenToTheRing(t *testing.T) {
	defer func() { stateDirRepairs.pending, stateDirRepairs.sink = nil, nil }()
	dir := filepath.Join(t.TempDir(), "state")
	mkdir := func(dir string) error { return os.Mkdir(dir, 0700) }
	if runtime.GOOS == "windows" {
		mkdir = prepareDir
	}
	if err := mkdir(dir); err != nil {
		t.Fatal(err)
	}
	flushStateDirRepairs(dir)
	if _, err := os.Stat(filepath.Join(dir, traceFileName)); !os.IsNotExist(err) {
		t.Fatalf("no repair: no trace file, got %v", err)
	}
	noteStateDirRepair([]string{"Users"}, 1)
	flushStateDirRepairs(dir)
	recs := openTraceStore(dir)
	defer recs.close()
	got := recs.records()
	if len(got) != 1 || got[0].Reason != "state_dir.repaired" || len(stateDirRepairs.pending) != 0 {
		t.Fatalf("records = %+v, pending = %v", got, stateDirRepairs.pending)
	}
}

func TestSupervisorWritesItsRepairBeforeTheWorkerRuns(t *testing.T) {
	defer func() { stateDirRepairs.pending, stateDirRepairs.sink = nil, nil }()
	root := privateTemp(t)
	dir, creds := filepath.Join(root, "state"), filepath.Join(root, "creds")
	defer func(args []string, worker func(string, string) error) { os.Args, superviseWorker = args, worker }(os.Args, superviseWorker)
	seen := -1
	superviseWorker = func(d, _ string) error {
		recs, _ := readTraceRing(d)
		seen = 0
		for _, r := range recs {
			if r.Reason == "state_dir.repaired" {
				seen++
			}
		}
		return nil
	}
	noteStateDirRepair([]string{"Users"}, 0)
	os.Args = []string{commandName, "--state-dir", dir, "--credentials-dir", creds, "supervise"}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("the worker saw %d repair records, want the supervisor's one", seen)
	}
}
