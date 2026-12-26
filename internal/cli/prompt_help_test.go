package cli

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klarkxy/doro/internal/llm"
)

func TestPromptHelpAndLiteralForms(t *testing.T) {
	for _, tc := range []struct {
		args               []string
		stdin, wantMessage string
	}{
		{[]string{"-p", "--help"}, "", ""},
		{[]string{"--prompt", "-h"}, "", ""},
		{[]string{"--json", "--prompt", "--help"}, "", ""},
		{[]string{"--config", "missing.json", "-p", "-h"}, "", ""},
		{[]string{"--model", "test", "-p", "--help", "--no-setup"}, "", ""},
		{[]string{"-p=--help"}, "", "--help"},
		{[]string{"--prompt=-h"}, "", "-h"},
		{[]string{"-p", "-"}, "--help", "--help"},
		{[]string{"-p", "--help is a literal prompt"}, "", "--help is a literal prompt"},
		{[]string{"-p", "--help", "--prompt=--help"}, "", "--help"},
		{[]string{"-p=-h", "--prompt", "-h"}, "", ""},
		{[]string{"-p", "--help", "--system-prompt", "-p=--help"}, "", ""},
		{[]string{"--prompt=-h", "--system-prompt", "-p"}, "", "-h"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var calls atomic.Int32
			app, out, errOut := newTestApp(tc.stdin, emptyEnv)
			app.WorkDir = t.TempDir()
			app.LLMClient = llm.NewMockClient(func(_ context.Context, req llm.Request, emit func(llm.Event) error) (llm.Response, error) {
				calls.Add(1)
				msg := req.Messages[len(req.Messages)-1].TextContent()
				if tc.wantMessage != "" && msg != tc.wantMessage {
					t.Errorf("message = %q, want %q", msg, tc.wantMessage)
				}
				_ = emit(llm.Event{Type: llm.EventTextDelta, Text: "mock reply"})
				return llm.Response{Model: "m1", Content: "mock reply", StopReason: llm.StopReasonEndTurn}, nil
			})
			exit := app.Run(tc.args)
			if tc.wantMessage == "" {
				if calls.Load() != 0 || exit != ExitOK || !strings.Contains(out.String(), "Usage:") || errOut.Len() != 0 {
					t.Fatalf("help: calls=%d exit=%d stderr=%q", calls.Load(), exit, errOut)
				}
			} else if calls.Load() != 1 || exit != ExitOK || strings.TrimSpace(out.String()) != "mock reply" {
				t.Fatalf("literal: calls=%d exit=%d stderr=%q", calls.Load(), exit, errOut)
			}
		})
	}
}
