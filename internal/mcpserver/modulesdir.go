package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode/utf16"

	"github.com/klarkxy/doro/internal/preset"
	"github.com/klarkxy/doro/mode"
)

const (
	maxModuleFileBytes    = mode.DefaultMaxTotalBytes + 1
	maxScannedModuleNames = 64
)

// ListPackages checks the same read rules as Load, including before scanning
// a scoped package or the optional node_modules directory.
func (l *dirSourceLoader) ListPackages() []string {
	realRoot := l.realRoot
	if st, err := os.Stat(realRoot); err != nil || !os.SameFile(l.rootInfo, st) {
		return nil
	}
	if _, ok := l.allowedPath(realRoot); !ok {
		return nil
	}

	// Validate names in require order, including shadowing across both
	// layouts. Only package manifests need their contents read for discovery.
	reg := mode.NewStaticRegistry(mode.SourceLoaderFunc(func(p string) ([]byte, error) {
		src, _, err := l.load(p, true)
		return src, err
	}))
	seen := make(map[string]struct{})
	var names []string
	add := func(spec string) {
		if len(names) >= maxScannedModuleNames || spec == "" {
			return
		}
		if _, dup := seen[spec]; dup {
			return
		}
		seen[spec] = struct{}{}
		if reg.CanResolvePackage(spec) {
			names = append(names, spec)
		}
	}

	scanContainer := func(container string, allowRootFiles bool) {
		entries, err := os.ReadDir(container)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if len(names) >= maxScannedModuleNames {
				return
			}
			name := entry.Name()
			if name == "" || strings.HasPrefix(name, ".") || name == "node_modules" {
				continue
			}
			full := filepath.Join(container, name)
			resolved, ok := l.allowedPath(full)
			if !ok {
				continue
			}
			st, err := os.Stat(resolved)
			if err != nil {
				continue
			}
			if st.IsDir() {
				if strings.HasPrefix(name, "@") {
					scopedEntries, err := os.ReadDir(resolved)
					if err != nil {
						continue
					}
					for _, se := range scopedEntries {
						if len(names) >= maxScannedModuleNames {
							return
						}
						sname := se.Name()
						if sname == "" || strings.HasPrefix(sname, ".") {
							continue
						}
						sFull := filepath.Join(resolved, sname)
						sRes, ok := l.allowedPath(sFull)
						if !ok {
							continue
						}
						if sst, err := os.Stat(sRes); err == nil && sst.IsDir() {
							add(name + "/" + sname)
						}
					}
					continue
				}
				add(name)
				continue
			}
			if allowRootFiles && st.Mode().IsRegular() {
				switch {
				case strings.HasSuffix(name, ".js"):
					add(strings.TrimSuffix(name, ".js"))
				case strings.HasSuffix(name, ".cjs"):
					add(strings.TrimSuffix(name, ".cjs"))
				case strings.HasSuffix(name, ".json") && name != "package.json":
					add(strings.TrimSuffix(name, ".json"))
				}
			}
		}
	}

	scanContainer(realRoot, true)
	nmDir := filepath.Join(realRoot, "node_modules")
	if nmRes, ok := l.allowedPath(nmDir); ok {
		if st, err := os.Stat(nmRes); err == nil && st.IsDir() {
			scanContainer(nmRes, false)
		}
	}

	slices.Sort(names)
	return names
}

type dirSourceLoader struct {
	realRoot string
	rootInfo os.FileInfo
	guard    *preset.PathGuard
}

func (l *dirSourceLoader) Load(virtualPath string) ([]byte, error) {
	src, _, err := l.LoadSourceWithOrigin(virtualPath)
	return src, err
}

// NewDirSourceLoader validates dir and returns a read-only virtual CommonJS
// SourceLoader (also implementing mode.PackageLister) confined to dir. Host OS
// paths are never exposed in virtual IDs or errors, and symlinks escaping dir
// are strictly rejected.
func NewDirSourceLoader(dir string) (mode.SourceLoader, error) {
	return NewGuardedDirSourceLoader(dir, preset.PathGuardConfig{})
}

// NewGuardedDirSourceLoader treats the explicitly mounted directory as its
// own read boundary, independently of the current window's mutable cwd.
func NewGuardedDirSourceLoader(dir string, cfg preset.PathGuardConfig) (mode.SourceLoader, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("modules-dir path is empty")
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve modules-dir: %w", err)
	}
	info, err := os.Stat(absDir)
	if err != nil {
		return nil, fmt.Errorf("stat modules-dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("modules-dir is not a directory")
	}
	realRoot, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return nil, fmt.Errorf("evaluate modules-dir symlinks: %w", err)
	}

	guard, err := preset.NewPathGuard([]string{realRoot}, true, cfg)
	if err != nil {
		return nil, err
	}
	return &dirSourceLoader{realRoot: realRoot, rootInfo: info, guard: guard}, nil
}

