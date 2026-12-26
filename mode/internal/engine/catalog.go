package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/klarkxy/doro/mode/internal/modules"
)

// Capabilities builds a host-side catalog. Inside a VM, use the same logic
// with listAvailableInfos to avoid probing the filesystem on the event loop.
func Capabilities(reg modules.Registry) []modules.Capability {
	return catalog(reg, snapshotAvailableModules(reg))
}

func (m *moduleLoader) capabilities() []modules.Capability {
	return catalog(m.reg, m.listAvailableInfos())
}

func catalog(reg modules.Registry, visible []modules.ModuleInfo) []modules.Capability {
	var out []modules.Capability
	add := func(module string, op modules.Operation) {
		if op.Name == "" || op.Source == "" || strings.Contains(op.Source, ":") {
			return
		}
		// Registered module names cannot contain ':'. Operation names may
		// contain dots, colons and slashes, so keep them in the last field.
		id := op.Source + ":" + module + ":" + op.Name
		op.Keywords = slices.Clone(op.Keywords)
		if op.Status == "" {
			op.Status = "registered"
		}
		out = append(out, modules.Capability{ID: id, Module: module, Operation: op})
	}
	for _, name := range defaultWindowBuiltins {
		add("", modules.Operation{Source: "builtin", Name: name, Status: "available"})
	}
	for _, info := range visible {
		name := info.Name
		if name == "" || strings.Contains(name, ":") {
			continue
		}
		if info.Kind != "native" {
			add(name, modules.Operation{Source: "package", Name: name, Summary: info.Description})
			continue
		}
		mod, ok := reg.LookupNative(name)
		if !ok || mod == nil {
			continue
		}
		add(name, modules.Operation{Source: "module", Name: name, Summary: mod.Description})
		for member, v := range mod.Exports {
			fn, ok := v.(*HostFunc)
			if !ok || fn == nil {
				continue
			}
			await := "await "
			if fn.IsSync() {
				await = ""
			}
			add(name, modules.Operation{
				Source: "function", Name: member, Summary: fn.Description(),
				Detail: fmt.Sprintf("%srequire(%q)[%q](...args)", await, name, member),
			})
		}
		if mod.Discover != nil {
			for _, op := range mod.Discover() {
				switch op.Source {
				case "builtin", "function", "module", "package":
					continue // reserved for the actual exports above
				}
				add(name, op)
			}
		}
	}
	slices.SortFunc(out, func(a, b modules.Capability) int {
		return strings.Compare(a.ID, b.ID)
	})
	return slices.CompactFunc(out, func(a, b modules.Capability) bool { return a.ID == b.ID })
}
