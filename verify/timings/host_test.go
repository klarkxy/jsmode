package timings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic receipts exercise the importer; no external host is invoked.
func checkPlan(t *testing.T, r *Report) {
	t.Helper()
	var b bytes.Buffer
	dir := filepath.Join(t.TempDir(), "host")
	if err := PrepareHost(dir, 1, 3, &b); err != nil {
		t.Fatal(err)
	}
	if err := PrepareHost(dir, 1, 3, &b); err == nil {
		t.Fatal("overwrote existing directory")
	}
	d := json.NewDecoder(&b)
	host := hostRun{Host: "test", Version: "1", OS: "test", Arch: "test", DoroVersion: "test", Rows: 3}
	elapsed := int64(100)
	for _, s := range r.Samples {
		if s.Profile {
			continue
		}
		for _, m := range s.Calls {
			var plan plannedCall
			if err := d.Decode(&plan); err != nil {
				t.Fatal(err)
			}
			if plan.Task != s.Task || plan.Phase != s.Phase || plan.ID != m.ID || plan.Arguments.Inputs["timing_id"] != m.ID {
				t.Fatalf("unexpected host plan entry for %s", m.ID)
			}
			host.Calls = append(host.Calls, hostCall{ID: m.ID, Session: "private-" + m.sessionID, Status: m.Status,
				Generation: m.Generation, TurnSeq: m.TurnSeq, Elapsed: &elapsed, Result: m.expected})
		}
	}
	if d.Decode(new(any)) != io.EOF {
		t.Fatal("extra plan entries")
	}
	// A partial set of wake beats must not become a completed sample.
	last := host.Calls[len(host.Calls)-1]
	host.Calls = host.Calls[:len(host.Calls)-1]
	partial, err := json.Marshal(host)
	if err != nil || r.CompareHost(bytes.NewReader(partial)) == nil {
		t.Fatal("accepted incomplete wake")
	}
	host.Calls = append(host.Calls, last)
	host.Calls[len(host.Calls)-1].Wait = &elapsed
	data, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.CompareHost(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if r.Summary["host/four_calls/wake"]["rpc_elapsed_us"].P50 != 500 {
		t.Fatal("omitted wake or small calls")
	}
	if _, ok := r.Summary["host/batch/wake"]["host_wait_us"]; ok {
		t.Fatal("invented host wait")
	}
	out, err := json.Marshal(r)
	if err != nil || bytes.Contains(out, []byte("private-")) || bytes.Contains(out, []byte("small.json")) ||
		bytes.Contains(out, []byte(`"result":`)) || bytes.Contains(out, []byte(`"code":`)) {
		t.Fatal("leaked raw data")
	}
}

// Fail after a complete JSONL line, when the entire fixture already exists.
type interruptedPlan struct{ bytes.Buffer }

func (w *interruptedPlan) Write(p []byte) (int, error) {
	if w.Len() != 0 {
		return 0, io.ErrClosedPipe
	}
	return w.Buffer.Write(p)
}

func TestPrepareHostRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fixture")
	var dst interruptedPlan
	if err := PrepareHost(dir, 1, 1, &dst); !errors.Is(err, io.ErrClosedPipe) || dst.Len() == 0 {
		t.Fatalf("expected interrupted plan, got %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed preparation left its directory: %v", err)
	}
	if err := PrepareHost(dir, 1, 1, io.Discard); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if err := PrepareHost(dir, 1, 2, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing directory error, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "work", "1.jsonl")); err != nil || string(data) != "{\"n\":1}\n" {
		t.Fatalf("existing fixture changed: %q, %v", data, err)
	}
}

const validHostJSON = `{"host":"test","version":"1","os":"test","arch":"test","doro_version":"test","rows_per_shard":1,
	"calls":[{"id":"test","elapsed_us":90,"host_wait_us":5,"session_id":"private","vm_generation":1,"turn_seq":1,"status":"completed","result":0}]}`

func hostTestReport() *Report {
	zero := 0
	m := &Call{ID: "test", Status: "completed", Generation: 1, TurnSeq: 1, expected: &zero, sessionID: "local"}
	return &Report{Environment: map[string]any{"rows_per_shard": 1}, Summary: map[string]map[string]distribution{},
		Samples: []Sample{{Task: "noop", Phase: "cold", Calls: []*Call{m}}, {Task: "noop", Phase: "reuse", Calls: []*Call{{ID: "other"}}}}}
}