// NewDirModuleRegistry mounts a host local directory as a read-only virtual
// CommonJS module registry. Scripts can only require modules inside dir;
// host OS paths are never exposed in virtual IDs or errors, and symlinks
// escaping dir are strictly rejected.
func NewDirModuleRegistry(dir string) (*mode.StaticRegistry, error) {
	loader, err := NewDirSourceLoader(dir)
	if err != nil {
		return nil, err
	}
	return mode.NewStaticRegistry(loader), nil
}

// LoadSourceWithOrigin distinguishes the two layouts even when they share a
// virtual ID. Pin the resolved path too, so retargeting an in-tree link is a
// source change, while an editor replacing the file at the same path is fine.
func (l *dirSourceLoader) LoadSourceWithOrigin(virtualPath string) ([]byte, string, error) {
	return l.load(virtualPath, false)
}

func (l *dirSourceLoader) load(virtualPath string, probe bool) ([]byte, string, error) {
	rel := strings.TrimPrefix(virtualPath, "/")
	if !fs.ValidPath(rel) || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\\:\x00") {
		return nil, "", fmt.Errorf("%w: %q", mode.ErrInvalidSpecifier, virtualPath)
	}
	candidates := []string{rel}
	if trimmed, ok := strings.CutPrefix(rel, "node_modules/"); ok && trimmed != "" {
		candidates = append(candidates, trimmed)
	}
	for _, name := range candidates {
		cand := filepath.Join(l.realRoot, filepath.FromSlash(name))
		if !isWithinDir(l.realRoot, cand) {
			return nil, "", fmt.Errorf("%w: %q", mode.ErrInvalidSpecifier, virtualPath)
		}
		// A regular file may be probed as a package directory first.
		if _, err := os.Lstat(cand); err != nil {
			if missingModuleCandidate(cand, err) {
				continue
			}
			return nil, "", deniedModuleRead(virtualPath)
		}
		resolved, ok := l.allowedPath(cand)
		if !ok {
			return nil, "", deniedModuleRead(virtualPath)
		}
		target, err := filepath.Rel(l.realRoot, resolved)
		if err != nil || !filepath.IsLocal(target) {
			return nil, "", deniedModuleRead(virtualPath)
		}
		src, err := l.readFile(target, virtualPath, probe)
		if errors.Is(err, mode.ErrModuleNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return src, name + "\x00" + filepath.ToSlash(target), nil
	}
	return nil, "", mode.ErrModuleNotFound
}

// Extension probes can exceed the filesystem's component limit even
// when the package directory itself is valid. Never retry on permission errors.
func missingModuleCandidate(name string, err error) bool {
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) {
		return true
	}
	// NTFS also reports ERROR_INVALID_NAME for a component over 255 UTF-16 units.
	const invalidName = syscall.Errno(123)
	return runtime.GOOS == "windows" && errors.Is(err, invalidName) && len(utf16.Encode([]rune(filepath.Base(name)))) > 255
}

func (l *dirSourceLoader) allowedPath(candidate string) (string, bool) {
	resolved, display, hops, err := l.guard.ResolvePathWithHopsCtx(context.Background(), candidate, true)
	if err != nil || !isWithinDir(l.realRoot, resolved) {
		return "", false
	}
	err = l.guard.CheckOperationWithHops(preset.PathOpRead, candidate, resolved, display, hops)
	return resolved, err == nil
}

// Never propagate OS errors or guard configuration (including absolute paths)
// to the VM. A denied read is terminal, not a reason to try the other layout.
func deniedModuleRead(virtualPath string) error {
	return fmt.Errorf("%w: access denied reading module %q", mode.ErrInvalidSpecifier, virtualPath)
}

func (l *dirSourceLoader) readFile(target, virtualPath string, probe bool) ([]byte, error) {
	root, err := os.OpenRoot(l.realRoot)
	if err != nil {
		return nil, deniedModuleRead(virtualPath)
	}
	defer root.Close()
	if st, err := root.Stat("."); err != nil || !os.SameFile(l.rootInfo, st) {
		return nil, deniedModuleRead(virtualPath)
	}
	info, err := root.Stat(target)
	if err != nil {
		return nil, deniedModuleRead(virtualPath)
	}
	if !info.Mode().IsRegular() {
		return nil, mode.ErrModuleNotFound
	}
	if info.Size() > int64(maxModuleFileBytes) {
		return nil, fmt.Errorf("%w: module file %q exceeds maximum allowed file size", mode.ErrModuleLimitExceeded, virtualPath)
	}
	f, err := root.Open(target)
	if err != nil {
		return nil, deniedModuleRead(virtualPath)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return nil, deniedModuleRead(virtualPath)
	}
	if probe && !strings.HasSuffix(virtualPath, "/package.json") {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxModuleFileBytes)+1))
	if err != nil {
		return nil, deniedModuleRead(virtualPath)
	}
	if len(data) > maxModuleFileBytes {
		return nil, fmt.Errorf("%w: module file %q exceeds maximum allowed file size", mode.ErrModuleLimitExceeded, virtualPath)
	}
	return data, nil
}

func isWithinDir(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
