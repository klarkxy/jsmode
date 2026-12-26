package mode_test

import (
	"context"
	"testing"

	"github.com/klarkxy/doro/mode"
)

// Some registry adapters use scratch space for the next lookup. Neither
// the returned struct nor the map it points to belongs to the loader.
type scratchRegistry struct {
	*mode.StaticRegistry
	scratch   mode.NativeModule
	table     map[string]any
	replaced  bool
	operation string
}

func (r *scratchRegistry) ListAvailable() []mode.ModuleInfo {
	return []mode.ModuleInfo{{Name: "alpha", Kind: "native"}, {Name: "beta", Kind: "native"}}
}

func (r *scratchRegistry) LookupNative(name string) (*mode.NativeModule, bool) {
	if name != "alpha" && name != "beta" {
		return nil, false
	}
	version := name
	if name == "alpha" && r.replaced {
		version = "later"
	}
	clear(r.table)
	r.table[version] = mode.NewSyncFunc(version, func(context.Context, []any) (any, error) { return version, nil })
	r.scratch = mode.NativeModule{
		Name: name, Exports: r.table,
		Discover: func() []mode.Operation {
			return []mode.Operation{{Source: "service", Name: r.operation, Detail: version + " notes"}}
		},
	}
	return &r.scratch, true
}

func TestCatalogOwnsLoadedRegistrationButKeepsDiscoveryLive(t *testing.T) {
	r := &scratchRegistry{StaticRegistry: mode.NewStaticRegistry(nil), table: map[string]any{}, operation: "first"}
	s := catalogSession(t, r)
	if got := catalogEval(t, s, `require("alpha").alpha()`); got != "alpha" {
		t.Fatal(got)
	}
	r.replaced = true
	r.operation = "updated"
	if got := catalogEval(t, s, `require("beta").beta()`); got != "beta" {
		t.Fatal(got)
	}
	for _, code := range []string{
		`help.search("function:alpha:").matches.map(x=>x.name).join() === "alpha"`,
		`help.search("service:alpha:").matches[0].name === "updated"`,
		`help("service:alpha:updated").includes("alpha notes")`,
		`help("alpha").includes("alpha (sync)")`,
		`require("alpha").alpha() === "alpha"`,
	} {
		if got := catalogEval(t, s, code); got != true {
			t.Errorf("loaded metadata changed for %s", code)
		}
	}
	cold := catalogSession(t, r)
	if got := catalogEval(t, cold, `help.search("function:alpha:").matches[0].name`); got != "later" {
		t.Fatalf("fresh VM saw %v", got)
	}
}
