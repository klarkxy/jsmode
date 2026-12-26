package mcpserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
