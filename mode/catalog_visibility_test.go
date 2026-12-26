package mode_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/klarkxy/doro/mode"
)

type unorderedCatalog struct {
	*mode.StaticRegistry
	infos []mode.ModuleInfo
}

func (r unorderedCatalog) ListAvailable() []mode.ModuleInfo { return r.infos }

func TestCatalogNormalizesAnOwnedCopyOfPublicMetadata(t *testing.T) {
	r := mode.NewStaticRegistry(nil)
	calls := 0
	if err := r.RegisterModule(mode.NativeModule{Name: "alpha", Description: "private", Discover: func() []mode.Operation { calls++; return nil }}); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterNative("zulu", nil); err != nil {
		t.Fatal(err)
	}
	infos := []mode.ModuleInfo{
		{Name: "zulu", Kind: "native"},
		{Name: "alpha", Kind: "package"},
		{Name: "alpha", Kind: "native", Description: "second"},
		{Name: "alpha", Kind: "native", Description: "first"},
	}
	for range 2 {
		original := slices.Clone(infos)
		s := catalogSession(t, unorderedCatalog{r, infos})
		calls = 0
		if got := catalogEval(t, s, `help.search("module:alpha:alpha").matches[0].summary`); got != "first" || calls != 1 {
			t.Fatalf("summary=%v, Discover called %d times", got, calls)
		}
		if !slices.Equal(infos, original) {
			t.Fatal("caller-owned list changed")
		}
		slices.Reverse(infos)
	}
}

type catalogWrapper struct {
	*mode.StaticRegistry
	loads int
}

func (w *catalogWrapper) LoadSource(path string) ([]byte, error) {
	w.loads++
	return w.StaticRegistry.LoadSource(path)
}

func TestCatalogPackageShadowingUsesTopLevelResolution(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		r := mode.NewStaticRegistry(nil)
		if err := r.RegisterPackage("book", map[string]string{"index.js": "exports.source = 'package'"}); err != nil {
			t.Fatal(err)
		}
		w := &catalogWrapper{StaticRegistry: r}
		var reg mode.ModuleRegistry = r
		if wrapped {
			reg = w
		}
		cold, loaded := catalogSession(t, reg), catalogSession(t, reg)
		const pkg = `help.search("package:book:book").total === 1 && help("package:book:book").includes("require(")`
		if catalogEval(t, cold, pkg) != true || catalogEval(t, loaded, `require("book").source`) != "package" {
			t.Fatal("missing package before shadowing")
		}
		before := w.loads
		if err := r.RegisterNative("book", map[string]any{"source": "native"}); err != nil {
			t.Fatal(err)
		}
		if catalogEval(t, cold, `help.search("package:book:book").total === 0 && !help("package:book:book").includes("require(")`) != true {
			t.Errorf("wrapped=%t: stale package still advertised", wrapped)
		}
		// Only a direct StaticRegistry advertises new native registrations.
		if got := catalogEval(t, cold, `help.search("module:book:book").total === 1`); got != !wrapped {
			t.Errorf("wrapped=%t: native visibility %v", wrapped, got)
		}
		if catalogEval(t, loaded, pkg) != true || catalogEval(t, loaded, `help.search("module:book:book").total`) != int64(0) {
			t.Errorf("wrapped=%t: existing package resolution lost", wrapped)
		}
		if before != w.loads {
			t.Fatal("search read package sources")
		}
		if catalogEval(t, loaded, `require("book").source`) != "package" || catalogEval(t, cold, `require("book").source`) != "native" {
			t.Fatal("require cache changed")
		}
	}
}

func TestCatalogTracksLoadedRegistrationAndLiveDiscovery(t *testing.T) {
	r := mode.NewStaticRegistry(nil)
	register := func(version string, operation *string) {
		t.Helper()
		fn := mode.NewSyncFunc(version, func(context.Context, []any) (any, error) { return version, nil })
		if err := r.RegisterModule(mode.NativeModule{
			Name: "tools", Description: version + " docs", Exports: map[string]any{version: fn},
			Discover: func() []mode.Operation {
				return []mode.Operation{{Source: "mcp", Name: *operation, Detail: version + " usage"}}
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	op := "first"
	register("original", &op)
	loaded, cold := catalogSession(t, r), catalogSession(t, r)
	if got := catalogEval(t, loaded, `require("tools").original()`); got != "original" {
		t.Fatal(got)
	}
	op = "refresh"
	if got := catalogEval(t, loaded, `help("mcp:tools:refresh")`); !strings.Contains(got.(string), "original usage") {
		t.Fatal(got)
	}
	next := "refresh"
	register("replacement", &next)
	for _, tc := range []struct {
		s            *mode.Session
		want, absent string
	}{
		{loaded, "original", "replacement"},
		{cold, "replacement", "original"},
	} {
		for _, code := range []string{
			`help.search("module:tools:tools").matches[0].summary`,
			`help.search("function:tools:").matches[0].name`,
			`help("mcp:tools:refresh")`, `help("tools")`, `help()`,
		} {
			got := catalogEval(t, tc.s, code).(string)
			if !strings.Contains(got, tc.want) || strings.Contains(got, tc.absent) {
				t.Errorf("%s: want %s only, got %s", code, tc.want, got)
			}
		}
		if catalogEval(t, tc.s, `help("function:tools:`+tc.absent+`").includes("require(")`) != false ||
			catalogEval(t, tc.s, `require("tools").`+tc.want+`()`) != tc.want {
			t.Fatal("detail and require disagree")
		}
	}
}
