package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPPreviewRedactsWholeKeys(t *testing.T) {
	const budget = 64
	const key = "fixture-sensitive-field"
	srv, err := New(Config{
		TrustMode: true, DisableArchive: true, MaxResultBytes: budget,
		Redact: func(s string) string {
			if s == key {
				return strings.Repeat("MASK", budget)
			}
			return s
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, code := range []string{
		`({"fixture-sensitive-field": 1})`,               // only the redacted key exceeds the limit
		`[{"fixture-sensitive-field": "x".repeat(200)}]`, // conversion stops before a full snapshot
		`({"fixture-sensitive-field": undefined})`,       // non-JSON formatter
	} {
		_, out, err := srv.handleRunCode(t.Context(), nil, RunCodeInput{Session: "fields", Code: code})
		if err != nil || !out.HasResult || !out.Preview || !out.Truncated {
			t.Fatalf("code=%s: %+v (%v)", code, out, err)
		}
		wire, err := json.Marshal(out)
		if err != nil || strings.Contains(string(wire), "fixture-sensitive") || !strings.Contains(string(wire), "MASK") {
			t.Fatalf("unmasked field: %s (%v)", wire, err)
		}
		if data, err := json.Marshal(out.Result); err != nil || len(data) > budget {
			t.Fatalf("result bytes=%d err=%v", len(data), err)
		}
	}
	_, out, err := srv.handleRunCode(t.Context(), nil, RunCodeInput{Session: "fields", Code: `_1["fixture-sensitive-field"]`})
	if err != nil || out.Result != int64(1) {
		t.Fatalf("live object changed: %+v (%v)", out, err)
	}
}
