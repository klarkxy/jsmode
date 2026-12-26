package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/klarkxy/doro/mode/internal/modules"
)

// Capabilities builds a host-side catalog. Inside a VM, use the same logic
// with listAvailableInfos to avoid probing the filesystem on the event loop.
func Capabilities(reg modules.Registry) []modules.Capability {
	return catalog(func(name string) (*modules.NativeModule, bool) {
		return modules.LookupCatalogNative(reg, name)
	}, snapshotAvailableModules(reg), nil)
}

func (m *moduleLoader) capabilities() []modules.Capability {
	scope := m.rt.getScope(m.rt.loop.CurrentExecScope())
	return catalog(m.catalogNative, m.availableInfos(scope), scope)
}

func (s *evalScope) catalogCanceled() bool {
	return s != nil && s.aborted.Load()
}

// Sort an owned slice before spending the VM budget. For repeated names,
// prefer native over package, then the lexically first public description.
func sortedModuleInfos(infos []modules.ModuleInfo) []modules.ModuleInfo {
	slices.SortFunc(infos, func(a, b modules.ModuleInfo) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Description, b.Description)
	})
	return slices.CompactFunc(infos, func(a, b modules.ModuleInfo) bool { return a.Name == b.Name })
}

// A top-level require(name) may already resolve to a package even after a
// native registration. Loading a subpath or a nested dependency is different.
func (m *moduleLoader) resolvedPackage(name string) bool {
	entry := m.cache[m.resolvedIDs[resolveKey{spec: name}]]
	return entry != nil && entry.loaded && entry.native == nil
}

func (m *moduleLoader) catalogNative(name string) (*modules.NativeModule, bool) {
	if m.resolvedPackage(name) {
		return nil, false
	}
	if entry := m.cache["native:"+name]; entry != nil && entry.native != nil {
		// Reuse the registration that created this instance, including its
		// live Discover callback. Do not inspect mutable JavaScript exports.
		return entry.native, true
	}
	return modules.LookupCatalogNative(m.reg, name)
}

func jsStringLiteral(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func catalog(lookup func(string) (*modules.NativeModule, bool), visible []modules.ModuleInfo, scope *evalScope) []modules.Capability {
	var out []modules.Capability
	// A host may expose many adapters. Bound synchronous VM work and signal
	// incomplete coverage explicitly rather than silently cutting the catalog.
	const maxItems = 8192
	partial := false
	stop := func() bool { return len(out) >= maxItems || scope.catalogCanceled() }
	add := func(module string, op modules.Operation) {
		if (op.Name == "" && op.Source != "function") || op.Source == "" || strings.Contains(op.Source, ":") {
			return
		}
		// Registered module names cannot contain ':'. Operation names may
		// contain dots, colons and slashes, so keep them in the last field.
		if len(op.Name)+len(module)+len(op.Source) > 384 || len(op.Status) > 64 || !utf8.ValidString(op.Name) || !utf8.ValidString(op.Source) {
			partial = true
			return
		}
		id := op.Source + ":" + module + ":" + op.Name
		if len(op.Summary) > 1024 {
			partial = true
			op.Summary = trimToUTF8Bytes(op.Summary, 1024)
		}
		if len(op.Keywords) > 32 {
			partial = true
		}
		op.Keywords = slices.Clone(op.Keywords[:min(len(op.Keywords), 32)])
		for i, k := range op.Keywords {
			if len(k) > 128 {
				partial = true
				op.Keywords[i] = trimToUTF8Bytes(k, 128)
			}
		}
		if op.Status == "" {
			op.Status = "registered"
		}
		out = append(out, modules.Capability{ID: id, Module: module, Operation: op})
	}
	for _, name := range defaultWindowBuiltins {
		add("", modules.Operation{Source: "builtin", Name: name, Status: "available"})
	}
	for _, info := range visible {
		if stop() {
			partial = true
			break
		}
		name := info.Name
		if len(name) > 384 || !utf8.ValidString(name) || strings.Contains(name, ":") || !modules.ValidCatalogName(name) {
			partial = true
			continue
		}
		mod, ok := lookup(name)
		if info.Kind != "native" {
			// A wrapper can expose a startup package, then privately shadow it
			// with a native module. Neither source may be advertised as that package.
			if ok {
				continue
			}
			add(name, modules.Operation{Source: "package", Name: name, Summary: info.Description, Status: "snapshot"})
			continue
		}
		if !ok || mod == nil {
			continue
		}
		add(name, modules.Operation{Source: "module", Name: name, Summary: info.Description})
		if len(mod.Exports) > maxItems || stop() {
			partial = true
			continue
		}
		members := slices.Sorted(maps.Keys(mod.Exports))
		for _, member := range members {
			if stop() {
				partial = true
				break
			}
			if len(member) > 384 {
				partial = true
				continue
			}
			v := mod.Exports[member]
			var fn *HostFunc
			switch value := v.(type) {
			case *HostFunc:
				fn = value
			case HostFunc:
				fn = &value
			}
			if fn == nil {
				continue
			}
			await := "await "
			if fn.IsSync() {
				await = ""
			}
			add(name, modules.Operation{
				Source: "function", Name: member, Summary: fn.Description(),
				Detail: fmt.Sprintf("%srequire(%s)[%s](...args)", await, jsStringLiteral(name), jsStringLiteral(member)),
			})
		}
		if mod.Discover != nil && !stop() {
			ops := mod.Discover()
			// Reject an oversize provider atomically: an unstable enumeration
			// order must not change which operations survive a page boundary.
			if len(ops) > maxItems-len(out) {
				partial = true
				continue
			}
			for _, op := range ops {
				if stop() {
					partial = true
					break
				}
				switch op.Source {
				case "builtin", "function", "module", "package":
					continue // reserved for the actual exports above
				}
				add(name, op)
			}
		}
	}
	if partial {
		add("", modules.Operation{Source: "index", Name: "catalog", Status: "incomplete", Summary: "Host catalog limits reached. Inspect a specific module with help(name)."})
	}
	slices.SortFunc(out, func(a, b modules.Capability) int {
		return strings.Compare(a.ID, b.ID)
	})
	return slices.CompactFunc(out, func(a, b modules.Capability) bool { return a.ID == b.ID })
}
