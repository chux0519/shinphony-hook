//go:build windows

package notifier

import "golang.org/x/sys/windows"

func init() {
	computerUseProfile = func() string {
		dir, err := windows.GetCurrentProcessToken().GetUserProfileDirectory()
		if err != nil {
			return ""
		}
		return dir
	}
}
