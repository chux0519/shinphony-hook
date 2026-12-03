package main

// `shinphony-hook update ... --json`: the Hook App's update controls.
//
//	update --json               the switch, the installed release, the last run
//	update --auto on|off --json the automatic-updates switch (policy.enabled)
//	update --check --json       signed metadata only: installed vs available
//	update --now --json         check, download, verify and apply now
//
// --check and --now are the user's own request: they work with automatic
// updates off and ignore the cooldown. Neither revives an uninstalled service.
// Every answer is one JSON object; a failure is {"error": code}.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

func updateCLI(dir, creds string, args []string, out io.Writer) error {
	enc := json.NewEncoder(out)
	fail := func(err error) error {
		code := err.Error()
		if len(code) > 64 || !identifier.MatchString(code) {
			code = "update_failed"
		}
		enc.Encode(map[string]string{"error": code})
		return errors.New(code)
	}
	mode, auto, jsonOut := "", "", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			jsonOut = true
		case "--check", "--now":
			if mode != "" {
				return errors.New(updateUsage)
			}
			mode = args[i]
		case "--auto":
			if mode != "" || i+1 >= len(args) || (args[i+1] != "on" && args[i+1] != "off") {
				return errors.New(updateUsage)
			}
			mode, auto = "--auto", args[i+1]
			i++
		default:
			return errors.New(updateUsage)
		}
	}
	if !jsonOut {
		return errors.New(updateUsage)
	}
	ud := filepath.Join(dir, "updates")
	if err := prepareDir(ud); err != nil {
		return fail(err)
	}
	_ = ensureUpdatesConfigured(dir)
	var policy updatePolicy
	configured := readPrivateJSON(filepath.Join(ud, "policy.json"), &policy) == nil

	switch mode {
	case "":
		return enc.Encode(map[string]any{
			"configured": configured, "automatic": configured && policy.Enabled,
			"installed": sequence(), "last": updateProgress(dir),
		})
	case "--auto":
		if !configured {
			return fail(errors.New("update_not_configured"))
		}
		policy.Enabled = auto == "on"
		if err := storeUpdatePolicy(dir, policy, false); err != nil {
			return fail(err)
		}
		return enc.Encode(map[string]bool{"automatic": policy.Enabled})
	}
	if _, err := os.Lstat(filepath.Join(dir, "updates-disabled")); err == nil || !os.IsNotExist(err) {
		return fail(errors.New("service_uninstalled"))
	}
	if !configured {
		return fail(errors.New("update_not_configured"))
	}
	if mode == "--check" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _, info, err := latestRelease(ctx, ud, policy, updateHTTPClient)
		if err != nil {
			return fail(errors.New("update_check_failed"))
		}
		return enc.Encode(map[string]any{"installed": sequence(), "available": info.Sequence, "updateAvailable": info.Sequence > sequence()})
	}
	installed := sequence()
	s, info, err := runUpdate(dir, creds, 0, true)
	if err != nil {
		return fail(err)
	}
	return enc.Encode(map[string]any{
		"updated": info.Sequence > installed, "installed": installed, "available": info.Sequence, "state": s.State,
	})
}

const updateUsage = "usage: update [--check | --now | --auto on|off] --json"
