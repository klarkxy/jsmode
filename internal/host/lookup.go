package host

import "strings"

func (m *Manager) visibleSessionLocked(key SessionKey) *logicalSession {
	s := m.sessions[key]
	if s == nil || !s.isInitializedLocked() || s.state == StateClosed {
		return nil
	}
	return s
}

// LookupSession resolves a name or ID in memory without copying histories,
// touching idle timers, or loading archived VMs. An exact name takes priority.
func (m *Manager) LookupSession(namespace, nameOrID string) (SessionKey, bool) {
	key := SessionKey{Namespace: strings.TrimSpace(namespace), Name: strings.TrimSpace(nameOrID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.visibleSessionLocked(key); s != nil {
		return s.key, true
	}
	var match SessionKey
	for _, s := range m.sessions {
		if s.key.Namespace != key.Namespace || s.id != key.Name || !s.isInitializedLocked() || s.state == StateClosed {
			continue
		}
		// Preserve sorted List order for stores with duplicate legacy IDs.
		if match.Name == "" || s.key.Name < match.Name {
			match = s.key
		}
	}
	return match, match.Name != ""
}
