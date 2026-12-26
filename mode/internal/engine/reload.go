package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dop251/goja"
	"github.com/klarkxy/doro/mode/internal/modules"
)

// Resolve through the same parent and package rules as require. An old binding
// pins both the virtual ID and the backing file. A new alias may address an
// already loaded module, but reload never performs a first initialization.
func (m *moduleLoader) reloadFrom(vm *goja.Runtime, key resolveKey) goja.Value {
	if m.published != nil {
		panic(vm.NewTypeError("require.reload() cannot be nested during reload"))
	}
	old := m.cache[m.resolvedIDs[key]]
	if old != nil {
		checkReloadable(vm, key.spec, old)
	}
	resolved, err := modules.Resolve(m.reg, key.fromID, key.fromPkgRoot, key.spec)
	if err != nil {
		panic(vm.NewGoError(fmt.Errorf("require.reload(%q): %w", key.spec, err)))
	}
	if resolved.Kind == modules.KindNative {
		panic(vm.NewTypeError("require.reload() does not support native module %q", key.spec))
	}
	if old == nil {
		old = m.cache[resolved.ID]
		if old == nil {
			panic(vm.NewTypeError("require.reload() needs an already loaded module: call require(%q) first", key.spec))
		}
		checkReloadable(vm, key.spec, old)
	}
	if old.id != resolved.ID || old.packageRoot != resolved.PackageRoot || old.origin != resolved.Origin {
		panic(vm.NewTypeError("require.reload(%q): module source changed", key.spec))
	}
	return m.replaceModule(vm, key, resolved, old)
}

func checkReloadable(vm *goja.Runtime, spec string, entry *cjsModule) {
	switch {
	case !entry.loaded:
		panic(vm.NewTypeError("require.reload(%q): module is still initializing", spec))
	case strings.HasPrefix(entry.id, "native:"):
		panic(vm.NewTypeError("require.reload() does not support native module %q", spec))
	case entry.origin == "":
		panic(vm.NewTypeError("require.reload(%q): source does not support reload (local modules only)", spec))
	}
}

// Initialization is synchronous on one event loop. Keep the published view
// intact while ordinary require calls use candidate maps for cycles and new
// dependencies. Shared JS objects and external effects are not transactional.
func (m *moduleLoader) replaceModule(vm *goja.Runtime, key resolveKey, resolved *modules.ResolvedModule, old *cjsModule) goja.Value {
	before := m.moduleCache
	m.published = &before
	m.moduleCache = moduleCache{
		cache:          maps.Clone(before.cache),
		loadedPackages: maps.Clone(before.loadedPackages),
		resolvedIDs:    maps.Clone(before.resolvedIDs),
		cycles:         slices.Clone(before.cycles),
		loadedCount:    before.loadedCount - 1,
		totalBytes:     before.totalBytes - old.sourceBytes,
	}
	// A candidate may bind new native exports and module-local require
	// functions. Discard their help metadata alongside the candidate on error.
	hostDocs, modDocs := m.rt.nativeHostDocs, m.rt.modDocs
	m.rt.nativeHostDocs = maps.Clone(hostDocs)
	m.rt.modDocs = maps.Clone(modDocs)
	committed := false
	defer func() {
		m.published = nil
		if !committed {
			m.moduleCache = before
			m.rt.nativeHostDocs, m.rt.modDocs = hostDocs, modDocs
		}
	}()

	exports := m.loadResolved(vm, key, resolved)
	m.forgetRequireDocs(old)
	committed = true
	return exports
}
