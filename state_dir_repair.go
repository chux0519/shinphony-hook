package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var privateRepairRoots struct {
	sync.Mutex
	dirs []string
}

func setPrivateRepairRoots(dirs ...string) func() {
	privateRepairRoots.Lock()
	defer privateRepairRoots.Unlock()
	previous := privateRepairRoots.dirs
	privateRepairRoots.dirs = nil
	for _, d := range dirs {
		if filepath.IsAbs(d) {
			privateRepairRoots.dirs = append(privateRepairRoots.dirs, filepath.Clean(d))
		}
	}
	return func() {
		privateRepairRoots.Lock()
		defer privateRepairRoots.Unlock()
		privateRepairRoots.dirs = previous
	}
}

func privateRepairRoot(path string) bool {
	privateRepairRoots.Lock()
	defer privateRepairRoots.Unlock()
	for _, root := range privateRepairRoots.dirs {
		if filepath.IsAbs(path) && (filepath.Clean(path) == root || runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(path), root)) {
			return true
		}
	}
	return false
}

func privateRepairAllowed(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	path = filepath.Clean(path)
	same := func(a, b string) bool { return a == b }
	if runtime.GOOS == "windows" {
		same = strings.EqualFold
	}
	privateRepairRoots.Lock()
	defer privateRepairRoots.Unlock()
	for _, root := range privateRepairRoots.dirs {
		if same(path, root) || len(path) > len(root)+1 && same(path[:len(root)+1], root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

type stateDirRepair struct {
	removed []string
	files   int
}

var stateDirRepairs = struct {
	sync.Mutex
	pending []stateDirRepair
	sink    func(traceRecord)
	now     func() time.Time
}{now: time.Now}

func stateDirRepairRecord(removed []string, files int, at time.Time) traceRecord {
	sum := sha256.Sum256([]byte(traceAt(at) + "\x00state_dir\x00" + strings.Join(removed, "\x00")))
	names := make([]any, len(removed))
	for i, n := range removed {
		names[i] = n
	}
	return traceRecord{V: 1, At: traceAt(at), Layer: "hook", Event: "in-" + hex.EncodeToString(sum[:8]), Step: "state_dir", Outcome: "ok", Reason: "state_dir.repaired", Data: map[string]any{"removed": names, "files": files}}
}

func noteStateDirRepair(removed []string, files int) {
	stateDirRepairs.Lock()
	defer stateDirRepairs.Unlock()
	if stateDirRepairs.sink != nil {
		stateDirRepairs.sink(stateDirRepairRecord(removed, files, stateDirRepairs.now()))
		return
	}
	stateDirRepairs.pending = append(stateDirRepairs.pending, stateDirRepair{removed: removed, files: files})
}

func traceStateDirRepairs(store *traceStore) func() {
	stateDirRepairs.Lock()
	defer stateDirRepairs.Unlock()
	for _, r := range stateDirRepairs.pending {
		store.add(stateDirRepairRecord(r.removed, r.files, stateDirRepairs.now()))
	}
	stateDirRepairs.pending = nil
	stateDirRepairs.sink = func(r traceRecord) { store.add(r) }
	return func() {
		stateDirRepairs.Lock()
		defer stateDirRepairs.Unlock()
		stateDirRepairs.sink = nil
	}
}

func flushStateDirRepairs(dir string) {
	stateDirRepairs.Lock()
	empty := len(stateDirRepairs.pending) == 0
	stateDirRepairs.Unlock()
	if empty || privatePath(dir, true) != nil {
		return
	}
	store := openTraceStore(dir)
	traceStateDirRepairs(store)()
	store.close()
}

var stateDirectoryReasons = map[string]string{
	"unsafe_acl":          "acl",
	"unsafe_owner":        "owner",
	"unsafe_reparse_path": "reparse",
	"unsafe_path":         "path",
	"unsafe_links":        "links",
	"unsafe_parent":       "parent",
	"unsafe_permissions":  "permissions",
}

func stateDirectoryError(err error) error {
	if err != nil {
		if reason, ok := stateDirectoryReasons[err.Error()]; ok {
			return errors.New(unsafeStateDirectory + "_" + reason)
		}
	}
	return errors.New(unsafeStateDirectory)
}
