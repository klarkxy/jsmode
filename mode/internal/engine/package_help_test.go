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
	if err := reg.RegisterSourceWithHelp(path, []byte(`
		globalThis.calls = 0;
		module.exports = function() { calls++ };
		module.exports.read = function() { calls++ };
		Object.defineProperty(module.exports, "lazy", {get(){ calls++; throw Error("getter") }});
		module.exports.opaque = new Proxy(function(){}, {get(){calls++}, ownKeys(){calls++}});
	`), notes); err != nil {
		t.Fatal(err)
	}
	notes.Members["read"] = "mutated input"
	reg.ListAvailable()[0].Help.Members["read"] = "mutated output"
	check := func(code string) {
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
	check(`
		const lazy = help("demo").includes("usage notes") && typeof calls === "undefined";
		const demo = require("demo");
		lazy && help(demo).includes("usage notes") && help(demo.read).includes("read notes") &&
		help(demo.opaque).includes("Proxy") && calls === 0
	`)
	if err := reg.RegisterPackage("outer", map[string]string{
		"index.js":                   "module.exports = require('demo')",
		"node_modules/demo/index.js": "module.exports = function(){}",
	}); err != nil {
		t.Fatal(err)
	}
	check(`!help(require("outer")).includes("usage notes")`)
	old, err := NewRuntime(RuntimeOptions{Modules: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := reg.RegisterPackage("demo", map[string]string{"index.js": "module.exports = function(){}"}); err != nil {
		t.Fatal(err)
	}
	if got := mustEval(t, old, `help(require("demo")).includes("usage notes")`, nil); got.Value != false {
		t.Fatal("different entry loaded after startup inherited help")
	}
	check(`!help("demo").includes("usage notes") && !help(require("demo")).includes("usage notes")`)
	if err := reg.RegisterSourceWithHelp(path, []byte("throw Error('must not load')"), notes); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterNative("demo", nil); err != nil {
		t.Fatal(err)
	}
	check(`!help("demo").includes("usage notes") && !help("package:demo:demo").includes("usage notes")`)
}
