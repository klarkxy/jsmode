package engine

import (
	"github.com/dop251/goja"
	"github.com/klarkxy/doro/mode/internal/modules"
)

// Package metadata comes from the same off-loop snapshot as require.available.
// Never load a file to answer a help query.
func (m *moduleLoader) documentedPackage(name string) (modules.ModuleInfo, bool) {
	for _, info := range m.cachedPackages {
		if info.Name == name && info.Help != nil {
			return info, true
		}
	}
	return modules.ModuleInfo{}, false
}

// Match once after successful initialization, even when a subpath reached
// the entry first. Cache hits must not rebind help to reassigned properties.
func (m *moduleLoader) recordPackageHelp(vm *goja.Runtime, entry *modules.ResolvedModule, exports goja.Value) {
	for _, info := range m.cachedPackages {
		if info.Help != nil && info.Help.MatchesEntry(entry) {
			m.cache[entry.ID].packageHelp = info.Help
			if entry.Kind == modules.KindJS {
				m.bindPackageHelp(vm, info, exports)
			}
			return
		}
	}
}

func (m *moduleLoader) bindPackageHelp(vm *goja.Runtime, info modules.ModuleInfo, exports goja.Value) {
	obj, ok := exports.(*goja.Object)
	if !ok || isJSProxy(obj) {
		return
	}
	record := func(v goja.Value, label, summary, detail string) {
		fn, ok := v.(*goja.Object)
		if !ok || isJSProxy(fn) {
			return
		}
		if _, ok := goja.AssertFunction(fn); !ok {
			return
		}
		if _, exists := m.rt.lookupHostDoc(fn); !exists {
			m.rt.recordHostDoc(fn, hostDoc{Name: label, Description: summary, Detail: detail, Builtin: true})
		}
	}
	record(obj, info.Name, info.Description, info.Help.Detail)
	for member, detail := range info.Help.Members {
		desc := m.rt.safeOwnPropDesc(vm, obj, member)
		if desc.exists && !desc.isAccessor {
			record(desc.value, info.Name+"."+member, "", detail)
		}
	}
}
