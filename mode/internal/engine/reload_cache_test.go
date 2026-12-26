package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/klarkxy/doro/mode/internal/modules"
)

func TestReloadCyclePinsCallerAfterInitialization(t *testing.T) {
	for _, tc := range []struct {
		name    string
		preload bool
	}{
		{"initial load", false},
		{"replacement", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := reloadFiles{
				"pkg/index.js": `exports.version = 1`,
				"pkg/next.js":  `globalThis.nextLoads++; exports.version = 2`,
				"caller.js": `
					exports.seen = require("pkg")
					exports.read = () => require("pkg")
					exports.refresh = () => require.reload("pkg")
				`,
			}
			r := reloadRuntime(t, modules.NewStaticRegistry(files), modules.Limits{})
			load := `require("pkg")`
			if tc.preload {
				mustEval(t, r, load, nil)
				load = `require.reload("pkg")`
			}
			files["pkg/index.js"] = `exports.caller = require("caller")`
			mustEval(t, r, `const old = `+load+`
				globalThis.nextLoads = 0
				const next = require("pkg/next")
			`, nil)
			files["pkg/package.json"] = `{"main":"next.js"}`
			expectReloadError(t, r, `old.caller.refresh()`, "source changed")
			got := mustEval(t, r, `
				old.caller.seen === old && old.caller.read() === old &&
					require("pkg/next") === next && nextLoads === 1
			`, nil)
			if got.Value != true {
				t.Fatal("the cyclic caller changed targets or reinitialized the new entry")
			}
		})
	}
}

func TestReloadCycleDiscardsFailedBindings(t *testing.T) {
	files := reloadFiles{
		"pkg/index.js": `require("caller"); throw Error("failed target")`,
		"pkg/next.js":  `exports.version = 2`,
		"caller.js":    `require("pkg"); exports.read = () => require("pkg")`,
	}
	r := reloadRuntime(t, modules.NewStaticRegistry(files), modules.Limits{})
	expectReloadError(t, r, `require("pkg")`, "failed target")
	// Reoccupy the original ID via another alias. The surviving caller must
	// resolve the new entry, not revive a binding from the failed cycle.
	files["pkg/index.js"] = `exports.version = 1`
	mustEval(t, r, `require("pkg/index")`, nil)
	files["pkg/package.json"] = `{"main":"next.js"}`
	if mustEval(t, r, `require("caller").read().version`, nil).Value != int64(2) {
		t.Fatal("a failed target left a cyclic binding behind")
	}
}

func TestReloadRollbackDoesNotBindInitializingParent(t *testing.T) {
	files := reloadFiles{
		"caller.js":    `exports.read = () => require("pkg")`,
		"pkg/index.js": `try { require.reload("caller") } catch (e) { exports.error = e.message }`,
		"pkg/next.js":  `exports.version = 2`,
	}
	r := reloadRuntime(t, modules.NewStaticRegistry(files), modules.Limits{})
	mustEval(t, r, `const caller = require("caller")`, nil)
	files["caller.js"] = `require("pkg"); throw Error("failed replacement")`
	if mustEval(t, r, `require("pkg").error`, nil).Value != "failed replacement" {
		t.Fatal("expected a failed replacement inside the package initializer")
	}
	files["pkg/package.json"] = `{"main":"next.js"}`
	if mustEval(t, r, `caller.read().version`, nil).Value != int64(2) {
		t.Fatal("a failed replacement added a binding to its still-initializing parent")
	}
}

func TestReloadModuleMetadataAndReentrantLimits(t *testing.T) {
	const getter = `Object.defineProperty(module, "exports", {get() {return require("extra")}})`
	for _, tc := range []struct {
		name   string
		limits modules.Limits
	}{
		{"count", modules.Limits{MaxModules: 1}},
		{"bytes", modules.Limits{MaxTotalBytes: len(getter)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := reloadFiles{"a.js": `exports.n = 1`, "extra.js": strings.Repeat(" ", len(getter))}
			r := reloadRuntime(t, modules.NewStaticRegistry(files), tc.limits)
			mustEval(t, r, `
				const old = require("a")
				globalThis.hits = 0
				Object.defineProperty(Object.prototype, "id", {configurable: true, set(v) {
					delete Object.prototype.id
					hits++
					require("extra")
				}})
			`, nil)
			files["a.js"] = `exports.n = 2; exports.moduleID = module.id`
			got := mustEval(t, r, `
				const fresh = require.reload("a")
				delete Object.prototype.id
				hits === 0 && fresh.moduleID === "/node_modules/a.js" && fresh.n === 2 && old.n === 1
			`, nil)
			m := r.modLoader
			if got.Value != true || m.loadedCount != 1 || m.totalBytes != len(files["a.js"]) {
				t.Fatalf("metadata setter ran or accounting changed: result=%v count=%d bytes=%d", got.Value, m.loadedCount, m.totalBytes)
			}

			// A user-defined getter can legitimately reenter the loader. It
			// must see the candidate's reservation, even at the exact byte cap.
			files["a.js"] = getter
			if _, err := r.Eval(t.Context(), `require.reload("a")`, nil); !errors.Is(err, modules.ErrModuleLimitExceeded) {
				t.Fatalf("expected the reentrant load to exhaust the quota, got %v", err)
			}
			if mustEval(t, r, `require("a") === fresh && require.list().length === 1`, nil).Value != true {
				t.Fatal("failed reentrant load changed the published cache")
			}
		})
	}
}

func TestReloadCaughtDependencyFailuresReleaseReservations(t *testing.T) {
	files := reloadFiles{
		"a.js":      `exports.n = 1`,
		"bad.js":    `throw Error()`,
		"bad.json":  `{`,
		"good.json": `{"answer":42}`,
	}
	const candidate = `
		try { require("./bad.js") } catch {}
		try { require("./bad.json") } catch {}
		module.exports = require("./good.json")
	`
	r := reloadRuntime(t, modules.NewStaticRegistry(files), modules.Limits{
		MaxModules: 2, MaxTotalBytes: len(candidate) + len(files["good.json"]),
	})
	mustEval(t, r, `require("a")`, nil)
	files["a.js"] = candidate
	if mustEval(t, r, `require.reload("a").answer`, nil).Value != int64(42) {
		t.Fatal("failed dependencies consumed the last available slot")
	}
}
