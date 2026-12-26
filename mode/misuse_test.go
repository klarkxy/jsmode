package mode_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/klarkxy/doro/mode"
)

type unlistedRegistry struct{ *mode.StaticRegistry }

func (unlistedRegistry) ListAvailable() []mode.ModuleInfo { return nil }

func TestMisuseHintsOnlySuggestVisibleCapabilities(t *testing.T) {
	reg := mode.NewStaticRegistry(nil)
	if err := reg.RegisterNative("fs", map[string]any{
		"read": mode.NewFunc("fs.read", func(context.Context, []any) (any, error) { return nil, nil }),
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code    string
		want    error
		modules mode.ModuleRegistry
	}{
		{`require("fs").readFileSync("private")`, mode.ErrCapabilityNotFound, nil},
		{`fs.readFileSync("private")`, mode.ErrRuntime, nil},
		{`require("node:fs")`, mode.ErrModuleNotFound, nil},
		{`require("private".repeat(5000))`, mode.ErrModuleNotFound, nil},
		{`require("/private/file")`, mode.ErrInvalidSpecifier, nil},
		{`require(null)`, mode.ErrRuntime, nil},
		{`import x from "private"`, mode.ErrSyntax, nil},
		{`await import("private")`, mode.ErrSyntax, nil},
		{`export default 123`, mode.ErrSyntax, nil},
		{`require("fs").readFileSync("private")`, mode.ErrRuntime, unlistedRegistry{reg}},
		{`require("fs"); require("node:fs")`, mode.ErrCapabilityNotFound, unlistedRegistry{reg}},
	} {
		res, err := mode.Run(t.Context(), mode.Options{Modules: tc.modules}, mode.Request{Code: tc.code})
		if !errors.Is(err, tc.want) || res.Error == nil {
			t.Fatalf("%s: %+v, %v", tc.code, res, err)
		}
		msg := res.Error.Message
		if !strings.Contains(msg, `help.search("")`) || !strings.Contains(msg, "require.available()") ||
			strings.Contains(msg, "private") || strings.Contains(msg, "fs.read") || strings.Contains(msg, `require("fs")`) || len(msg) > 512 {
			t.Errorf("%s: %q", tc.code, msg)
		}
		if tc.want == mode.ErrSyntax && (res.Status != mode.StatusSyntaxError || !strings.Contains(msg, "CommonJS")) {
			t.Errorf("%s: %+v", tc.code, res.Error)
		}
	}
}
