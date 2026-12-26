package preset

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestModuleReadGuardRootValidation(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	workspace, err := filepath.EvalSymlinks(wd)
	if err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(workspace, "unavailable")
	cfg := PathGuardConfig{ProtectedPaths: []string{"vendor/blocked"}}
	if _, err := NewModuleReadGuard([]string{workspace, mount}, mount, cfg); err == nil {
		t.Fatal("explicit workspace equal to unavailable mount was not validated")
	}
	if _, err := NewModuleReadGuard(nil, "relative", cfg); err == nil {
		t.Fatal("relative mount accepted")
	}
	// A standalone mount has no implicit process workspace, even when
	// the process happens to be running in the mount's parent directory.
	guard, err := NewModuleReadGuard([]string{" "}, mount, cfg)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(mount, "vendor", "blocked", "index.js")
	if err := guard.Check(file, file, "index.js", nil); !errors.Is(err, ErrPathGuardDenied) {
		t.Fatalf("missing mount-relative protection: %v", err)
	}
	// The regular filesystem guard still defaults to the current directory
	// and requires every configured workspace to exist.
	regular, err := NewPathGuard(nil, true, cfg)
	if err != nil || canonicalPathKey(regular.PrimaryRoot()) != canonicalPathKey(workspace) {
		t.Fatalf("default workspace: %v, %v", regular, err)
	}
	if _, err := NewPathGuard([]string{mount}, false, cfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing filesystem root: %v", err)
	}
}
