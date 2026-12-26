package preset

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
)

// WindowChange describes one successful window mutation. A non-empty CWD
// denotes cd. Otherwise Key is the changed environment variable. Only explicit
// changes are reported, never a snapshot of the host process environment.
type WindowChange struct {
	CWD             string
	Key             string
	Value           string
	Deleted         bool
	CaseInsensitive bool
}

// A windowBinding belongs to a single VM. Locate the actual preset state on
// first use so a shared registry retains its original guard, scrubber, argv,
// callbacks and custom InitialEnv without rebuilding the preset or MCP bridge.
type windowBinding struct {
	mu      sync.Mutex
	state   *WindowState
	cwd     string
	env     map[string]string
	unset   []string
	changed func(WindowChange)
}

// BindWindow returns a context decorator for one physical VM. Reuse the
// decorator across turns and background work, never across VMs.
func BindWindow(cwd string, env map[string]string, unset []string, changed func(WindowChange)) func(context.Context) context.Context {
	b := &windowBinding{cwd: strings.TrimSpace(cwd), env: maps.Clone(env), unset: slices.Clone(unset), changed: changed}
	return func(ctx context.Context) context.Context {
		// Embedders may already supply a dedicated state for this call.
		if WindowStateFromContext(ctx) != nil {
			return ctx
		}
		return context.WithValue(ctx, windowStateCtxKey{}, b)
	}
}

func (b *windowBinding) currentCWD() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state != nil {
		return b.state.CWD()
	}
	return b.cwd
}

func (b *windowBinding) resolve(base *WindowState) *WindowState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state != nil {
		return b.state
	}

	base.mu.RLock()
	s := &WindowState{
		guard: base.guard, secrets: base.secrets, caseFold: base.caseFold,
		cwd: base.cwd, env: maps.Clone(base.env),
		argv: base.argv, stdin: base.stdin, onExit: base.onExit, onConsoleOutput: base.onConsoleOutput,
	}
	base.mu.RUnlock()
	// Capture must not perform filesystem I/O on the event loop. As with
	// WithCWD, the workspace guard resolves this path when it is used.
	if b.cwd != "" {
		s.cwd = b.cwd
	}
	for _, key := range b.unset {
		s.EnvDelete(key)
	}
	for _, key := range slices.Sorted(maps.Keys(b.env)) {
		// Use the same validation as process.env. An inadmissible override
		// (e.g. a reserved model key) must not enter the window or child env.
		_ = s.EnvSet(key, b.env[key])
	}
	s.changed = b.changed
	b.state = s
	b.env = nil
	b.unset = nil
	return s
}

// captureChildContext freezes both command lookup (PATH/PATHEXT) and the
// child's environment at exec.run invocation, before the worker goroutine
// starts. Later process.env or cd() statements only affect future commands.
func (w *workspace) captureChildContext(ctx context.Context) context.Context {
	ctx = w.withActiveCWD(ctx)
	s := w.activeState(ctx)
	s.mu.RLock()
	child := &WindowState{
		guard: s.guard, secrets: s.secrets, caseFold: s.caseFold,
		cwd: s.cwd, env: maps.Clone(s.env),
	}
	s.mu.RUnlock()
	return WithWindowState(ctx, child)
}
