package engine

import (
	"testing"

	"github.com/klarkxy/doro/mode/internal/modules"
)

func TestPackageHelpUsesVisibleEntryAndOwnDataOnly(t *testing.T) {
	reg := modules.NewStaticRegistry(nil)
	const path = "/node_modules/demo/index.js"
	notes := &modules.PackageHelp{
		Summary: "public summary", Detail: "usage notes",
		Members: map[string]string{"read": "read notes", "lazy": "no getters", "opaque": "no traps"},
	}
	const source = `
		globalThis.calls = 0;
		module.exports = function() { calls++ };
		module.exports.read = function() { calls++ };
		Object.defineProperty(module.exports, "lazy", {get(){ calls++; throw Error("getter") }});
		module.exports.opaque = new Proxy(function(){}, {get(){calls++}, ownKeys(){calls++}});
	`
	if err := reg.RegisterSourceWithHelp(path, []byte(source), notes); err != nil {
		t.Fatal(err)
	}
	notes.Members["read"] = "mutated input"
	reg.ListAvailable()[0].Help.Members["read"] = "mutated output"
	check := func(reg modules.Registry, code string) {
		t.Helper()
		r, err := NewRuntime(RuntimeOptions{Modules: reg})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if got := mustEval(t, r, code, nil); got.Value != true {
			t.Fatalf("%s: %v", code, got.Value)
		}
	}
	check(reg, `
		const lazy = help("demo").includes("usage notes") && typeof calls === "undefined";
		const demo = require("demo");
		lazy && help(demo).includes("usage notes") && help(demo.read).includes("read notes") &&
		help(demo.opaque).includes("Proxy") && calls === 0
	`)
	if err := reg.RegisterPackage("outer", map[string]string{
		"index.js":                   "module.exports = require('demo')",
		"node_modules/demo/index.js": source,
	}); err != nil {
		t.Fatal(err)
	}
	check(reg, `
		const nested = require("outer");
		!help(nested).includes("usage notes") && !help(nested.read).includes("read notes") &&
		help("demo").includes("not yet loaded") && !help().includes("demo (package) [loaded]")
	`)
	check(reg, `
		require("outer");
		const demo = require("demo/index.js");
		const read = demo.read;
		const bound = help(demo).includes("usage notes") && help(read).startsWith("demo.read\nread notes") &&
			help("demo").includes("package, loaded") && help().includes("demo (package) [loaded]");
		demo.read = function() {};
		bound && require("demo") === demo && !help(demo.read).includes("read notes") &&
			help(read).includes("read notes") && calls === 0
	`)
	for _, replacement := range []map[string]string{
		{"index.js": "module.exports = function(){}"},
		{"package.json": `{"main":"other.js"}`, "other.js": source},
	} {
		reg := modules.NewStaticRegistry(nil)
		if err := reg.RegisterSourceWithHelp(path, []byte(source), notes); err != nil {
			t.Fatal(err)
		}
		old, err := NewRuntime(RuntimeOptions{Modules: reg})
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		if err := reg.RegisterPackage("demo", replacement); err != nil {
			t.Fatal(err)
		}
		if got := mustEval(t, old, `
			const replacement = require("demo");
			!help(replacement).includes("usage notes") && help("demo").includes("startup snapshot only") &&
			help().includes("demo (package) [startup snapshot only]") &&
			help("package:demo:demo").includes("usage notes")
		`, nil); got.Value != true {
			t.Fatalf("different entry loaded after startup inherited help: %v", replacement)
		}
		check(reg, `!help("demo").includes("usage notes") && !help(require("demo")).includes("usage notes")`)
	}
	if err := reg.RegisterSourceWithHelp(path, []byte("throw Error('must not load')"), notes); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterNative("demo", nil); err != nil {
		t.Fatal(err)
	}
	check(reg, `!help("demo").includes("usage notes") && !help("package:demo:demo").includes("usage notes")`)
}

type unverifiedHelpRegistry struct{ modules.Registry }

func (unverifiedHelpRegistry) ListAvailable() []modules.ModuleInfo {
	return []modules.ModuleInfo{{Name: "demo", Kind: "package", Help: &modules.PackageHelp{
		Detail: "top-level notes", Members: map[string]string{"read": "read notes"},
	}}}
}

