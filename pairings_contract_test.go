package main

// The pairings contract (testdata/schema/pairings-v1.schema.json) and its
// fixtures (testdata/pairings/), which the App's contract test reads. The
// outputs are what this Hook prints; -update-pairings rewrites them.
import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

var updatePairings = flag.Bool("update-pairings", false, "rewrite testdata/pairings output fixtures")

// pairingsFixtures: fixture file -> the schema $def it must satisfy.
var pairingsFixtures = map[string]string{
	"pair-input.json":               "pairInput",
	"pair-update-input.json":        "pairInput",
	"pair-update-output.json":       "pairUpdateOutput",
	"pairing-status-input.json":     "pairingStatusInput",
	"pairing-status-output.json":    "pairingStatusOutput",
	"pairings-stdin-input.json":     "pairingsInput",
	"pairings-stdin-output.json":    "pairingsOutput",
	"pairings-json-output.json":     "pairingsJsonOutput",
	"retire-profile-output.json":    "retireProfileOutput",
	"retire-unknown-output.json":    "error",
	"pairing-status-untagged.json":  "pairingStatusOutput",
	"pair-update-other-output.json": "pairUpdateOutput",
}

func pairingsSchema(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "schema", "pairings-v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// schemaCheck validates v against the subset of JSON Schema the contract
// uses ($ref, type, required, properties, additionalProperties:false, items,
// enum, const, pattern, oneOf).
func schemaCheck(root, s map[string]any, v any, at string) []string {
	if ref, ok := s["$ref"].(string); ok {
		def := root["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")]
		if def == nil {
			return []string{at + ": unknown $ref " + ref}
		}
		return schemaCheck(root, def.(map[string]any), v, at)
	}
	var out []string
	if one, ok := s["oneOf"].([]any); ok {
		n := 0
		for _, alt := range one {
			if len(schemaCheck(root, alt.(map[string]any), v, at)) == 0 {
				n++
			}
		}
		if n != 1 {
			out = append(out, fmt.Sprintf("%s: %d oneOf alternatives match %v", at, n, v))
		}
	}
	if c, ok := s["const"]; ok && !reflect.DeepEqual(c, v) {
		out = append(out, fmt.Sprintf("%s: %v is not %v", at, v, c))
	}
	if e, ok := s["enum"].([]any); ok {
		found := false
		for _, x := range e {
			found = found || reflect.DeepEqual(x, v)
		}
		if !found {
			out = append(out, fmt.Sprintf("%s: %v not in %v", at, v, e))
		}
	}
	if typ, ok := s["type"].(string); ok {
		good := false
		switch typ {
		case "object":
			_, good = v.(map[string]any)
		case "array":
			_, good = v.([]any)
		case "string":
			_, good = v.(string)
		case "boolean":
			_, good = v.(bool)
		case "null":
			good = v == nil
		case "integer":
			f, isNum := v.(float64)
			good = isNum && f == float64(int64(f))
		}
		if !good {
			return append(out, fmt.Sprintf("%s: %v is not %s", at, v, typ))
		}
	}
	if p, ok := s["pattern"].(string); ok {
		if str, _ := v.(string); !regexp.MustCompile(p).MatchString(str) {
			out = append(out, fmt.Sprintf("%s: %q does not match %s", at, str, p))
		}
	}
	if obj, ok := v.(map[string]any); ok {
		props, _ := s["properties"].(map[string]any)
		for _, r := range asList(s["required"]) {
			if _, ok := obj[r.(string)]; !ok {
				out = append(out, at+": missing "+r.(string))
			}
		}
		for k, x := range obj {
			p, known := props[k]
			if !known {
				if s["additionalProperties"] == false {
					out = append(out, at+": unexpected "+k)
				}
				continue
			}
			out = append(out, schemaCheck(root, p.(map[string]any), x, at+"."+k)...)
		}
	}
	if arr, ok := v.([]any); ok {
		if items, ok := s["items"].(map[string]any); ok {
			for i, x := range arr {
				out = append(out, schemaCheck(root, items, x, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	return out
}

func asList(v any) []any { l, _ := v.([]any); return l }

// pairingsOutputs runs the Hook for each output fixture.
func pairingsOutputs(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "pairings", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	// The daemon: an in-place update tags an old pairing; pairing-status then
	// says it is this phone; another phone's update is told false.
	client, _, manager := pairingDaemon(t)
	if err := manager.Pair("phone", "sandbox", "host", strings.Repeat("b", 43)); err != nil {
		t.Fatal(err)
	}
	status, body := pairingPost(t, client, read("pair-update-input.json"))
	if status != 200 {
		t.Fatal(status, body)
	}
	out["pair-update-output.json"] = []byte(body + "\n")
	status, body = pairingPost(t, client, `{"profile":"phone","lane":"sandbox","hostId":"host","phone":"`+tagQ+`"}`)
	if status != 200 {
		t.Fatal(status, body)
	}
	out["pair-update-other-output.json"] = []byte(body + "\n")
	s := pairingStatusWith(t, client, read("pairing-status-input.json"))
	raw, _ := json.Marshal(s)
	out["pairing-status-output.json"] = append(raw, '\n')
	if err := manager.Pair("old", "sandbox", "host", strings.Repeat("b", 43)); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(pairingStatus(t, client, "old"))
	out["pairing-status-untagged.json"] = append(raw, '\n')

	// The CLI forms, on four pairings (A, B of phone P, C untagged, D of Q).
	_, creds, q, send, _ := pairingsWorld(t)
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	queueFor(t, q, at, 0, "B")
	drainAt(t, q, send, at)
	var b bytes.Buffer
	if err := pairingsCLI(creds, q, []string{"--json", "--phone", tagP}, &b); err != nil {
		t.Fatal(err)
	}
	out["pairings-json-output.json"] = append([]byte{}, b.Bytes()...)
	b.Reset()
	if err := pairingsStdin(creds, q, strings.NewReader(read("pairings-stdin-input.json")), &b); err != nil {
		t.Fatal(b.String(), err)
	}
	out["pairings-stdin-output.json"] = append([]byte{}, b.Bytes()...)
	b.Reset()
	if err := pairingsCLI(creds, q, []string{"--retire-profile", "C"}, &b); err != nil {
		t.Fatal(err)
	}
	out["retire-profile-output.json"] = append([]byte{}, b.Bytes()...)
	b.Reset()
	pairingsCLI(creds, q, []string{"--retire-profile", "C"}, &b)
	out["retire-unknown-output.json"] = append([]byte{}, b.Bytes()...)
	return out
}

func TestPairingsContractFixtures(t *testing.T) {
	root := pairingsSchema(t)
	outputs := pairingsOutputs(t)
	for name, def := range pairingsFixtures {
		path := filepath.Join("testdata", "pairings", name)
		if got, ok := outputs[name]; ok {
			if *updatePairings {
				if err := os.WriteFile(path, got, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if want, _ := os.ReadFile(path); !bytes.Equal(want, got) {
				t.Errorf("%s drifted (go test -run TestPairingsContractFixtures -update-pairings):\nwant %s\ngot  %s", name, want, got)
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err = json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, e := range schemaCheck(root, map[string]any{"$ref": "#/$defs/" + def}, v, name) {
			t.Error(e)
		}
	}
	// Nothing secret in any fixture: tokens, host ids, host hashes, tags.
	entries, _ := os.ReadDir(filepath.Join("testdata", "pairings"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-input.json") {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join("testdata", "pairings", e.Name()))
		for _, secret := range []string{tagP, tagQ, "hostToken", "hostId", genToken(0), strings.Repeat("a", 43)} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Errorf("%s carries %s", e.Name(), secret)
			}
		}
		if _, listed := pairingsFixtures[e.Name()]; !listed {
			t.Errorf("%s is not checked against the schema", e.Name())
		}
	}
}

// The schema check itself rejects what the contract forbids.
func TestPairingsSchemaCheckRejects(t *testing.T) {
	root := pairingsSchema(t)
	for def, bad := range map[string]string{
		"pairing":             `{"profile":"A","lane":"sandbox","private":false,"created":"2026-10-01T08:00:00Z","last":null,"thisPhone":"yes"}`,
		"pairingsOutput":      `{"pairings":[],"retired":[],"hostId":"x"}`,
		"pairInput":           `{"profile":"A","lane":"sandbox","hostId":"h","phone":"ABC"}`,
		"pairingStatusOutput": `{"paired":true,"e2eSupported":true}`,
	} {
		var v any
		json.Unmarshal([]byte(bad), &v)
		if len(schemaCheck(root, map[string]any{"$ref": "#/$defs/" + def}, v, def)) == 0 {
			t.Errorf("%s accepted %s", def, bad)
		}
	}
}
