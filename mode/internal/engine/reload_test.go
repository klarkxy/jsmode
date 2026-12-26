package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/klarkxy/doro/mode/internal/modules"
)

type reloadFiles map[string]string

func (f reloadFiles) Load(p string) ([]byte, error) {
	s, ok := f[strings.TrimPrefix(p, "/node_modules/")]
	if !ok {
		return nil, modules.ErrModuleNotFound
	}
	return []byte(s), nil
}

func (f reloadFiles) LoadSourceWithOrigin(p string) ([]byte, string, error) {
	src, err := f.Load(p)
	return src, "test:" + p, err
}

func reloadRuntime(t *testing.T, reg modules.Registry, limits modules.Limits) *Runtime {
	t.Helper()
	r, err := NewRuntime(RuntimeOptions{Modules: reg, ModuleLimits: limits})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func expectReloadError(t *testing.T, r *Runtime, code, want string) {
	t.Helper()
	if _, err := r.Eval(t.Context(), code, nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: got %v, want error containing %q", code, err, want)
	}
}

func TestReloadTargetAndRelativeDependency(t *testing.T) {
	files := reloadFiles{
		"pkg/index.cjs": `exports.cfg = require("./cfg"); exports.refresh = () => require.reload("./cfg")`,
		"pkg/cfg.json":  `{"n":1}`,
	}
	r := reloadRuntime(t, modules.NewStaticRegistry(files), modules.Limits{})
	mustEval(t, r, `const old = require("pkg"); const alias = require("pkg/index.cjs")`, nil)
	files["pkg/cfg.json"] = `{"n":2}`
	files["pkg/index.cjs"] = `
		exports.cfg = require("./cfg")
		exports.self = require("./index.cjs") === exports
		exports.visible = require.list().includes(__filename)
	`
	got := mustEval(t, r, `
		const fresh = require.reload("pkg")
		fresh !== old && old === alias && fresh === require("pkg/index.cjs") &&
			fresh.self && fresh.visible && fresh.cfg === old.cfg && fresh.cfg.n === 1 &&
			help().includes("require.reload(name)") && help(require.reload).includes("Old references") &&
			help("pkg").includes("package, loaded") && help("pkg").includes("visible")
	`, nil)
	if got.Value != true {
		t.Fatalf("cache, alias, cycle or help mismatch: %v", got.Value)
	}
	files["pkg/cfg.json"] = "{"
	expectReloadError(t, r, `old.refresh()`, "failed to parse JSON")
	files["pkg/cfg.json"] = `{"n":3}`
	if mustEval(t, r, `old.refresh().n === 3 && require("pkg/cfg").n === 3 && fresh.cfg.n === 1`, nil).Value != true {
		t.Fatal("relative reload changed an old reference or failed to replace the JSON entry")
	}
}

func TestReloadFailureKeepsCacheAndLimits(t *testing.T) {
	files := reloadFiles{"a.js": "exports.n=1", "extra.js": `exports.a = require("./a")`}
	reg := modules.NewStaticRegistry(files)
	r := reloadRuntime(t, reg, modules.Limits{MaxModules: 2, MaxTotalBytes: 128})
	mustEval(t, r, `const old = require("a")`, nil)
	docs := len(r.nativeHostDocs)
	for _, tc := range []struct{ source, want string }{
		{`const x = ;`, "/node_modules/a.js"},
		{`require("./extra"); throw Error("oops")`, "oops"},
		{`Object.defineProperty(module, "exports", {get(){throw Error("getter")}})`, "getter"},
		{`require.reload("a")`, "nested"},
		{strings.Repeat(" ", 129), "max total module bytes"},
	} {
		files["a.js"] = tc.source
		expectReloadError(t, r, `require.reload("a")`, tc.want)
		if mustEval(t, r, `old === require("a") && require.list().length === 1`, nil).Value != true {
			t.Fatalf("cache changed after %s", tc.want)
		}
		if m := r.modLoader; m.loadedCount != 1 || m.totalBytes != len("exports.n=1") ||
			len(m.resolvedIDs) != 1 || len(m.cycles) != 0 || len(r.nativeHostDocs) != docs {
			t.Fatalf("candidate metadata leaked after %s", tc.want)
		}
	}
	files["a.js"] = `exports.n=2`
	mustEval(t, r, `const next = require.reload("a"); require("extra")`, nil)
	files["a.js"] = strings.Repeat(" ", 128-len(files["extra.js"]))
	mustEval(t, r, `for (let i=0; i<10; ++i) require.reload("a")`, nil)
	if m := r.modLoader; m.totalBytes != 128 || m.loadedCount != 2 || len(r.nativeHostDocs) != docs+4 {
		t.Fatalf("unexpected accounting: bytes=%d modules=%d docs=%d", m.totalBytes, m.loadedCount, len(r.nativeHostDocs))
	}
	files["a.js"] = `require("third")`
	files["third.js"] = "exports.n=3"
	expectReloadError(t, r, `require.reload("a")`, "max loaded modules")
	if mustEval(t, r, `old.n === 1 && require("extra").a === next && next.n === 2`, nil).Value != true {
		t.Fatal("failed candidate leaked via a new circular dependency")
	}
}

func TestReloadRestrictedSources(t *testing.T) {
	files := reloadFiles{"demo/index.js": "exports.n=1", "demo/v2.js": "throw Error('wrong entry')"}
	reg := modules.NewStaticRegistry(files)
	if err := reg.RegisterNative("native", nil); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterSource("/node_modules/static.js", []byte("exports.x=1")); err != nil {
		t.Fatal(err)
	}
	r := reloadRuntime(t, reg, modules.Limits{})
	expectReloadError(t, r, `require.reload("demo")`, "already loaded")
	expectReloadError(t, r, `require.reload("native")`, "native module")
	mustEval(t, r, `require("native"); require("static"); const demo = require("demo")`, nil)
	expectReloadError(t, r, `require.reload("native")`, "native module")
	expectReloadError(t, r, `require.reload("static")`, "does not support reload")
	for _, arg := range []string{`null`, `""`, `42`, `"  "`} {
		expectReloadError(t, r, "require.reload("+arg+")", "non-empty module name")
	}
	files["demo/package.json"] = `{"main":"v2.js"}`
	expectReloadError(t, r, `require.reload("demo")`, "source changed")
	files["demo/package.json"] = `{"exports":{"./x":"./v2.js"}}`
	if _, err := r.Eval(t.Context(), `require.reload("demo")`, nil); !errors.Is(err, modules.ErrSubpathNotExported) {
		t.Fatalf("did not recheck package exports: %v", err)
	}
	if mustEval(t, r, `require("demo") === demo`, nil).Value != true {
		t.Fatal("package change displaced the cached module")
	}
}
