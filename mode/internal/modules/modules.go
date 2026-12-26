package modules

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
)

const (
	// DefaultMaxModuleDepth is the default maximum nested require() call depth per session.
	DefaultMaxModuleDepth = 64

	// DefaultMaxModules is the default maximum number of distinct modules loaded per session.
	DefaultMaxModules = 512

	// DefaultMaxTotalBytes is the default maximum total source bytes loaded across all modules in a session (32 MiB).
	DefaultMaxTotalBytes = 32 * 1024 * 1024
)

var (
	// ErrModuleNotFound indicates that a requested module or virtual file is not registered.
	ErrModuleNotFound = errors.New("module not found")

	// ErrInvalidModuleName indicates an empty or malformed registered module name.
	ErrInvalidModuleName = errors.New("invalid module name")

	// ErrInvalidSpecifier indicates a forbidden or malformed require() specifier
	// (such as host OS paths, drive letters, UNC paths, or package-escaping traversals).
	ErrInvalidSpecifier = errors.New("invalid module specifier")

	// ErrModuleLimitExceeded indicates that a module loading limit (depth, count, or total bytes) was exceeded.
	ErrModuleLimitExceeded = errors.New("module limit exceeded")

	// ErrUnsupportedFormat indicates an unsupported module format such as ESM (.mjs / "type":"module") or native addons (.node).
	ErrUnsupportedFormat = errors.New("unsupported module format")

	// ErrSubpathNotExported indicates that a package's package.json "exports" blocks the requested subpath or lacks a CommonJS entry.
	ErrSubpathNotExported = errors.New("package subpath is not exported for CommonJS")
)

// Limits bounds CommonJS module loading within a single session.
// Zero or negative values fall back to the corresponding DefaultMax* constant.
type Limits struct {
	MaxDepth      int
	MaxModules    int
	MaxTotalBytes int
}

// Normalize returns a copy of l with zero/negative fields replaced by defaults.
func (l Limits) Normalize() Limits {
	if l.MaxDepth <= 0 {
		l.MaxDepth = DefaultMaxModuleDepth
	}
	if l.MaxModules <= 0 {
		l.MaxModules = DefaultMaxModules
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = DefaultMaxTotalBytes
	}
	return l
}

// SourceLoader resolves virtual CommonJS source files without direct host filesystem access.
// Implementations must return ErrModuleNotFound when a virtual path does not exist.
type SourceLoader interface {
	Load(virtualPath string) ([]byte, error)
}

// OriginLoader is an optional SourceLoader or Registry extension. A non-empty
// origin opts a file into explicit reload. It must identify the same source
// across edits, and distinguish different backing files for one virtual path.
// The origin is opaque to the engine and is never exposed to JavaScript.
type OriginLoader interface {
	LoadSourceWithOrigin(virtualPath string) (source []byte, origin string, err error)
}

// LoadSourceWithOrigin preserves the source identity across registry overlays.
// Legacy registries can still load files but cannot opt them into reload.
func LoadSourceWithOrigin(reg Registry, virtualPath string) ([]byte, string, error) {
	if reg == nil {
		return nil, "", ErrModuleNotFound
	}
	// Keep the origin method private on StaticRegistry. Otherwise embedding
	// it would silently opt legacy LoadSource overrides into origin dispatch.
	if r, ok := reg.(*StaticRegistry); ok {
		return r.loadSourceWithOrigin(virtualPath)
	}
	if loader, ok := reg.(OriginLoader); ok {
		return loader.LoadSourceWithOrigin(virtualPath)
	}
	src, err := reg.LoadSource(virtualPath)
	return src, "", err
}

// SourceLoaderFunc adapts a function to the SourceLoader interface.
type SourceLoaderFunc func(virtualPath string) ([]byte, error)

// Load invokes f(virtualPath).
func (f SourceLoaderFunc) Load(virtualPath string) ([]byte, error) {
	return f(virtualPath)
}

// NativeModule describes a host-registered module with Go-typed exports.
// Values in Exports must be plain Go values or HostFuncs (never goja types).
type NativeModule struct {
	Name        string
	Description string
	Exports     map[string]any
	// Discover returns current, public operation metadata for this module.
	// The host supplies an in-memory snapshot. It must never perform I/O,
	// initialize a module or invoke a business operation on the JS loop.
	Discover func() []Operation
}

// ModuleInfo describes a module exposed by a Registry for introspection
// (such as help() and require.available()). It never contains host OS paths.
type ModuleInfo struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // "native" or "package"
	Description string `json:"description,omitempty"`
}

