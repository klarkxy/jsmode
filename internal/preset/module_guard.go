package preset

import (
	"errors"
	"path/filepath"
)

// ModuleReadGuard checks module paths resolved by the host's confined reader.
// It never opens a module or grants filesystem access to the mount.
type ModuleReadGuard struct {
	guard *PathGuard
}

// NewModuleReadGuard validates the session's workspaces. The host already
// validated and pinned mountRoot at startup. Use its canonical spelling only
// as a fallback for relative rules, even while the mount is unavailable.
func NewModuleReadGuard(workDirs []string, mountRoot string, cfg PathGuardConfig) (*ModuleReadGuard, error) {
	if !filepath.IsAbs(mountRoot) {
		return nil, errors.New("module mount root must be absolute")
	}
	roots, err := resolveWorkspaceRoots(workDirs, false)
	if err != nil {
		return nil, err
	}
	return &ModuleReadGuard{guard: newPathGuard(append(roots, mountRoot), false, cfg)}, nil
}

// Check applies read rules to the original path, canonical target and link hops.
func (g *ModuleReadGuard) Check(rawPath, target, displayPath string, hops []string) error {
	return g.guard.CheckOperationWithHops(PathOpRead, rawPath, target, displayPath, hops)
}
