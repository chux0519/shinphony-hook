package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

func (q *queue) registerRexPresence(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/rex-presence", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Profile string    `json:"profile"`
			Event   string    `json:"event"`
			Target  *rexRoute `json:"target,omitempty"`
			Active  bool      `json:"active"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		d.DisallowUnknownFields()
		if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !identifier.MatchString(p.Profile) || ((p.Target == nil && !identifier.MatchString(p.Event)) || (p.Target != nil && (p.Event != "" || !p.Target.valid()))) {
			http.Error(w, "invalid_presence", 400)
			return
		}
		var c *localSnapshot
		if p.Target != nil {
			c = q.rexContextForIdentity(*p.Target)
		} else {
			c = q.contextForEventAt(p.Event, presenceNow())
		}
		if c == nil || c.Multiplexer != "rex" || !c.Rex.valid() {
			http.Error(w, "target_expired_or_replaced", 404)
			return
		}
		key := snapshotRouteKey(c)
		now := presenceNow()
		data := map[string]any{"kind": "rex", "pane": c.Rex.Block}
		if p.Active {
			ctx, cancel := context.WithTimeout(r.Context(), 1200*time.Millisecond)
			defer cancel()
			if !rexBlockLive(ctx, c) {
				http.Error(w, "target_exited_or_replaced", 409)
				return
			}
			var held int
			renew := q.db.QueryRow("SELECT count(*) FROM rex_presence WHERE profile=? AND target=? AND expires>?", p.Profile, key, now.Unix()).Scan(&held) == nil && held > 0
			if _, e := q.db.Exec("INSERT INTO rex_presence VALUES(?,?,?) ON CONFLICT(profile) DO UPDATE SET target=excluded.target,expires=excluded.expires", p.Profile, key, now.Unix()+20); e != nil {
				http.Error(w, "storage_unavailable", 503)
				return
			}
			if !renew {
				data["expires"] = (now.Unix() + 20) * 1000
				q.tracePresence(now, "presence.active", data)
			}
		} else {
			res, e := q.db.Exec("DELETE FROM rex_presence WHERE profile=? AND target=?", p.Profile, key)
			if e != nil {
				http.Error(w, "storage_unavailable", 503)
				return
			}
			n, _ := res.RowsAffected()
			data["cleared"] = n > 0
			q.tracePresence(now, "presence.inactive", data)
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "expiresIn": 20})
	})
}

func rexBlockLive(ctx context.Context, c *localSnapshot) bool {
	st, ok := rexStatus(ctx)
	return ok && st.InstanceID == c.Rex.Instance && rexBlockProgram(ctx, c.Rex.Block) != 0
}

func (q *queue) rexContextForIdentity(t rexRoute) *localSnapshot {
	rows, e := q.db.Query("SELECT snapshot FROM task_contexts WHERE updated>? ORDER BY updated DESC LIMIT 128", presenceNow().Unix()-86400)
	if e != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var c localSnapshot
		if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &c) != nil || c.Multiplexer != "rex" || c.Rex == nil {
			continue
		}
		if *c.Rex == t {
			return &c
		}
	}
	return nil
}

func (q *queue) rexPresencePane(routeKey string) map[string]any {
	data := map[string]any{"kind": "rex"}
	var raw string
	var c localSnapshot
	if q.db.QueryRow("SELECT snapshot FROM task_contexts WHERE route_key=?", routeKey).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &c) == nil && c.Rex != nil && rexBlockRE.MatchString(c.Rex.Block) {
		data["pane"] = c.Rex.Block
	}
	return data
}
