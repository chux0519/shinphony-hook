package main

// Which pairings are this phone's (iter-20261130-pairing-replace). A computer
// can hold several pairings of one phone (an old plaintext one beside a new
// private one) and sends every event to each. The App tags each pairing with
// a per-computer phone tag; `pairings --json` / `--stdin` lists the active
// pairings with `thisPhone`, and the user retires the ones they pick. Nothing
// here retires on its own (F1b's dead 401 pairings stay pairing_health.go's).
import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"net.potafree/shinphony/hook/internal/notifier"
)

// pairingsInput is the App's form (`pairings --stdin`, POST /v1/pairings).
type pairingsInput struct {
	Phone          string   `json:"phone,omitempty"`
	RetireProfiles []string `json:"retireProfiles,omitempty"`
}

type pairingLast struct {
	Code string `json:"code"`
	At   string `json:"at"`
}

// pairingView is one active pairing as the phone sees it: never a token,
// hostId, host hash or tag.
type pairingView struct {
	Profile string       `json:"profile"`
	Lane    string       `json:"lane"`
	Private bool         `json:"private"`
	Created string       `json:"created"`
	Last    *pairingLast `json:"last"`
	// ThisPhone: true or false for a tagged pairing when the caller said its
	// tag, "unknown" otherwise.
	ThisPhone any `json:"thisPhone"`
}

type pairingsAnswer struct {
	Pairings []pairingView `json:"pairings"`
	Retired  []string      `json:"retired"`
}

// pairingsError is an answer the caller reads: {"error": code}.
type pairingsError struct {
	code   string
	status int
}

func (e pairingsError) Error() string { return e.code }

func (in pairingsInput) valid() bool {
	if in.Phone != "" && !notifier.ValidPhone(in.Phone) {
		return false
	}
	for _, p := range in.RetireProfiles {
		if !identifier.MatchString(p) {
			return false
		}
	}
	return true
}

// answerPairings retires what the input asks (all or nothing: an unknown
// profile moves nothing) and lists what is left. The daemon calls it under
// the delivery lock.
func answerPairings(m notifier.Manager, q *queue, in pairingsInput, now time.Time) (pairingsAnswer, error) {
	out := pairingsAnswer{Pairings: []pairingView{}, Retired: []string{}}
	if !in.valid() {
		return out, pairingsError{"invalid_input", 400}
	}
	pairings, err := m.Pairings()
	if err != nil && neverPaired(m.Directory) {
		// No credentials directory yet: this computer never paired.
		pairings, err = nil, nil
	}
	if err != nil {
		return out, pairingsError{"pairings_unavailable", 503}
	}
	byProfile := map[string]notifier.Pairing{}
	for _, p := range pairings {
		byProfile[p.Profile] = p
	}
	seen := map[string]bool{}
	for _, p := range in.RetireProfiles {
		if _, ok := byProfile[p]; !ok || seen[p] {
			return out, pairingsError{"unknown_profile", 404}
		}
		seen[p] = true
	}
	for _, p := range in.RetireProfiles {
		if err = retireByUser(m, q, byProfile[p], now); err != nil {
			return out, pairingsError{"retire_failed", 409}
		}
		out.Retired = append(out.Retired, p)
	}
	if len(out.Retired) > 0 {
		if pairings, err = m.Pairings(); err != nil {
			return out, pairingsError{"pairings_unavailable", 503}
		}
	}
	for _, p := range pairings {
		v := pairingView{Profile: p.Profile, Lane: p.Lane, Private: p.E2E, Created: p.Created.UTC().Format(time.RFC3339), ThisPhone: "unknown"}
		if in.Phone != "" && p.Phone != "" {
			v.ThisPhone = p.Phone == in.Phone
		}
		if q != nil {
			var code string
			var at int64
			if q.db.QueryRow("SELECT last_code,last_at FROM pairing_health WHERE profile=?", p.Profile).Scan(&code, &at) == nil && code != "" {
				v.Last = &pairingLast{Code: code, At: time.Unix(at, 0).UTC().Format(time.RFC3339)}
			}
		}
		out.Pairings = append(out.Pairings, v)
	}
	return out, nil
}

// retireByUser retires one pairing the user picked, like F1b: the credential
// moves to retired/, its pending events are dropped, pairing_health says
// pairing_retired, and the trace records deliver.pairing_retired by "user".
// There is no event behind it: the record's event is "in-" + 16 random hex.
func retireByUser(m notifier.Manager, q *queue, p notifier.Pairing, now time.Time) error {
	if err := m.Retire(p.Profile); err != nil {
		return err
	}
	if q == nil {
		return nil
	}
	if _, err := q.db.Exec("UPDATE outbox SET state='failed',last_code='pairing_retired' WHERE profile=? AND state='pending'", p.Profile); err != nil {
		return err
	}
	if _, err := q.db.Exec(`INSERT INTO pairing_health(profile,last_code,last_at) VALUES(?,'pairing_retired',?)
 ON CONFLICT(profile) DO UPDATE SET last_code='pairing_retired', last_at=excluded.last_at`, p.Profile, now.Unix()); err != nil {
		return err
	}
	if q.trace != nil {
		var b [8]byte
		rand.Read(b[:])
		q.trace.add(traceRecord{V: 1, At: traceAt(now), Layer: "hook", Event: "in-" + hex.EncodeToString(b[:]), Step: "deliver", Outcome: "skip",
			Reason: "deliver.pairing_retired", Data: map[string]any{"host": traceHost(p.Host), "code": "pairing_retired", "by": "user"}})
	}
	return nil
}

// pairingsMode is which form asked: the human `--json` / `--retire-profile`
// or the App's `--stdin`. Each prints its own shape of the same answer.
type pairingsMode int

