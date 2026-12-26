package mode_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/klarkxy/doro/mode"
)

func TestArgumentDiagnosticBudget(t *testing.T) {
	// The secret crosses both clipping boundaries and changes under quoting.
	secret := "private\"\\\n%s" + strings.Repeat("界", 180)
	redact := func(s string) string { return strings.ReplaceAll(s, secret, "***") }
	cause := errors.New("bad %s " + secret + strings.Repeat("读", 250))
	handlerErr := fmt.Errorf("%w: %w", mode.ErrInvalidArgument, cause)
	for _, tc := range []struct {
		name     string
		sync     bool
		validate bool
	}{
		{"validator", true, true},
		{"async validator", false, true},
		{"handler", true, false},
		{"async handler", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := mode.HostFuncOptions{Name: "op-" + secret + strings.Repeat("名", 150), Sync: tc.sync}
			if tc.validate {
				opts.ValidateArgs = func([]any) error { return cause }
			}
			fn := mode.NewHostFunc(opts, func(context.Context, []any) (any, error) {
				return nil, handlerErr
			})
			s, err := mode.New(mode.Options{Redact: redact})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			res, err := s.Submit(t.Context(), mode.Request{Code: "await inputs.fn()", Inputs: map[string]any{"fn": fn}})
			if !errors.Is(err, mode.ErrRuntime) || res.Error == nil {
				t.Fatal(err)
			}
			if !tc.validate && (!errors.Is(err, mode.ErrInvalidArgument) || !errors.Is(err, cause)) {
				t.Fatalf("lost handler cause: %v", err)
			}
			msg := res.Error.Message
			if len(msg) > 512 || !utf8.ValidString(msg) || strings.Contains(msg, "private") ||
				!strings.Contains(msg, "op-***") || !strings.Contains(msg, "bad %s ***读") ||
				!strings.HasSuffix(msg, "help() to inspect its arguments)") {
				t.Errorf("unsafe or incomplete diagnostic (%d bytes): %q", len(msg), msg)
			}
			// Egress redaction cannot repair a secret already split inside the VM.
			if catalogEval(t, s, `String(_error).includes("private") || String(_error).length > 512 ||
				typeof _error.value?.Unwrap === "function"`) != false {
				t.Error("live error was not scrubbed before clipping")
			}
		})
	}
}

func TestArgumentHintRequiresCatalogEntry(t *testing.T) {
	fn := mode.NewHostFunc(mode.HostFuncOptions{
		Name: "tools.run", MinArgs: 1, Detail: "takes a count",
	}, func(context.Context, []any) (any, error) { return nil, nil })
	// The module can still load when its exports don't fit in the catalog.
	for _, tc := range []string{"oversized module", "full catalog", "different function"} {
		t.Run(tc, func(t *testing.T) {
			reg := mode.NewStaticRegistry(nil)
			exports := map[string]any{"run": fn}
			code := `await require("tools").run()`
			if tc == "different function" {
				exports["run"] = mode.NewFunc("tools.run", func(context.Context, []any) (any, error) { return nil, nil })
				code = "await inputs.fn()"
			} else {
				many := make(map[string]any, 8192)
				for i := range 8192 {
					many[fmt.Sprintf("f%d", i)] = fn
				}
				if tc == "oversized module" {
					many["run"] = fn
					exports = many
				} else if err := reg.RegisterNative("earlier", many); err != nil {
					t.Fatal(err)
				}
			}
			if err := reg.RegisterNative("tools", exports); err != nil {
				t.Fatal(err)
			}
			s := catalogSession(t, reg)
			res, err := s.Submit(t.Context(), mode.Request{Code: code, Inputs: map[string]any{"fn": fn}})
			if !errors.Is(err, mode.ErrRuntime) || res.Error == nil ||
				strings.Contains(res.Error.Message, "function:tools:run") ||
				!strings.Contains(res.Error.Message, "pass the called function to help()") {
				t.Fatalf("expected function fallback: %v", err)
			}
			if tc != "different function" && catalogEval(t, s, `help(require("tools").run).includes("takes a count")`) != true {
				t.Fatal("direct function help missing")
			}
		})
	}
}

func TestArgumentDiagnosticLiteralHelpID(t *testing.T) {
	reg := mode.NewStaticRegistry(nil)
	fn := mode.NewHostFunc(mode.HostFuncOptions{
		Name: "tools.%s%d", MinArgs: 1, Detail: "takes a count",
	}, func(context.Context, []any) (any, error) {
		return nil, fmt.Errorf("%w: expected 100%% %s", mode.ErrInvalidArgument, strings.Repeat("值", 140))
	})
	if err := reg.RegisterNative("tools", map[string]any{"%s%d": fn}); err != nil {
		t.Fatal(err)
	}
	s := catalogSession(t, reg)
	for _, code := range []string{`await require("tools")["%s%d"]()`, `await require("tools")["%s%d"](0)`} {
		res, err := s.Submit(t.Context(), mode.Request{Code: code})
		const link = `help("function:tools:%s%d")`
		if !errors.Is(err, mode.ErrRuntime) || res.Error == nil || !strings.HasSuffix(res.Error.Message, link+")") ||
			len(res.Error.Message) > 512 || !utf8.ValidString(res.Error.Message) || strings.Contains(res.Error.Message, "%!") {
			t.Errorf("expected literal help link for %s: %v", code, err)
		}
		if catalogEval(t, s, link+`.includes("takes a count")`) != true {
			t.Fatal("help link did not resolve to function details")
		}
	}
}
