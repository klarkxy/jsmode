package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klarkxy/doro/internal/llm"
	"github.com/klarkxy/doro/internal/preset"
	"github.com/klarkxy/doro/mode"
)

func TestDoctorCapabilitiesOffline(t *testing.T) {
	app, out, stderr := doctorFixture(t)
	app.LLMClient = llm.ClientFunc(func(context.Context, llm.Request, func(llm.Event) error) (llm.Response, error) {
		t.Fatal("unexpected model request")
		return llm.Response{}, nil
	})
	if err := app.Presets.Register(preset.FuncPreset{
		PresetName: "private-custom",
		ApplyFunc: func(context.Context, preset.ApplyOptions, *mode.StaticRegistry) error {
			t.Fatal("unexpected preset application")
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(exe))
	marker := filepath.Join(app.WorkDir, "private-marker")
	t.Setenv("DOCTOR_TEST_MARKER", marker)

	modules := filepath.Join(app.WorkDir, "private-modules")
	if err := os.Mkdir(modules, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		path := filepath.Join(modules, fmt.Sprintf("private-%02d.js", i))
		if err := os.WriteFile(path, []byte(`throw new Error("private-script")`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(modules, ".hidden.js"), []byte("invalid JS"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := MCPConfigFile{
		Presets: []string{"readonly", "private-custom"}, ModulesDir: "private-modules",
		MCPServers: []string{
			"private-stdio=stdio:" + filepath.Base(exe) + " doctor-downstream",
			"private-http=http://127.0.0.1:1/private?key=private-query",
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(app.WorkDir, "private.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	app.Getenv = mapEnv(map[string]string{
		"HOME": app.WorkDir, "DORO_API_KEY": "private-key",
		"DORO_MODEL": "private-model", "DORO_BASE_URL": "http://127.0.0.1:1/private-model",
	})
	if code := app.Run([]string{"doctor", "--mcp-config", path}); code != 0 {
		t.Fatalf("unexpected exit %d", code)
	}
	if stderr.Len() != 0 || strings.Contains(out.String(), "private") || strings.Contains(out.String(), app.WorkDir) {
		t.Fatal("sensitive name, key, URL or path in report")
	}
	requireDoctorOutput(t, out.String(), "PASS  capabilities", "presets=2, downstream=2, local modules=10",
		"SKIP  preset names", "15 names visible", "8 of 10", "2 omitted", "SKIP  live capabilities", "PASS  mcp reuse")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a downstream command was launched")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
		t.Fatal("MCP configuration changed")
	}
}

func TestDoctorCapabilityConflictsAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		local  string
		exit   int
		expect string
	}{
		{"empty", nil, "", 0, "No optional MCP capabilities registered"},
		{"unknown", []string{"--preset", "private-unknown"}, "", 1, "Unregistered preset"},
		{"conflict", []string{"--preset", "coding,readonly"}, "", 1, "Conflicting presets"},
		{"reserved", nil, "session.js", 1, "Local module name conflict"},
		{"native", []string{"--preset", "readonly"}, "fs.js", 1, "Local module name conflict"},
		{"package", []string{"--preset", "coding"}, "process.js", 1, "Local module name conflict"},
		{"bridge", []string{"--mcp-server", "a=stdio:private"}, "mcp.js", 1, "Local module name conflict"},
		{"duplicate", []string{"--mcp-server", "a=stdio:private", "--mcp-server", "a=stdio:private"}, "", 1, "unique name"},
		{"restricted", []string{"--trust-mode=false", "--preset", "coding"}, "", 0, "0 visible, 5 restricted"},
		{"invalid", []string{"--mcp-server", "private=http://user:private@localhost"}, "", 2, "invalid arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, out, stderr := doctorFixture(t)
			args := append([]string{"doctor"}, tc.args...)
			if tc.local != "" {
				if err := os.WriteFile(filepath.Join(app.WorkDir, tc.local), []byte("private"), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--modules-dir", app.WorkDir)
			}
			if code := app.Run(args); code != tc.exit {
				t.Fatalf("exit %d, want %d", code, tc.exit)
			}
			report := out.String() + stderr.String()
			if strings.Contains(report, "private") || strings.Contains(report, app.WorkDir) {
				t.Fatal("private declaration in diagnostics")
			}
			requireDoctorOutput(t, report, tc.expect)
		})
	}
}