const (
	pairingsText pairingsMode = iota
	pairingsJSON
	pairingsRetireOne
	pairingsStdinMode
)

// parsePairingsArgs reads `pairings` arguments (and stdin for --stdin).
func parsePairingsArgs(args []string, stdin io.Reader) (pairingsMode, pairingsInput, string, error) {
	var in pairingsInput
	mode, host := pairingsText, ""
	usage := pairingsError{"usage: pairings [--json [--phone <tag>] | --retire-profile <profile> | --stdin | --retire <hostId>]", 400}
	for i := 0; i < len(args); i++ {
		value := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		var ok = true
		switch args[i] {
		case "--json":
			mode = max(mode, pairingsJSON)
		case "--phone":
			in.Phone, ok = value()
		case "--retire-profile":
			var p string
			p, ok = value()
			in.RetireProfiles = append(in.RetireProfiles, p)
			mode = max(mode, pairingsRetireOne)
		case "--retire":
			host, ok = value()
		case "--stdin":
			mode = pairingsStdinMode
		default:
			ok = false
		}
		if !ok {
			return mode, in, host, usage
		}
	}
	switch {
	case host != "" && (mode != pairingsText || in.Phone != ""):
		return mode, in, host, usage
	case mode == pairingsStdinMode && (len(args) != 1):
		return mode, in, host, usage
	case mode == pairingsRetireOne && (len(in.RetireProfiles) != 1 || in.Phone != "" || len(args) != 2):
		return mode, in, host, usage
	case in.Phone != "" && mode != pairingsJSON:
		return mode, in, host, usage
	}
	if mode == pairingsStdinMode {
		if stdin == nil {
			return mode, in, host, pairingsError{"invalid_input", 400}
		}
		d := json.NewDecoder(io.LimitReader(stdin, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			return mode, in, host, pairingsError{"invalid_input", 400}
		}
	}
	if !in.valid() {
		return mode, in, host, pairingsError{"invalid_input", 400}
	}
	return mode, in, host, nil
}

// printPairings writes the mode's shape of an answer, or {"error": code} and
// the error (a nonzero exit).
func printPairings(mode pairingsMode, a pairingsAnswer, err error, out io.Writer) error {
	enc := json.NewEncoder(out)
	if err != nil {
		code := err.Error()
		var pe pairingsError
		if errors.As(err, &pe) {
			code = pe.code
		}
		if len(code) > 64 || !identifier.MatchString(code) {
			code = "invalid_input"
		}
		enc.Encode(map[string]string{"error": code})
		return errors.New(code)
	}
	switch mode {
	case pairingsJSON:
		return enc.Encode(map[string]any{"pairings": a.Pairings})
	case pairingsRetireOne:
		return enc.Encode(map[string]any{"retired": a.Retired[0]})
	}
	return enc.Encode(a)
}

// pairingsLocal answers in this process (tests, and the CLI when the service
// is not running).
func pairingsLocal(creds string, q *queue, mode pairingsMode, in pairingsInput, out io.Writer) error {
	a, err := answerPairings(notifier.Manager{Directory: creds}, q, in, time.Now())
	return printPairings(mode, a, err, out)
}

// pairingsStdin is `pairings --stdin` run locally.
func pairingsStdin(creds string, q *queue, stdin io.Reader, out io.Writer) error {
	mode, in, _, err := parsePairingsArgs([]string{"--stdin"}, stdin)
	if err != nil {
		return printPairings(mode, pairingsAnswer{}, err, out)
	}
	return pairingsLocal(creds, q, mode, in, out)
}

// pairingsViaService asks the running service (POST /v1/pairings), so a
// retire happens under its delivery lock and its trace records it. ok is
// false when no service answered; a service too old for the route is the
// error service_outdated.
func pairingsViaService(dir string, in pairingsInput) (a pairingsAnswer, err error, ok bool) {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialLocal(ctx, dir)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second}
	body, _ := json.Marshal(in)
	resp, err := client.Post("http://localhost/v1/pairings", "application/json", bytes.NewReader(body))
	if err != nil {
		return a, nil, false
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return a, pairingsError{"invalid_service_response", 502}, true
	}
	if resp.StatusCode == 404 && !bytes.Contains(raw, []byte(`"error"`)) {
		// An older service without the route: it may be sending, so this
		// process must not retire beside it (formal PairingRetire R1).
		return a, pairingsError{"service_outdated", 503}, true
	}
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) != nil || !identifier.MatchString(e.Error) {
			e.Error = "request_rejected"
		}
		return a, pairingsError{e.Error, resp.StatusCode}, true
	}
	if json.Unmarshal(raw, &a) != nil || a.Pairings == nil || a.Retired == nil {
		return a, pairingsError{"invalid_service_response", 502}, true
	}
	return a, nil, true
}

// registerPairings is POST /v1/pairings: the list, and the user's retires,
// under the delivery lock (no send to a pairing after its retire answers).
func registerPairings(mux *http.ServeMux, q *queue, m notifier.Manager, wakeInventory func()) {
	mux.HandleFunc("POST /v1/pairings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var in pairingsInput
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_input"})
			return
		}
		q.profileMu.Lock()
		a, err := answerPairings(m, q, in, time.Now())
		q.profileMu.Unlock()
		if err != nil {
			status := 400
			var pe pairingsError
			if errors.As(err, &pe) {
				status = pe.status
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if len(a.Retired) > 0 && wakeInventory != nil {
			wakeInventory()
		}
		json.NewEncoder(w).Encode(a)
	})
}

// neverPaired: the credentials directory does not exist (its parent does), so
// there is nothing to list. Anything else unreadable stays an error.
func neverPaired(dir string) bool {
	_, err := os.Lstat(dir)
	if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	_, err = os.Lstat(filepath.Dir(dir))
	return err == nil
}
