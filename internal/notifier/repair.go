package notifier

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var ErrPairingMismatch = errors.New("pairing_mismatch")

var (
	errUnsafeACL   = errors.New("credentials_unsafe_acl")
	errUnsafeOwner = errors.New("credentials_unsafe_owner")
)

var repairScope struct {
	sync.Mutex
	dir    string
	record func(removed []string, files int)
}

func SetRepairDirectory(dir string, record func(removed []string, files int)) func() {
	repairScope.Lock()
	defer repairScope.Unlock()
	previousDir, previousRecord := repairScope.dir, repairScope.record
	repairScope.dir, repairScope.record = "", record
	if filepath.IsAbs(dir) {
		repairScope.dir = filepath.Clean(dir)
	}
	return func() {
		repairScope.Lock()
		defer repairScope.Unlock()
		repairScope.dir, repairScope.record = previousDir, previousRecord
	}
}

func repairAllowed(path string, dir bool) bool {
	repairScope.Lock()
	root := repairScope.dir
	repairScope.Unlock()
	if root == "" || !filepath.IsAbs(path) {
		return false
	}
	same := func(a, b string) bool { return a == b }
	if runtime.GOOS == "windows" {
		same = strings.EqualFold
	}
	path = filepath.Clean(path)
	if dir {
		return same(path, root)
	}
	return same(filepath.Dir(path), root)
}

func noteRepair(removed []string, files int) {
	repairScope.Lock()
	record := repairScope.record
	repairScope.Unlock()
	if record != nil {
		record(removed, files)
	}
}
