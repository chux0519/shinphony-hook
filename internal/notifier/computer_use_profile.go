package notifier

import (
	"os"
	"regexp"
	"strings"
	"time"
)

var computerUseProfile = func() string { return "" }

const windowsComputerUseRoot = `\AppData\Local\OpenAI\Codex\runtimes\cua_node\`
const windowsComputerUseExe = `\bin\node_modules\@oai\sky\bin\windows\codex-computer-use.exe`

var windowsDrivePath = regexp.MustCompile(`^[A-Za-z]:\\`)
var windowsComputerUseTail = regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(windowsComputerUseRoot) + `[0-9a-f]{16}` + regexp.QuoteMeta(windowsComputerUseExe) + `$`)

func windowsComputerUsePath(path string) bool {
	profile := strings.TrimRight(computerUseProfile(), `\`)
	if profile == "" || !windowsDrivePath.MatchString(profile) || len(path) <= len(profile) || !strings.EqualFold(path[:len(profile)], profile) {
		return false
	}
	return windowsComputerUseTail.MatchString(path[len(profile):])
}

func ResolveComputerUse(args []string) []string {
	if !ComputerUseCommand(args) {
		return nil
	}
	if info, err := os.Lstat(args[0]); err == nil && info.Mode().IsRegular() {
		return args
	}
	if !windowsComputerUsePath(args[0]) {
		return nil
	}
	root := args[0][:len(strings.TrimRight(computerUseProfile(), `\`))+len(windowsComputerUseRoot)]
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var best string
	var newest time.Time
	for _, e := range entries {
		candidate := root + e.Name() + windowsComputerUseExe
		if !e.IsDir() || !windowsComputerUsePath(candidate) {
			continue
		}
		info, err := os.Lstat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if best == "" || info.ModTime().After(newest) {
			best, newest = candidate, info.ModTime()
		}
	}
	if best == "" {
		return nil
	}
	return []string{best, args[1]}
}
