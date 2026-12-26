package engine

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/dop251/goja"
	"github.com/klarkxy/doro/mode/internal/modules"
)

const (
	searchPageSize = 12
	maxQueryBytes  = 512
)

func (r *Runtime) installSearch(vm *goja.Runtime, help *goja.Object) {
	fn := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		s, ok := call.Argument(0).(goja.String)
		if !ok {
			panic(vm.NewTypeError("help.search(query, offset?) expects a string; use an empty string to browse"))
		}
		query, ok := fitJSString(s, r.importedStringType(vm), maxQueryBytes)
		if !ok {
			panic(vm.NewTypeError("help.search query exceeds %d UTF-8 bytes", maxQueryBytes))
		}
		var offset int
		if arg := call.Argument(1); !goja.IsUndefined(arg) {
			if !goja.IsNumber(arg) {
				panic(vm.NewTypeError("help.search offset must be a number"))
			}
			n := arg.ToFloat()
			if n < 0 || n > math.MaxInt32 || math.Trunc(n) != n {
				panic(vm.NewTypeError("help.search offset must be a nonnegative integer up to 2147483647"))
			}
			offset = int(n)
		}
		return searchPage(vm, r.modLoader.capabilities(), query, offset)
	})
	// Error construction may consult the name property when formatting a stack.
	_ = fn.ToObject(vm).DefineDataProperty("name", vm.ToValue("search"), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)
	r.recordHostDoc(fn.ToObject(vm), hostDoc{Name: "help.search(query, offset?)", Description: "Find visible operations by task, alias or name. Inspect help(match.id); continue with nextOffset.", Sync: true, Builtin: true})
	_ = help.DefineDataProperty("search", fn, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

// Every term must match. Prefer names and explicit aliases to incidental
// mentions in prose. The catalog's ID order breaks ties across sources.
func matchRank(c modules.Capability, raw, q string, terms []string) int {
	if raw != "" && (c.ID == raw || c.Module != "" && c.Module+"."+c.Name == raw) {
		return 7
	}
	if raw != "" && c.Name == raw {
		return 6
	}
	if q == "" {
		return 1
	}
	if strings.EqualFold(c.ID, q) || c.Module != "" && strings.EqualFold(c.Module+"."+c.Name, q) {
		return 5
	}
	if strings.EqualFold(c.Name, q) {
		return 4
	}
	for _, k := range c.Keywords {
		if strings.EqualFold(k, q) {
			return 3
		}
	}
	label := strings.ToLower(c.Name)
	if c.Module != "" {
		label = strings.ToLower(c.Module) + "." + label
	}
	if strings.Contains(label, q) {
		return 2
	}
	haystack := label + " " + strings.ToLower(c.Source+" "+strings.Join(c.Keywords, " ")+" "+c.Summary)
	for _, term := range terms {
		if !strings.Contains(haystack, term) {
			return 0
		}
	}
	return 1
}

func searchPage(vm *goja.Runtime, catalog []modules.Capability, query string, offset int) goja.Value {
	q := strings.ToLower(strings.TrimSpace(query))
	terms := strings.Fields(q)
	type match struct{ i, rank int }
	var matches []match
	partial := false
	for i, c := range catalog {
		if c.Status == "incomplete" || c.Status == "offline" {
			partial = true
		}
		if rank := matchRank(c, query, q, terms); rank > 0 {
			matches = append(matches, match{i, rank})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(b.rank, a.rank) })
	start := min(offset, len(matches))
	stop := min(start+searchPageSize, len(matches))
	rows := make([]any, 0, stop-start)
	// Define own properties so user-installed prototype setters never run.
	put := func(obj *goja.Object, key string, val any) {
		_ = obj.DefineDataProperty(key, vm.ToValue(val), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	for _, hit := range matches[start:stop] {
		c := catalog[hit.i]
		row := vm.NewObject()
		put(row, "id", c.ID)
		put(row, "name", c.Name)
		put(row, "source", c.Source)
		put(row, "module", c.Module)
		put(row, "status", c.Status)
		put(row, "summary", trimToUTF8Bytes(c.Summary, 240))
		rows = append(rows, row)
	}
	out := vm.NewObject()
	put(out, "matches", vm.NewArray(rows...))
	put(out, "total", len(matches))
	put(out, "partial", partial)
	put(out, "truncated", stop < len(matches))
	if stop < len(matches) {
		put(out, "nextOffset", stop)
	}
	put(out, "hint", "Use help(match.id) for details. Repeat help.search(query, nextOffset) for more.")
	return out
}

func (r *Runtime) describeCapability(id string) (string, bool) {
	if len(id) > 386 || !strings.Contains(id, ":") {
		return "", false
	}
	for _, c := range r.modLoader.capabilities() {
		if c.ID != id {
			continue
		}
		detail := c.Detail
		switch c.Source {
		case "builtin":
			detail = "Window global: " + c.Name
		case "function":
			// The ID passed the visible catalog check. Fetch the longer notes
			// only for the selected export, without binding or loading it.
			if mod, ok := r.modLoader.reg.LookupNative(c.Module); ok && mod != nil {
				if fn := hostFunction(mod.Exports[c.Name]); fn != nil && fn.detail != "" {
					detail += "\n" + trimToUTF8Bytes(fn.detail, maxHelpBytes)
				}
			}
		case "package":
			detail = "VM startup snapshot. Confirm with require(" + jsStringLiteral(c.Module) + "); use a new VM to rescan packages."
			if pkg, ok := r.modLoader.documentedPackage(c.Module); ok {
				detail += "\n" + trimToUTF8Bytes(pkg.Help.Detail, maxHelpBytes)
			}
		case "module":
			detail = "require(" + jsStringLiteral(c.Module) + ")"
		}
		line := fmt.Sprintf("%s (%s) [%s] · %s", c.Name, c.Source, c.Status, c.Module)
		if c.Summary != "" {
			line += "\n" + c.Summary
		}
		return joinHelp(line, detail), true
	}
	return "", false
}