func TestHostDuplicateFields(t *testing.T) {
	for _, tc := range []struct{ name, field, replacement string }{
		{"replaced calls", `"calls":`, `"calls":[{"id":"private"}],"calls":`},
		{"folded calls", `"calls":`, `"CALLS":[],"calls":`},
		{"escaped calls", `"calls":`, `"call\u0073":[],"calls":`},
		{"repeated label", `"host":"test"`, `"host":"test","host":"test"`},
		{"negative overwritten", `"elapsed_us":90`, `"elapsed_us":-1,"elapsed_us":90`},
		{"folded receipt", `"elapsed_us":90`, `"ELAPSED_US":-1,"elapsed_us":90`},
		{"unicode fold", `"elapsed_us":90`, `"elap\u017fed_us":-1,"elapsed_us":90`},
		{"null overwrite", `"result":0`, `"sent_bytes":-1,"sent_bytes":null,"result":0`},
		{"duplicate identity", `"id":"test"`, `"id":"private","id":"test"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := hostTestReport()
			src := strings.Replace(validHostJSON, tc.field, tc.replacement, 1)
			err := r.CompareHost(strings.NewReader(src))
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("expected redacted rejection, got %v", err)
			}
			if r.Host != nil || len(r.Summary) != 0 {
				t.Fatal("published an invalid report")
			}
		})
	}
	// A single alternate spelling was already accepted by encoding/json.
	src := strings.NewReplacer(`"calls"`, `"CALLS"`, `"elapsed_us"`, `"elapsed_\u0055s"`).Replace(validHostJSON)
	if err := hostTestReport().CompareHost(strings.NewReader(src)); err != nil {
		t.Fatal(err)
	}
}

func TestHostJSONFraming(t *testing.T) {
	for _, src := range []string{
		"", validHostJSON[:len(validHostJSON)-1], validHostJSON + " null", validHostJSON + " private",
		strings.Replace(validHostJSON, `"calls":`, `"private":1,"calls":`, 1),
	} {
		if err := hostTestReport().CompareHost(strings.NewReader(src)); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected redacted rejection, got %v", err)
		}
	}
	if err := hostTestReport().CompareHost(strings.NewReader(validHostJSON + "\r\n")); err != nil {
		t.Fatal(err)
	}
}

func TestHostHandlerBudget(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		valid        bool
	}{
		{"combined exceeds", `"handler_ms":1,"lookup_us":1200,"active_us":800`, false},
		{"truncated", `"handler_ms":1,"lookup_us":1200,"active_us":799`, true},
		{"sub millisecond", `"handler_ms":0,"lookup_us":999,"active_us":0`, true},
		{"lookup only", `"handler_ms":0,"lookup_us":1000`, false},
		{"active only", `"handler_ms":1,"active_us":1999`, true},
		{"active exceeds", `"handler_ms":1,"active_us":2000`, false},
		{"missing handler", `"lookup_us":1000,"active_us":1000`, true},
		{"negative phase", `"handler_ms":1,"lookup_us":-1,"active_us":1000`, false},
		{"negative handler", `"handler_ms":-1`, false},
		{"large sum", `"handler_ms":18446744073709550,"lookup_us":9223372036854775807,"active_us":9223372036854775807`, false},
		{"large valid", `"handler_ms":18446744073709551,"lookup_us":9223372036854775807,"active_us":9223372036854775807`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(validHostJSON, `"result":0`, tc.fields+`,"result":0`, 1)
			if err := hostTestReport().CompareHost(strings.NewReader(src)); (err == nil) != tc.valid {
				t.Fatalf("want valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

func TestHostValidation(t *testing.T) {
	r := hostTestReport()
	for _, pair := range [][2]string{
		{`"result":0`, `"result":1`}, {`"vm_generation":1`, `"vm_generation":2`},
		{`"turn_seq":1`, `"turn_seq":2`}, {`"elapsed_us":90`, `"elapsed_us":null`},
		{`"host_wait_us":5`, `"host_wait_us":91`}, {`"host_wait_us":5`, `"handler_ms":1,"lookup_us":2000`},
		{`"host_wait_us":5`, `"sent_bytes":-1`}, {`"host_wait_us":5`, `"code":"private"`},
		{`"rows_per_shard":1`, `"rows_per_shard":2`}, {`"id":"test"`, `"id":"unknown"`},
		{`"version":"1"`, `"version":"/private"`}, {`}]}`, `},{"id":"test","elapsed_us":1}]}`},
	} {
		if err := r.CompareHost(strings.NewReader(strings.Replace(validHostJSON, pair[0], pair[1], 1))); err == nil {
			t.Fatalf("accepted %s", pair[1])
		}
	}
	if err := r.CompareHost(strings.NewReader(validHostJSON)); err != nil {
		t.Fatal(err)
	}
	if len(r.Summary) != 2 || r.Summary["host/noop/cold"]["host_wait_us"].P50 != 5 || r.Summary["matched_stdio/noop/cold"]["rpc_calls"].N != 1 {
		t.Fatalf("wrong paired subset: %v", r.Summary)
	}
}
