package mcpserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/klarkxy/doro/internal/preset"
	"github.com/klarkxy/doro/mode"
)

func writeLocalModule(t *testing.T, root, name, source string) string {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestDirPackagesFollowCommonJSBeforeLimit(t *testing.T) {
	root := t.TempDir()
	for i := range maxScannedModuleNames {
		name := fmt.Sprintf("a%02d", i)
		writeLocalModule(t, root, name+".js", "protected")
		writeLocalModule(t, root, name+".cjs", "shadowed")
	}
	writeLocalModule(t, root, "broken/package.json", "{")
	writeLocalModule(t, root, "broken/index.js", "shadowed")
	writeLocalModule(t, root, "@scope/pkg/package.json", `{"exports":"./private.js"}`)
	writeLocalModule(t, root, "@scope/pkg/private.js", "protected")
	writeLocalModule(t, root, "@scope/pkg/index.js", "shadowed")
	writeLocalModule(t, root, "node_modules/main/package.json", `{"main":"./entry.cjs"}`)
	writeLocalModule(t, root, "node_modules/main/entry.cjs", "throw new Error()")
	writeLocalModule(t, root, "z.json", "{}")
	loader, err := NewGuardedDirSourceLoader(root, preset.PathGuardConfig{
		ProtectedPaths: []string{"a*.js", "private.js"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if names := loader.(mode.PackageLister).ListPackages(); !slices.Equal(names, []string{"main", "z"}) {
		t.Fatalf("unexpected package list: %v", names)
	}
}

func TestDirPackageLongNameFallsBackToIndex(t *testing.T) {
	root := t.TempDir()
	name := strings.Repeat("x", 255)
	if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
		t.Skipf("filesystem does not support 255-character names: %v", err)
	}
	writeLocalModule(t, root, name+"/index.js", "module.exports = 42")
	reg, err := NewDirModuleRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.LoadSource("/node_modules/" + name + ".js"); !errors.Is(err, mode.ErrModuleNotFound) {
		t.Fatalf("overlong extension probe: %v", err)
	}
	if names := reg.ListSourcePackages(); !slices.Equal(names, []string{name}) || !reg.CanResolvePackage(name) {
		t.Fatalf("index not discovered: %v", names)
	}
}

func TestDirSourceFollowsLinkComponentsInOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink target semantics")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real/child"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLocalModule(t, root, "real/value.js", "correct")
	writeLocalModule(t, root, "value.js", "wrong")
	for name, target := range map[string]string{
		"jump":        "real/child",
		"entry.js":    "jump/../value.js",
		"absolute.js": root + "/jump/../value.js",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := NewDirModuleRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"entry.js", "absolute.js"} {
		src, origin, err := mode.LoadSourceWithOrigin(reg, "/node_modules/"+name)
		if err != nil || string(src) != "correct" || origin != name+"\x00real/value.js" {
			t.Errorf("%s: source=%q origin=%q err=%v", name, src, origin, err)
		}
	}
	if err := os.Symlink("real", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("alias/value.js", filepath.Join(root, "via.js")); err != nil {
		t.Fatal(err)
	}
	for rule, entry := range map[string]string{
		"jump": "entry.js", "real/child": "entry.js", "real/value.js": "entry.js", "alias/value.js": "via.js",
	} {
		loader, err := NewGuardedDirSourceLoader(root, preset.PathGuardConfig{ProtectedPaths: []string{rule}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loader.Load("/node_modules/" + entry); !errors.Is(err, mode.ErrInvalidSpecifier) {
			t.Errorf("ignored protection on %s: %v", rule, err)
		}
	}
}

func TestDirSourceRejectsLinkLeavingAndReenteringMount(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "mount")
	writeLocalModule(t, root, "ok.js", "ok")
	if err := os.Symlink(root, filepath.Join(parent, "back")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}
	if err := os.Symlink(filepath.Join(parent, "back", "ok.js"), filepath.Join(root, "outside.js")); err != nil {
		t.Fatal(err)
	}
	reg, err := NewDirModuleRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.LoadSource("/node_modules/outside.js"); !errors.Is(err, mode.ErrInvalidSpecifier) {
		t.Errorf("expected denial at intermediate link: %v", err)
	}
	if names := reg.ListSourcePackages(); !slices.Equal(names, []string{"ok"}) {
		t.Errorf("unexpected packages: %v", names)
	}
}

func TestDirPackageScanRejectsReplacedRoot(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "mount")
	writeLocalModule(t, dir, "old.js", "old")
	loader, err := NewDirSourceLoader(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := loader.(*dirSourceLoader)
	root, err := l.openRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Replace the path deterministically between opening the scan and listing.
	if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("open directory cannot be renamed: %v", err)
		}
		t.Fatal(err)
	}
	writeLocalModule(t, dir, "node_modules/@scope/new/index.js", "new")
	if src, _, err := l.load(root, "/node_modules/old.js", false); err != nil || string(src) != "old" {
		t.Fatalf("scan handle lost original source: %q, %v", src, err)
	}
	if names := l.listPackages(root); len(names) != 0 {
		t.Fatalf("stale scan returned %v", names)
	}
	if names := l.ListPackages(); len(names) != 0 {
		t.Fatalf("new scan accepted replaced directory: %v", names)
	}
	if _, err := l.Load("/node_modules/@scope/new/index.js"); !errors.Is(err, mode.ErrInvalidSpecifier) {
		t.Fatalf("replaced directory accepted: %v", err)
	}
}

func TestDirSourceOriginAndGuard(t *testing.T) {
	root := t.TempDir()
	writeLocalModule(t, root, "same.js", "direct")
	writeLocalModule(t, root, "hidden.js", "hidden")
	writeLocalModule(t, root, "blocked/index.js", "hidden")
	writeLocalModule(t, root, "node_modules/guarded.js", "protected")
	writeLocalModule(t, root, "guarded.js", "do not fall back")
	loader, err := NewGuardedDirSourceLoader(root, preset.PathGuardConfig{
		ProtectedPaths: []string{"hidden.js", "blocked/index.js", filepath.Join(root, "node_modules", "guarded.js")},
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := mode.NewStaticRegistry(loader)
	if names := reg.ListSourcePackages(); !slices.Equal(names, []string{"same"}) {
		t.Fatalf("unexpected local packages: %v", names)
	}
	for _, name := range []string{"hidden.js", "blocked/index.js", "guarded.js", "../outside.js", "C:/abs.js", `..\\escape.js`} {
		if data, err := loader.Load("/node_modules/" + name); !errors.Is(err, mode.ErrInvalidSpecifier) || data != nil || strings.Contains(err.Error(), root) {
			t.Errorf("%q: data=%q err=%v", name, data, err)
		}
	}

	origin := func(want string) string {
		t.Helper()
		data, id, err := mode.LoadSourceWithOrigin(reg, "/node_modules/same.js")
		if err != nil || string(data) != want || id == "" {
			t.Fatalf("load %s: %q %q %v", want, data, id, err)
		}
		return id
	}
	first := origin("direct")
	writeLocalModule(t, root, "same.js", "updated")
	if origin("updated") != first {
		t.Fatal("editing the same file changed the origin")
	}
	writeLocalModule(t, root, "node_modules/same.js", "shadow")
	if origin("shadow") == first {
		t.Fatal("different layouts shared a reload identity")
	}
}