// Registry defines the controlled CommonJS module boundary consumed by the engine.
type Registry interface {
	LookupNative(name string) (*NativeModule, bool)
	LoadSource(virtualPath string) ([]byte, error)
	ListNative() []string
}

// AvailableLister is an optional Registry extension that reports all loadable
// native modules and virtual packages (without leaking host filesystem paths).
type AvailableLister interface {
	ListAvailable() []ModuleInfo
}

// PackageLister is an optional SourceLoader extension that advertises virtual
// package names loadable via require("<pkg>") without exposing host OS paths.
type PackageLister interface {
	ListPackages() []string
}

// StaticRegistry is a concurrency-safe in-memory Registry implementation.
// It never touches the host OS filesystem unless a caller explicitly supplies a SourceLoader.
// Importantly, LoadSource never holds StaticRegistry's mutex while invoking an external SourceLoader,
// so a blocking loader in one session cannot stall another session.
type StaticRegistry struct {
	mu              sync.RWMutex
	initHostContext func(context.Context)
	native          map[string]NativeModule
	sources         map[string][]byte
	loader          SourceLoader
}

// NewStaticRegistry creates an empty StaticRegistry with an optional virtual SourceLoader.
func NewStaticRegistry(loader SourceLoader) *StaticRegistry {
	return &StaticRegistry{
		native:  make(map[string]NativeModule),
		sources: make(map[string][]byte),
		loader:  loader,
	}
}

// SetHostContextInitializer installs an optional Go-side initializer for
// the registry's shared host state. It is never exposed as a JS export.
func (r *StaticRegistry) SetHostContextInitializer(init func(context.Context)) {
	r.mu.Lock()
	r.initHostContext = init
	r.mu.Unlock()
}

// HostContextInitializer snapshots the initializer when binding a VM.
func (r *StaticRegistry) HostContextInitializer() func(context.Context) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.initHostContext
}

// RegisterNative registers or replaces a host-provided native module by name.
func (r *StaticRegistry) RegisterNative(name string, exports map[string]any) error {
	return r.RegisterNativeWithDescription(name, "", exports)
}

// RegisterNativeWithDescription registers or replaces a host-provided native module
// along with a concise one-line description surfaced by help().
func (r *StaticRegistry) RegisterNativeWithDescription(name, description string, exports map[string]any) error {
	return r.RegisterModule(NativeModule{Name: name, Description: description, Exports: exports})
}

// RegisterModule atomically replaces the exports and discovery metadata together.
func (r *StaticRegistry) RegisterModule(m NativeModule) error {
	m.Name = strings.TrimSpace(m.Name)
	if !isValidRegisteredName(m.Name) {
		return fmt.Errorf("%w: %q", ErrInvalidModuleName, m.Name)
	}
	m.Description = strings.TrimSpace(m.Description)
	if m.Exports == nil {
		m.Exports = map[string]any{}
	} else {
		m.Exports = maps.Clone(m.Exports)
	}
	r.mu.Lock()
	r.native[m.Name] = m
	r.mu.Unlock()
	return nil
}

// RegisterSource registers an in-memory virtual source file at virtualPath (e.g. "/node_modules/mod-a/index.js").
func (r *StaticRegistry) RegisterSource(virtualPath string, source []byte) error {
	cleaned, err := cleanRegisteredVirtualPath(virtualPath)
	if err != nil {
		return err
	}
	copied := make([]byte, len(source))
	copy(copied, source)

	r.mu.Lock()
	r.sources[cleaned] = copied
	r.mu.Unlock()
	return nil
}

