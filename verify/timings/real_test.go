package timings

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/klarkxy/doro/internal/mcpserver"
)

func TestRealStdio(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the offline doro executable")
	}
	bin := filepath.Join(t.TempDir(), "doro.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags", "debug", "-o", bin, ".")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}

	ambient := filepath.Join(t.TempDir(), "ambient.jsonl")
	t.Setenv("DORO_DEBUG_LOG", ambient)
	for _, profile := range []bool{false, true} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "work"), 0700); err != nil {
			t.Fatal(err)
		}
		var m *Call
		err := withServer(t.Context(), bin, dir, profile, func(c *client) error {
			var err error
			m, _, err = c.call("smoke", mcpserver.RunCodeInput{Session: "s", Code: "42"}, nil)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if m.Status != "completed" || (m.Debug != nil) != profile {
			t.Fatalf("wrong receipt: %+v", m)
		}
		for _, path := range []string{ambient, filepath.Join(dir, "debug.jsonl")} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("unexpected raw log")
			}
		}
	}
}
