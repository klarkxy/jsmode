package host

import (
	"context"
	"slices"
	"strings"

	"github.com/klarkxy/doro/internal/preset"
	"github.com/klarkxy/doro/mode"
)

// BindWindow scopes a shared preset registry to this VM generation. Both
// foreground HostFuncs and timers see the same state, even across submissions.
func (spec VMSpec) BindWindow(opts *mode.Options) {
	bind := preset.BindWindow(spec.CWD, spec.Env, spec.UnsetEnv, spec.onWindowChange)
	if prev := opts.WithHostContext; prev != nil {
		opts.WithHostContext = func(ctx context.Context) context.Context { return bind(prev(ctx)) }
	} else {
		opts.WithHostContext = bind
	}
}

// Changes follow the current physical VM only. A late timer from an old
// generation or a closed and recreated session must not update its successor.
func (m *Manager) windowObserver(key SessionKey, id string, gen int) func(preset.WindowChange) {
	return func(change preset.WindowChange) {
		m.mu.Lock()
		defer m.mu.Unlock()
		s := m.sessions[key]
		if m.closed || s == nil || s.id != id || s.vmGen != gen ||
			s.state != StateHot || s.closing || s.opKind != opNone {
			return
		}
		if change.CWD != "" {
			s.cwd = change.CWD
			return
		}
		key := change.Key
		if key == "" {
			return
		}
		s.clearEnvOverrideLocked(key, change.CaseInsensitive)
		if change.Deleted {
			s.unsetEnv = append(s.unsetEnv, key)
		} else {
			if s.env == nil {
				s.env = make(map[string]string)
			}
			s.env[key] = change.Value
		}
	}
}

func (s *logicalSession) clearEnvOverrideLocked(key string, fold bool) {
	if fold {
		for k := range s.env {
			if strings.EqualFold(k, key) {
				delete(s.env, k)
			}
		}
	} else {
		delete(s.env, key)
	}
	s.unsetEnv = slices.DeleteFunc(s.unsetEnv, func(k string) bool {
		return key == k || (fold && strings.EqualFold(key, k))
	})
}
