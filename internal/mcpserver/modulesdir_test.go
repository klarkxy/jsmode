package mcpserver

import (
	"errors"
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
	if names := reg.ListSourcePackages(); !slices.Contains(names, "same") || slices.Contains(names, "hidden") || slices.Contains(names, "blocked") {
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
