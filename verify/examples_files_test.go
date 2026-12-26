package verify

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamplesAnalysis(t *testing.T) {
	ws := newExampleWorkspace(t, "analysis")
	scratch := t.TempDir()
	generate := []string{"--preset", "coding", "--workdir", scratch, "--confine-workdir", "examples/analysis/generate.js"}
	summarize := []string{"--preset", "readonly", "--workdir", scratch, "--confine-workdir", "examples/analysis/summarize.js"}
	ws.check(t, `{"generated":2}`, generate...)
	ws.check(t, `{"directories":2,"files":3,"jsonl":2,"requests":5,"failures":2}`, summarize...)

	log := filepath.Join(scratch, "logs", "api", "requests.jsonl")
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(log, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise another dataset, including an empty line and no final newline.
	write("{\"status\":504}\r\n\r\n{\"status\":400}")
	ws.reject(t, 1, "logs already exists", generate...)
	ws.check(t, `{"directories":2,"files":3,"jsonl":2,"requests":4,"failures":2}`, summarize...)

	write("{\"status\":200}\n{")
	ws.reject(t, 1, "requests.jsonl:2 invalid JSON", summarize...)
	write(`{"status":"500"}`)
	ws.reject(t, 1, "requests.jsonl:1 invalid HTTP status", summarize...)
	write(strings.Repeat("{\"status\":200}\n", 600))
	ws.reject(t, 1, "incomplete read", summarize...)

	// An incomplete directory listing must never produce a plausible total.
	for i := range 96 {
		path := filepath.Join(scratch, "logs", fmt.Sprintf("note-%d.txt", i))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ws.reject(t, 1, "too many entries", summarize...)
}

func TestExamplesBatch(t *testing.T) {
	ws := newExampleWorkspace(t, "basic", "automation")
	const script = "examples/automation/batch.js"
	args := []string{"--preset", "coding", "--workdir", ".", "--confine-workdir", "--inputs", "@examples/basic/timings.json", script}
	ws.reject(t, 1, "pass the path to doro", args...)
	ws.check(t, `[{"limit":15,"count":3},{"limit":"typo","exit":1},{"limit":30,"count":2}]`, append(args, ws.bin)...)
}