func TestPackageHelpWithoutEntryIdentityIsStatic(t *testing.T) {
	reg := modules.NewStaticRegistry(nil)
	const src = "module.exports = function() {}; module.exports.read = function() {}"
	if err := reg.RegisterPackage("outer", map[string]string{
		"index.js":                   "module.exports = require('demo')",
		"node_modules/demo/index.js": src,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterSource("/node_modules/demo.js", []byte(src)); err != nil {
		t.Fatal(err)
	}
	r, err := NewRuntime(RuntimeOptions{Modules: unverifiedHelpRegistry{reg}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := mustEval(t, r, `
		const nested = require("outer"), top = require("demo");
		[nested, top].every(fn => !help(fn).includes("top-level notes") && !help(fn.read).includes("read notes")) &&
		help("demo").includes("top-level notes") && help("package:demo:demo").includes("top-level notes") &&
		!help().includes("demo (package) [loaded]")
	`, nil); got.Value != true {
		t.Fatal("unverified help must remain available only as static documentation")
	}
}

func TestPackageHelpDoesNotMaterializeErrorStack(t *testing.T) {
	reg := modules.NewStaticRegistry(nil)
	if err := reg.RegisterSourceWithHelp("/node_modules/failure.js", []byte(`
		globalThis.reads = 0;
		const err = new TypeError();
		Object.defineProperty(err, "name", {get() { reads++; return "custom" }});
		err.retry = function() {};
		module.exports = err;
	`), &modules.PackageHelp{Members: map[string]string{"stack": "stack notes", "retry": "retry notes"}}); err != nil {
		t.Fatal(err)
	}
	r, err := NewRuntime(RuntimeOptions{Modules: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := mustEval(t, r, `const failure = require("failure"); reads`, nil); got.Value != int64(0) {
		t.Fatalf("binding help read the error name %v times", got.Value)
	}
	if got := mustEval(t, r, `help(failure); help(failure.retry).includes("retry notes") && reads === 0`, nil); got.Value != true {
		t.Fatal("inspecting the error invoked a getter or lost an ordinary member")
	}
}

func TestPackageHelpAvoidsPrototypeDescriptorHooks(t *testing.T) {
	reg := modules.NewStaticRegistry(nil)
	if err := reg.RegisterSourceWithHelp("/node_modules/demo.js", []byte(`
		module.exports = {
			read() {},
			get lazy() { globalThis.hits++; throw Error("lazy") },
			set writeOnly(v) { globalThis.hits++ }
		};
		Object.setPrototypeOf(module.exports, new Proxy({}, {
			get() { globalThis.hits++ },
			getOwnPropertyDescriptor() { globalThis.hits++ }
		}));
	`), &modules.PackageHelp{
		Detail:  "demo notes",
		Members: map[string]string{"read": "read notes", "lazy": "lazy notes", "writeOnly": "setter", "missing": "inherited"},
	}); err != nil {
		t.Fatal(err)
	}
	r, err := NewRuntime(RuntimeOptions{Modules: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// Install and remove the hooks in one expression to isolate the first
	// require from the runtime's own top-level binding and history updates.
	if got := mustEval(t, r, `
		(() => {
			globalThis.hits = 0;
			const fields = ["value", "writable", "enumerable", "configurable", "get", "set"];
			for (const field of fields) {
				const hook = Object.create(null);
				hook.get = hook.set = () => { hits++ };
				hook.configurable = true;
				Object.defineProperty(Object.prototype, field, hook);
			}
			try {
				require("demo");
				return hits;
			} finally {
				for (const field of fields) delete Object.prototype[field];
			}
		})()
	`, nil); got.Value != int64(0) {
		t.Fatalf("binding package help invoked user hooks %v times", got.Value)
	}
	if got := mustEval(t, r, `help("demo").includes("demo notes") &&
		help(require("demo").read).includes("read notes") && hits === 0`, nil); got.Value != true {
		t.Fatal("lost help for the package or its own data property")
	}
}