// RegisterPackage registers a virtual CommonJS package under /node_modules/<pkgName>/
// with relative file paths (such as "package.json", "index.js", "lib/helper.js").
func (r *StaticRegistry) RegisterPackage(pkgName string, files map[string]string) error {
	pkgName = strings.TrimSpace(pkgName)
	if !isValidPackageName(pkgName) {
		return fmt.Errorf("%w: %q", ErrInvalidModuleName, pkgName)
	}
	pkgRoot := "/node_modules/" + pkgName

	prepared := make(map[string][]byte, len(files))
	for rel, content := range files {
		if strings.ContainsRune(rel, '\x00') || strings.Contains(rel, `\`) || hasDrivePrefix(rel) || strings.HasPrefix(rel, "/") {
			return fmt.Errorf("%w: invalid package file path %q", ErrInvalidSpecifier, rel)
		}
		joined, err := joinWithinRoot(pkgRoot, pkgRoot, rel)
		if err != nil || joined == pkgRoot {
			return fmt.Errorf("%w: package file %q escapes package %q", ErrInvalidSpecifier, rel, pkgName)
		}
		prepared[joined] = []byte(content)
	}

	r.mu.Lock()
	for p, b := range prepared {
		r.sources[p] = b
	}
	r.mu.Unlock()
	return nil
}

// LookupNative returns a shallow copy of the registered native module's exports.
func (r *StaticRegistry) LookupNative(name string) (*NativeModule, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	m, ok := r.native[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	m.Exports = maps.Clone(m.Exports)
	return &m, true
}

// LoadSource loads virtual CommonJS source bytes from registered in-memory sources
// or, on miss, via the configured SourceLoader WITHOUT holding StaticRegistry's lock.
func (r *StaticRegistry) LoadSource(virtualPath string) ([]byte, error) {
	src, _, err := r.loadSourceWithOrigin(virtualPath)
	return src, err
}

// loadSourceWithOrigin only forwards reload support for an actual loader hit.
// An in-memory source shadowing a local file is still an in-memory source.
func (r *StaticRegistry) loadSourceWithOrigin(virtualPath string) ([]byte, string, error) {
	if r == nil {
		return nil, "", ErrModuleNotFound
	}
	cleaned, err := cleanRegisteredVirtualPath(virtualPath)
	if err != nil {
		return nil, "", err
	}

	r.mu.RLock()
	if src, ok := r.sources[cleaned]; ok {
		copied := make([]byte, len(src))
		copy(copied, src)
		r.mu.RUnlock()
		return copied, "", nil
	}
	loader := r.loader
	r.mu.RUnlock()

	if loader == nil {
		return nil, "", ErrModuleNotFound
	}
	if withOrigin, ok := loader.(OriginLoader); ok {
		return withOrigin.LoadSourceWithOrigin(cleaned)
	}
	src, err := loader.Load(cleaned)
	return src, "", err
}

// ListNative returns the sorted names of all registered native modules.
func (r *StaticRegistry) ListNative() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.native))
	for name := range r.native {
		names = append(names, name)
	}
	r.mu.RUnlock()
	slices.Sort(names)
	return names
}

// ListSourcePackages reports names provided solely by the loader. A native
// or in-memory package owns its name in the registry. ListAvailable resolves
// those packages separately, including their export and fallback rules.
func (r *StaticRegistry) ListSourcePackages() []string {
	if r == nil {
		return nil
	}
	return r.listSourcePackages(nil)
}

// A bounded loader supplies one synchronous probe for the entire listing.
// prepare checks memory candidates first and returns the directory filter.
type packageScanner interface {
	ListPackagesWithProbe(prepare func(SourceLoader) func(string) bool) []string
}

// When available is non-nil, also collect native and memory packages for
// ListAvailable. Both lists must agree on ownership before any directory I/O.
func (r *StaticRegistry) listSourcePackages(available map[string]ModuleInfo) []string {
	pl, _ := r.loader.(PackageLister)
	if pl == nil && available == nil {
		return nil
	}
	scanner, bounded := pl.(packageScanner)
	var candidates []string
	var view *StaticRegistry
	if bounded {
		view = NewStaticRegistry(nil)
	}
	r.mu.RLock()
	owned := make(map[string]bool, len(r.native))
	for name, m := range r.native {
		owned[name] = true
		if available != nil {
			available[name] = ModuleInfo{Name: name, Kind: "native", Description: m.Description}
		}
	}
	for vp, src := range r.sources {
		if bounded {
			// Registrations replace immutable bytes. Only manifests need
			// contents during resolution. Other files need just a hit.
			if !strings.HasSuffix(vp, "/package.json") {
				src = nil
			}
			view.sources[vp] = src
		}
		if name, ok := virtualPackageNameFromPath(vp); ok {
			if available != nil && !owned[name] {
				candidates = append(candidates, name)
			}
			owned[name] = true
		}
	}
	r.mu.RUnlock()

	verifyMemory := func(reg *StaticRegistry) {
		for _, name := range candidates {
			if reg.CanResolvePackage(name) {
				available[name] = ModuleInfo{Name: name, Kind: "package"}
			}
		}
	}
	include := func(name string) bool { return !owned[name] && isValidPackageName(name) }
	var raw []string
	if bounded {
		// Make budget exhaustion independent of map iteration order.
		slices.Sort(candidates)
		raw = scanner.ListPackagesWithProbe(func(probe SourceLoader) func(string) bool {
			view.loader = probe
			verifyMemory(view)
			return func(name string) bool { return include(name) && view.CanResolvePackage(name) }
		})
	} else {
		verifyMemory(r)
		if filtered, ok := pl.(interface {
			ListPackagesMatching(func(string) bool) []string
		}); ok {
			raw = filtered.ListPackagesMatching(include)
		} else if pl != nil {
			raw = pl.ListPackages()
		}
	}
	var names []string
	for _, candidate := range raw {
		if name := strings.TrimSpace(candidate); include(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// CanResolvePackage checks a top-level require without initializing the module.
// Resolution can call the source loader, including for package.json metadata.
func (r *StaticRegistry) CanResolvePackage(name string) bool {
	if r == nil || !isValidPackageName(name) || name != strings.TrimSpace(name) {
		return false
	}
	_, err := Resolve(r, "", "", name)
	return err == nil
}

// ListAvailable returns the sorted list of all loadable native modules and virtual
// packages registered in this registry (never exposing host OS filesystem paths).
// Directory scans may omit packages when their discovery budget is exhausted.
func (r *StaticRegistry) ListAvailable() []ModuleInfo {
	if r == nil {
		return nil
	}
	seen := make(map[string]ModuleInfo)
	for _, name := range r.listSourcePackages(seen) {
		seen[name] = ModuleInfo{Name: name, Kind: "package"}
	}

	out := make([]ModuleInfo, 0, len(seen))
	for _, info := range seen {
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b ModuleInfo) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func virtualPackageNameFromPath(vp string) (string, bool) {
	const prefix = "/node_modules/"
	if !strings.HasPrefix(vp, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(vp, prefix)
	parts := strings.Split(rest, "/")
	if len(parts) == 1 {
		// Support single-file virtual modules like /node_modules/foo.js or /node_modules/foo.json.
		file := parts[0]
		for _, ext := range []string{".js", ".cjs", ".json"} {
			if strings.HasSuffix(file, ext) {
				pkg := strings.TrimSuffix(file, ext)
				return pkg, isValidPackageName(pkg)
			}
		}
		return "", false
	}
	if strings.HasPrefix(parts[0], "@") {
		if len(parts) == 2 {
			file := parts[1]
			for _, ext := range []string{".js", ".cjs", ".json"} {
				if strings.HasSuffix(file, ext) {
					pkg := parts[0] + "/" + strings.TrimSuffix(file, ext)
					return pkg, isValidPackageName(pkg)
				}
			}
			return "", false
		}
		pkg := parts[0] + "/" + parts[1]
		return pkg, isValidPackageName(pkg)
	}
	return parts[0], isValidPackageName(parts[0])
}

// ResolveVirtualPath resolves a CommonJS path in pure POSIX virtual space rooted at "/".
// It normalizes backslashes and clamps ".." segments at "/" so paths cannot escape the virtual root.
func ResolveVirtualPath(base, target string) string {
	target = strings.ReplaceAll(target, `\`, `/`)
	base = strings.ReplaceAll(base, `\`, `/`)
	if path.IsAbs(target) {
		return path.Clean(target)
	}
	if base == "" || base == "." {
		return path.Clean("/" + target)
	}
	return path.Clean("/" + path.Join(base, target))
}

func isValidRegisteredName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "/") ||
		strings.Contains(name, `\`) || strings.Contains(name, `:`) ||
		strings.ContainsRune(name, '\x00') || hasDrivePrefix(name) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func isValidPackageName(name string) bool {
	if !isValidRegisteredName(name) {
		return false
	}
	parts := strings.Split(name, "/")
	if strings.HasPrefix(name, "@") {
		return len(parts) == 2 && len(parts[0]) > 1 && len(parts[1]) > 0
	}
	return len(parts) == 1
}

func cleanRegisteredVirtualPath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, '\x00') || strings.Contains(p, `\`) || hasDrivePrefix(p) || strings.HasPrefix(p, "//") {
		return "", fmt.Errorf("%w: %q", ErrInvalidSpecifier, p)
	}
	// Reject any ".." segment escaping "/"
	rel := strings.TrimPrefix(p, "/")
	joined, err := joinWithinRoot("/", "/", rel)
	if err != nil || joined == "/" {
		return "", fmt.Errorf("%w: %q", ErrInvalidSpecifier, p)
	}
	return joined, nil
}
