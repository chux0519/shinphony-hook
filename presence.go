package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type presence struct {
	Profile string `json:"profile"`
	TTY     string `json:"tty"`
	Active  bool   `json:"active"`
}

func (q *queue) registerPresence(mux *http.ServeMux) {
	q.registerHcPresence(mux)
	q.registerRexPresence(mux)
	mux.HandleFunc("POST /v1/presence", func(w http.ResponseWriter, r *http.Request) {
		var p presence
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		d.DisallowUnknownFields()
		if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !identifier.MatchString(p.Profile) || !regexp.MustCompile(`^/dev/[A-Za-z0-9/_-]{1,100}$`).MatchString(p.TTY) {
			http.Error(w, "invalid_presence", 400)
			return
		}
		var err error
		now := presenceNow()
		if p.Active {
			var held int
			renew := q.db.QueryRow("SELECT count(*) FROM task_presence WHERE profile=? AND tty=? AND expires>?", p.Profile, p.TTY, now.Unix()).Scan(&held) == nil && held > 0
			_, err = q.db.Exec("INSERT INTO task_presence VALUES(?,?,?) ON CONFLICT(profile) DO UPDATE SET tty=excluded.tty,expires=excluded.expires", p.Profile, p.TTY, now.Unix()+20)
			if err == nil {
				q.rememberRecent(r.Context(), p.Profile, p.TTY)
				if !renew {
					q.tracePresence(now, "presence.active", map[string]any{"kind": "tmux", "expires": (now.Unix() + 20) * 1000})
				}
			}
		} else {
			var res sql.Result
			if res, err = q.db.Exec("DELETE FROM task_presence WHERE profile=? AND tty=?", p.Profile, p.TTY); err == nil {
				n, _ := res.RowsAffected()
				q.tracePresence(now, "presence.inactive", map[string]any{"kind": "tmux", "cleared": n > 0})
			}
		}
		if err != nil {
			http.Error(w, "storage_unavailable", 503)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "expiresIn": 20})
	})
}
func (q *queue) activelyViewing(ctx context.Context, profile string, c *localSnapshot) bool {
	q.expirePresence(presenceNow().Unix(), profile)
	if c.Multiplexer == "rex" {
		var target string
		return q.db.QueryRow("SELECT target FROM rex_presence WHERE profile=? AND expires>?", profile, presenceNow().Unix()).Scan(&target) == nil && target == snapshotRouteKey(c)
	}
	if c.Multiplexer == "hc" {
		var target string
		return q.db.QueryRow("SELECT target FROM hc_presence WHERE profile=? AND expires>?", profile, presenceNow().Unix()).Scan(&target) == nil && target == snapshotRouteKey(c)
	}
	var tty string
	if q.db.QueryRow("SELECT tty FROM task_presence WHERE profile=? AND expires>?", profile, presenceNow().Unix()).Scan(&tty) != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	output, err := tmuxOutput(ctx, "-S", c.Socket, "list-clients", "-F", "#{client_tty}\t#{pane_id}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(output, "\n") {
		if line == tty+"\t"+c.PaneID {
			return true
		}
	}
	return false
}

// viewingSilent is the payload an event of a pane the phone is viewing is sent
// with: the same details, visibility silent. banner is true when that changed
// the payload. ok is false for a row an older binary queued without details:
// it has nothing to send silent and is suppressed as before.
func viewingSilent(payload string) (out string, banner, ok bool) {
	if payload == "" {
		return "", false, false
	}
	var fields map[string]any
	if json.Unmarshal([]byte(payload), &fields) != nil {
		return "", false, false
	}
	if fields["visibility"] == "silent" {
		return payload, false, true
	}
	fields["visibility"] = "silent"
	b, err := json.Marshal(fields)
	if err != nil {
		return "", false, false
	}
	return string(b), true, true
}

var presenceNow = time.Now

func (q *queue) tracePresence(at time.Time, reason string, data map[string]any) {
	if q.trace == nil {
		return
	}
	b, _ := json.Marshal(data)
	sum := sha256.Sum256([]byte(strconv.FormatInt(at.UnixNano(), 10) + "\x00" + reason + "\x00" + string(b)))
	q.trace.add(traceRecord{V: 1, At: traceAt(at), Layer: "hook", Event: "in-" + hex.EncodeToString(sum[:8]), Step: "presence", Outcome: "ok", Reason: reason, Data: data})
}

func (q *queue) presencePane(routeKey string) map[string]any {
	data := map[string]any{"kind": "hc"}
	var raw string
	var c localSnapshot
	if q.db.QueryRow("SELECT snapshot FROM task_contexts WHERE route_key=?", routeKey).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &c) == nil && c.Hc != nil && hcAddressRE.MatchString(c.Hc.Address) {
		data["pane"] = c.Hc.Address
	}
	return data
}

func (q *queue) expirePresence(now int64, profile string) error {
	type lease struct{ kind, profile, target string }
	rows, err := q.db.Query(`SELECT 'hc', profile, target FROM hc_presence WHERE expires<=? AND (?='' OR profile=?)
 UNION ALL SELECT 'rex', profile, target FROM rex_presence WHERE expires<=? AND (?='' OR profile=?)
 UNION ALL SELECT 'tmux', profile, '' FROM task_presence WHERE expires<=? AND (?='' OR profile=?)`, now, profile, profile, now, profile, profile, now, profile, profile)
	if err != nil {
		return err
	}
	var leases []lease
	for rows.Next() {
		var l lease
		if err = rows.Scan(&l.kind, &l.profile, &l.target); err != nil {
			rows.Close()
			return err
		}
		leases = append(leases, l)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	at := presenceNow()
	for _, l := range leases {
		var res sql.Result
		data := map[string]any{"kind": "tmux"}
		if l.kind == "hc" {
			res, err = q.db.Exec("DELETE FROM hc_presence WHERE profile=? AND target=? AND expires<=?", l.profile, l.target, now)
			data = q.presencePane(l.target)
		} else if l.kind == "rex" {
			res, err = q.db.Exec("DELETE FROM rex_presence WHERE profile=? AND target=? AND expires<=?", l.profile, l.target, now)
			data = q.rexPresencePane(l.target)
		} else {
			res, err = q.db.Exec("DELETE FROM task_presence WHERE profile=? AND expires<=?", l.profile, now)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			q.tracePresence(at, "presence.expired", data)
		}
	}
	return nil
}
