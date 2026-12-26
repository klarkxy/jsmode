package verify

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klarkxy/doro/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Execute the published examples verbatim, including on CRLF checkouts.
func integrationExample(t *testing.T, file, info string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(verifyRepoRoot(t), "integrations", file))
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := "```" + info + "\n"
	_, rest, found := strings.Cut(doc, start)
	code, _, closed := strings.Cut(rest, "\n```")
	if !found || !closed || strings.Count(doc, start) != 1 {
		t.Fatalf("expected a single fenced %q example in %s", info, file)
	}
	return code
}

func TestDoroModeInstallTemplates(t *testing.T) {
	bin := buildSharedDoroBinary(t)
	examples := strings.Split(integrationExample(t, "MIGRATION.md", "jsonl"), "\n")
	if len(examples) != 2 {
		t.Fatalf("expected two run_code calls, got %d", len(examples))
	}
	for _, tc := range []struct{ file, key string }{
		{".mcp.json", "doro"},
		{"doro-plugin/mcp.json", "mode"},
		{"doro-plugin/mcp_config.json", "mode"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(verifyRepoRoot(t), "integrations", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				MCPServers map[string]struct {
					Command string
					Args    []string
				}
			}
			if err := json.Unmarshal(raw, &config); err != nil {
				t.Fatal(err)
			}
			srv := config.MCPServers[tc.key]
			if len(config.MCPServers) != 1 || srv.Command != "doro" {
				t.Fatalf("expected one doro server under %q, got %+v", tc.key, config)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			// Substitute only the locally built executable. Use the shipped flags.
			p := startRealMCPSubprocess(t, ctx, bin, isolatedEnv(t), t.TempDir(), srv.Args...)
			list, err := p.session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(list.Tools) != 1 || list.Tools[0].Name != "run_code" {
				t.Fatalf("expected exactly one run_code tool, got %+v", list.Tools)
			}

			var turns [2]mcpserver.RunCodeOutput
			for i, line := range examples {
				var args map[string]any
				if err := json.Unmarshal([]byte(line), &args); err != nil {
					t.Fatal(err)
				}
				res, err := p.session.CallTool(ctx, &mcp.CallToolParams{Name: "run_code", Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				out := decodeMCPOutput(t, res)
				if res.IsError || out.Status != "completed" || out.TurnSeq != int64(i+1) {
					t.Fatalf("call %d: %+v", i+1, out)
				}
				turns[i] = out
			}
			a, b := turns[0], turns[1]
			if a.HasResult || !b.HasResult || b.Result != float64(43) ||
				a.Session == "" || a.Session != b.Session || a.SessionID == "" || a.SessionID != b.SessionID ||
				a.VMGeneration != 1 || b.VMGeneration != a.VMGeneration {
				t.Fatalf("expected declaration then 43 in one named window, got %+v", turns)
			}
			if err := p.CloseGracefully(5 * time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}
