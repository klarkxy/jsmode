package eval

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"testing"

	"github.com/klarkxy/doro/internal/llm"
	"github.com/klarkxy/doro/verify/evidence"
)

var observationFile = flag.String("eval-observation", "", "one manually curated, anonymous pair JSON file to check offline")

// Use the local schema compiler only. No client, credentials, user config,
// live evaluation toggle or session directory is involved. Never echo a
// submitted document or validation error that may contain its values.
func validPair(schema *llm.OutputSchema, data []byte) bool {
	if schema.ValidateJSON(string(data)) != nil {
		return false
	}
	// All free-form identifiers are at the top level. Arm strings are enums.
	var pair map[string]any
	if err := json.Unmarshal(data, &pair); err != nil {
		return false
	}
	for _, v := range pair {
		if label, ok := v.(string); ok && label != evidence.SanitizeString(label) {
			return false
		}
	}
	return true
}

func TestObservation(t *testing.T) {
	schema, err := llm.LoadOutputSchemaFile("observation.schema.json")
	check(t, err)
	if *observationFile != "" {
		f, err := os.Open(*observationFile)
		if err != nil {
			t.Fatal("cannot open the supplied pair file")
		}
		defer f.Close()
		const limit = 64 << 10
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil || len(data) > limit || !validPair(schema, data) {
			t.Fatal("invalid pair: check JSON schema, safe public labels and 64 KiB size limit")
		}
		t.Log("pair validated offline")
		return
	}

	// Exercise the contract with in-memory unit inputs only. A blank form
	// cannot be mistaken for an observation, and unknowns must stay null.
	blank, err := os.ReadFile("observation.template.json")
	check(t, err)
	if validPair(schema, blank) {
		t.Fatal("accepted blank form")
	}
	var pair map[string]any
	check(t, json.Unmarshal(blank, &pair))
	for _, k := range []string{"host", "doro", "server", "skill", "rules", "prompt", "tools", "permissions"} {
		pair[k] = "unit-test"
	}
	pair["layer"], pair["comparison"], pair["task"] = "host", "execution", "logs.first"
	pair["trial"], pair["order"], pair["install"], pair["description_limit_bytes"] = 1, "AB", "stdio-fresh", 2048
	for _, k := range []string{"a", "b"} {
		arm := pair[k].(map[string]any)
		for key, v := range arm {
			if v != nil {
				t.Fatalf("template %s.%s must be null", k, key)
			}
		}
		arm["result"] = "unverified"
	}
	expect := func(want bool) {
		t.Helper()
		data, err := json.Marshal(pair)
		check(t, err)
		if validPair(schema, data) != want {
			t.Fatalf("expected valid=%t", want)
		}
	}
	expect(true)
	a := pair["a"].(map[string]any)
	a["input_tokens"] = 0
	expect(false)
	a["input_tokens"] = nil
	pair["layer"] = "model"
	expect(false)
	pair["model"], pair["effort"] = "unit-test", "medium"
	expect(true)
	a["result"] = "ok"
	expect(false)
	a["answer_ok"], a["complete"], a["effects_ok"] = true, true, true
	a["rereads"] = 0
	expect(true)
	a["rereads"] = -1
	expect(false)
	a["rereads"] = nil
	a["transcript"] = "unexpected"
	expect(false)
	delete(a, "transcript")
	pair["model"] = "doro-synth-secret-redaction"
	expect(false)
}
