//go:build !windows

package main

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// The lab's phone (P3, part 6): it has the run's E2E test key, opens what the
// fake APNs received (alerts and Live Activity updates) and the bodies the
// relay accepted, and reports what a phone would have.

// labOpen is the phone's side of e2eSeal (the App does the same with CryptoKit).
func labOpen(phone *ecdh.PrivateKey, envelope e2eEnvelope, hostRef string) ([]byte, error) {
	bad := errors.New("invalid_envelope")
	ephRaw, err := base64.RawURLEncoding.Strict().DecodeString(envelope.EPK)
	if err != nil || envelope.V != e2eVersion {
		return nil, bad
	}
	eph, err := ecdh.X25519().NewPublicKey(ephRaw)
	if err != nil {
		return nil, err
	}
	shared, err := phone.ECDH(eph)
	if err != nil {
		return nil, err
	}
	key, err := e2eDeriveKey(shared, ephRaw, phone.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(envelope.N)
	if err != nil || len(nonce) != e2eNonceBytes {
		return nil, bad
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(envelope.CT)
	if err != nil {
		return nil, bad
	}
	box, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	return box.Open(nil, nonce, sealed, e2eAAD(hostRef))
}

// labOpenMap opens an envelope given as decoded JSON into a map.
func labOpenMap(phone *ecdh.PrivateKey, v any, hostRef string) (map[string]any, error) {
	raw, _ := json.Marshal(v)
	var envelope e2eEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	plain, err := labOpen(phone, envelope, hostRef)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err = json.Unmarshal(plain, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// labPhone is what the phone saw.
type labPhone struct {
	// Pushes: one per event the relay accepted, in the order it accepted them,
	// in the trace push shape ({eventId, status, category, silent, details,
	// liveActivityRoute}), opened from the body the relay got.
	Pushes map[string]map[string]any
	Order  []string
	// Alerts: the APNs alert request per event, and the details the phone
	// opened from it.
	Alerts map[string]labAPNs
	// Live: the Live Activity updates, in order, with the event each shows and
	// the route the phone opened from it.
	Live []labLiveUpdate
	// Problems the phone itself found (an envelope it cannot open, a host it
	// does not know, an alert that differs from what the relay accepted).
	Problems []string
}

type labLiveUpdate struct {
	Seq     int
	EventID string
	HostRef string
	Route   map[string]any
}

// labPhoneOf opens a run's relay traffic with the sandbox's phone key.
func labPhoneOf(sb *labSandbox, events []labRelayEvent, apns []labAPNs) labPhone {
	p := labPhone{Pushes: map[string]map[string]any{}, Alerts: map[string]labAPNs{}}
	fail := func(format string, args ...any) { p.Problems = append(p.Problems, fmt.Sprintf(format, args...)) }
	hostRef := e2eHostRef(sb.Profile)
	bodies := map[string]map[string]any{}
	for _, e := range events {
		if e.Status != 202 || e.Body == nil {
			continue
		}
		if sb.OldHostID != "" && e.Host == sb.OldHostID {
			// The old pairing of the same phone: the app forgot it, so what it
			// sends is a duplicate the app drops (labOldPairingCheck counts it).
			continue
		}
		id, _ := e.Body["eventId"].(string)
		if _, dup := p.Pushes[id]; dup {
			continue
		}
		push, err := labPushOf(sb.Phone, e.Body, hostRef)
		if err != nil {
			fail("event %s: the phone cannot open what the relay accepted: %v", shortTraceID(id), err)
			continue
		}
		bodies[id] = e.Body
		p.Pushes[id] = push
		p.Order = append(p.Order, id)
	}
	for _, a := range apns {
		if a.Failed {
			continue
		}
		switch a.Kind {
		case "alert":
			sh, _ := a.Body["shinphony"].(map[string]any)
			id, _ := sh["eventId"].(string)
			if host, _ := sh["hostId"].(string); sb.OldHostID != "" && host == sb.OldHostID {
				continue
			}
			if host, _ := sh["hostId"].(string); host != sb.HostID {
				fail("alert %s names host %q, the phone has %q (host_unknown)", shortTraceID(id), host, sb.HostID)
			}
			if ref, ok := a.Body["hostRef"].(string); ok && ref != hostRef {
				fail("alert %s names hostRef %s, the phone's pairing is %s", shortTraceID(id), ref, hostRef)
			}
			if _, seen := p.Alerts[id]; !seen {
				p.Alerts[id] = a
			}
			body := bodies[id]
			if body == nil {
				fail("alert %s: the relay accepted no such event", shortTraceID(id))
				continue
			}
			if sealed, ok := body["e2e"]; ok {
				got, _ := json.Marshal(a.Body["e2e"])
				want, _ := json.Marshal(sealed)
				if string(got) != string(want) {
					fail("alert %s: the envelope differs from the one the Hook sealed", shortTraceID(id))
				}
			}
		case "live":
			state, _ := a.Body["aps"].(map[string]any)
			cs, _ := state["content-state"].(map[string]any)
			u := labLiveUpdate{Seq: a.Seq}
			u.EventID, _ = cs["eventId"].(string)
			u.HostRef, _ = cs["hostRef"].(string)
			if u.HostRef != "" && u.HostRef != hostRef {
				fail("Live Activity update %d names hostRef %s, the phone's pairing is %s (host_unknown)", a.Seq, u.HostRef, hostRef)
			}
			if r, ok := cs["route"]; ok && r != nil {
				route, err := labOpenMap(sb.Phone, r, hostRef)
				if err != nil {
					fail("Live Activity update %d: the phone cannot open its route: %v", a.Seq, err)
				}
				u.Route = route
			} else if c, _ := cs["contextJSON"].(string); c != "" {
				json.Unmarshal([]byte(c), &u.Route)
				delete(u.Route, "preview")
			}
			p.Live = append(p.Live, u)
		}
	}
	for _, id := range p.Order {
		if _, ok := p.Alerts[id]; !ok {
			fail("event %s (%s): accepted by the relay, never sent to the phone", shortTraceID(id), pushString(p.Pushes[id], "category"))
		}
	}
	return p
}

// labPushOf is a relay body as the phone opens it, in the trace push shape.
func labPushOf(phone *ecdh.PrivateKey, body map[string]any, hostRef string) (map[string]any, error) {
	if sealed, ok := body["e2e"]; ok {
		if ref, _ := body["hostRef"].(string); ref != hostRef {
			return nil, fmt.Errorf("hostRef %v is not the phone's pairing", body["hostRef"])
		}
		details, err := labOpenMap(phone, sealed, hostRef)
		if err != nil {
			return nil, err
		}
		push := map[string]any{"eventId": body["eventId"], "status": body["status"], "category": details["category"],
			"silent": details["visibility"] == "silent", "details": details, "liveActivityRoute": nil}
		if r, ok := body["routeE2E"]; ok {
			route, err := labOpenMap(phone, r, hostRef)
			if err != nil {
				return nil, fmt.Errorf("route: %v", err)
			}
			push["liveActivityRoute"] = route
		}
		return push, nil
	}
	details := map[string]any{}
	for _, k := range []string{"category", "agent", "session", "title", "body", "project", "visibility"} {
		if v, ok := body[k]; ok {
			details[k] = v
		}
	}
	push := map[string]any{"eventId": body["eventId"], "status": body["status"], "category": body["category"],
		"silent": body["visibility"] == "silent", "details": details, "liveActivityRoute": nil}
	if c, ok := body["context"].(map[string]any); ok {
		route := map[string]any{}
		for k, v := range c {
			if k != "preview" {
				route[k] = v
			}
		}
		details["route"], push["liveActivityRoute"] = route, route
	}
	return push, nil
}
