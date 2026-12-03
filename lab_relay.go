//go:build !windows

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// labRelay is tool/lab_relay.mjs: the real relay code on 127.0.0.1 with a fake
// APNs. Every event the Hook sends and every request APNs would get come back
// on its stdout for the phone sink.
type labRelay struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	port int

	mu      sync.Mutex
	nextID  int
	replies map[int]chan json.RawMessage
	events  []labRelayEvent
	apns    []labAPNs
	changed time.Time
	done    chan struct{}
}

// labRelayEvent is one POST /v1/events: the body the Hook sent and the answer.
type labRelayEvent struct {
	At     int64           `json:"at"`
	Host   string          `json:"host"`
	Body   map[string]any  `json:"body"`
	Status int             `json:"status"`
	Answer json.RawMessage `json:"answer"`
	// Shown is the event the followed Live Activity shows after this one.
	Shown *string `json:"shown"`
}

// labAPNs is one request the fake APNs got: an alert, a Live Activity update or
// a push-to-start.
type labAPNs struct {
	Seq     int               `json:"seq"`
	At      int64             `json:"at"`
	Kind    string            `json:"kind"`
	Token   string            `json:"token"`
	Headers map[string]string `json:"headers"`
	Body    map[string]any    `json:"body"`
	EventID string            `json:"eventId"`
	Failed  bool              `json:"failed"`
}

func startLabRelay(repo string, stderr io.Writer) (*labRelay, error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, errors.New("node is not installed: the lab needs it for the relay")
	}
	script := filepath.Join(repo, "tool", "lab_relay.mjs")
	if _, err = os.Stat(script); err != nil {
		return nil, fmt.Errorf("lab relay: %v (run the lab from the ShinphonyHook repo, or pass --repo)", err)
	}
	r := &labRelay{replies: map[int]chan json.RawMessage{}, done: make(chan struct{})}
	r.cmd = exec.Command(node, script)
	r.cmd.Stderr = stderr
	if r.in, err = r.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := r.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = r.cmd.Start(); err != nil {
		return nil, err
	}
	ready := make(chan int, 1)
	go r.read(bufio.NewReaderSize(out, 1<<20), ready)
	select {
	case r.port = <-ready:
	case <-time.After(15 * time.Second):
		r.close()
		return nil, errors.New("lab relay did not start")
	}
	if r.port == 0 {
		r.close()
		return nil, errors.New("lab relay exited at start")
	}
	return r, nil
}

func (r *labRelay) read(out *bufio.Reader, ready chan<- int) {
	defer close(r.done)
	defer func() {
		select {
		case ready <- 0:
		default:
		}
	}()
	for {
		line, err := out.ReadBytes('\n')
		if len(line) > 0 {
			var m struct {
				Ready  *struct{ Port int } `json:"ready"`
				Reply  *int                `json:"reply"`
				Events *labRelayEvent      `json:"events"`
				APNs   *labAPNs            `json:"apns"`
			}
			if json.Unmarshal(line, &m) == nil {
				r.mu.Lock()
				switch {
				case m.Ready != nil:
					ready <- m.Ready.Port
				case m.Reply != nil:
					if ch := r.replies[*m.Reply]; ch != nil {
						ch <- append(json.RawMessage{}, line...)
						delete(r.replies, *m.Reply)
					}
				case m.Events != nil:
					r.events = append(r.events, *m.Events)
					r.changed = time.Now()
				case m.APNs != nil:
					r.apns = append(r.apns, *m.APNs)
					r.changed = time.Now()
				}
				r.mu.Unlock()
			}
		}
		if err != nil {
			return
		}
	}
}

// call sends one command and waits for its reply.
func (r *labRelay) call(command map[string]any) (json.RawMessage, error) {
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	ch := make(chan json.RawMessage, 1)
	r.replies[id] = ch
	r.mu.Unlock()
	command["id"] = id
	raw, _ := json.Marshal(command)
	if _, err := r.in.Write(append(raw, '\n')); err != nil {
		return nil, err
	}
	select {
	case reply := <-ch:
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(reply, &e) == nil && e.Error != "" {
			return nil, errors.New("lab relay: " + e.Error)
		}
		return reply, nil
	case <-r.done:
		return nil, errors.New("lab relay exited")
	case <-time.After(10 * time.Second):
		return nil, errors.New("lab relay did not answer")
	}
}

// labHost is one pairing the phone has, as the relay sees it.
type labHost struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// setup registers the phone, pairs the hosts and follows `follow` with the Live
// Activity. It answers each host's token.
func (r *labRelay) setup(hosts []labHost, follow string) (map[string]string, error) {
	var f any
	if follow != "" {
		f = follow
	}
	reply, err := r.call(map[string]any{"setup": map[string]any{"hosts": hosts, "follow": f}})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tokens map[string]string `json:"tokens"`
	}
	if err = json.Unmarshal(reply, &out); err != nil {
		return nil, err
	}
	return out.Tokens, nil
}

// labFaults are the lessons dimensions (M91): a slow or failing relay and APNs.
type labFaults struct {
	EventsDelayMs int `json:"eventsDelayMs,omitempty"`
	Events5xx     int `json:"events5xx,omitempty"`
	APNsDelayMs   int `json:"apnsDelayMs,omitempty"`
	APNsFail      int `json:"apnsFail,omitempty"`
}

func (r *labRelay) faults(f labFaults) error {
	_, err := r.call(map[string]any{"faults": f})
	return err
}

// queued is the relay's count of events not yet sent to APNs.
func (r *labRelay) queued() (int, error) {
	reply, err := r.call(map[string]any{"state": true})
	if err != nil {
		return 0, err
	}
	var s struct {
		Queued int `json:"queued"`
	}
	err = json.Unmarshal(reply, &s)
	return s.Queued, err
}

func (r *labRelay) snapshot() ([]labRelayEvent, []labAPNs, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]labRelayEvent{}, r.events...), append([]labAPNs{}, r.apns...), r.changed
}

func (r *labRelay) close() {
	if r.in != nil {
		r.in.Close()
	}
	if r.cmd != nil && r.cmd.Process != nil {
		select {
		case <-r.done:
		case <-time.After(3 * time.Second):
			r.cmd.Process.Kill()
		}
		r.cmd.Wait()
	}
}

// labRelayOrigin is the only host the Hook's code sends to; the lab answers it
// locally. Every other host is refused: the lab never reaches the network.
const labRelayOrigin = "notify.potafree.net"

// labTransport sends what the Hook addresses to the production relay to the
// local one instead, and refuses everything else. It never dials out.
type labTransport struct {
	port  int
	inner http.RoundTripper
}

func newLabTransport(port int) *labTransport {
	inner := &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxIdleConns: 0}
	return &labTransport{port: port, inner: inner}
}

func (t *labTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Hostname() != labRelayOrigin || t.port == 0 {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("lab: network refused (%s)", req.URL.Host)
	}
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = "http", fmt.Sprintf("127.0.0.1:%d", t.port)
	// The lanes are path prefixes on the one relay; the lab has one relay.
	for _, lane := range []string{"/production", "/testflight"} {
		if strings.HasPrefix(out.URL.Path, lane+"/") {
			out.URL.Path = strings.TrimPrefix(out.URL.Path, lane)
		}
	}
	out.Host = ""
	return t.inner.RoundTrip(out)
}
