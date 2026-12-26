package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/klarkxy/doro/mode"
)

// This store intentionally lends its data to the host instead of allocating
// on each Load, like a user-supplied in-memory archive store.
type borrowedArchiveStore struct {
	snapshot PersistedSession
}

func (s *borrowedArchiveStore) Load(context.Context, SessionKey) (*PersistedSession, error) {
	return &s.snapshot, nil
}

func (s *borrowedArchiveStore) Save(context.Context, PersistedSession, VM) (*ArchiveRecord, error) {
	return &s.snapshot.Archive, nil
}

func (s *borrowedArchiveStore) Delete(context.Context, SessionKey) error { return nil }

func archivedManager(t testing.TB, bytes, turns int) (*Manager, *borrowedArchiveStore) {
	t.Helper()
	key := SessionKey{Name: "stored", Namespace: "scope"}
	s := &borrowedArchiveStore{snapshot: PersistedSession{
		SessionID: "stable", Key: key, TurnCount: turns, VMGeneration: 1, History: make([]TurnRecord, turns),
		Env: map[string]string{"PHASE": "one"}, UnsetEnv: []string{"EARLIER"},
		Archive: ArchiveRecord{
			Reason: ArchiveReasonHostShutdown, ArchivedAt: time.Now(),
			Bindings:  []BindingSummary{{Name: "rows", Restorable: true}},
			Snapshots: map[string]json.RawMessage{"rows": json.RawMessage("\"" + strings.Repeat("x", bytes) + "\"")},
			Extra:     map[string]any{"part": map[string]any{"id": "one"}},
		},
	}}
	for i := range s.snapshot.History {
		s.snapshot.History[i] = TurnRecord{Turn: i + 1, Code: "ok"}
	}
	m, err := NewManager(Config{ArchiveStore: s, VMFactory: func(context.Context, VMSpec) (VM, error) { return historyVM{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, s
}

func TestWakeArchiveCopiesOwnedByCaller(t *testing.T) {
	m, store := archivedManager(t, 128, 12)
	key := store.snapshot.Key
	opts := SubmitOptions{WakePolicy: WakeTwoBeat}
	mutate := func(rec *ArchiveRecord) {
		t.Helper()
		if rec == nil || rec.Bindings[0].Name != "rows" || rec.Snapshots["rows"][1] != 'x' || rec.Extra["part"].(map[string]any)["id"] != "one" {
			t.Fatal("archive was shared or incomplete")
		}
		rec.Bindings[0].Name = "external"
		rec.Snapshots["rows"][1] = 'y'
		rec.Extra["part"].(map[string]any)["id"] = "external"
	}
	first, err := m.Submit(t.Context(), key, mode.Request{}, opts)
	if err != nil || first.CodeExecuted || !first.WokeFromArchive {
		t.Fatal("first beat", err)
	}
	mutate(first.PreviousArchive)
	mutate(&store.snapshot.Archive)
	store.snapshot.Env["PHASE"] = "external"
	store.snapshot.UnsetEnv[0] = "external"
	store.snapshot.History[0].Code = "external"
	second, err := m.Submit(t.Context(), key, mode.Request{}, opts)
	if err != nil || !second.CodeExecuted {
		t.Fatal("second beat", err)
	}
	mutate(second.PreviousArchive)
	snap, ok := m.Get(key)
	if !ok || snap.Env["PHASE"] != "one" || snap.UnsetEnv[0] != "EARLIER" || snap.History[0].Code != "ok" || snap.LastArchive.Bindings[0].Name != "rows" {
		t.Fatal("store or returned data mutated the session")
	}
	m.mu.Lock()
	private := cloneArchiveRecord(m.sessions[key].lastArchive)
	m.mu.Unlock()
	mutate(private)
}

func TestAcquireAndArchiveReturnIndependentValues(t *testing.T) {
	m, store := archivedManager(t, 128, 4)
	key := store.snapshot.Key
	a, err := m.Acquire(t.Context(), key, AcquireOptions{})
	if err != nil || a.PreviousArchive == nil || len(a.Session.History) != 4 {
		t.Fatal("acquire", err)
	}
	a.PreviousArchive.Bindings[0].Name = "wrong"
	a.PreviousArchive.Snapshots["rows"][1] = 'y'
	s, ok := m.Get(key)
	if !ok || s.LastArchive.Bindings[0].Name != "rows" || store.snapshot.Archive.Snapshots["rows"][1] != 'x' {
		t.Fatal("caller owns a live record")
	}
	arch, err := m.Archive(t.Context(), key, ArchiveReasonHostShutdown)
	if err != nil || len(arch.History) != 4 || arch.LastArchive == nil {
		t.Fatal("archive result", err)
	}
	store.snapshot.Archive.Bindings[0].Name = "changed"
	s, ok = m.Get(key)
	if !ok || s.LastArchive.Bindings[0].Name != "rows" {
		t.Fatal("store retained a mutable alias after saving")
	}
}

func BenchmarkArchiveWake(b *testing.B) {
	for _, name := range []string{"PublicResult", "NoticeOnly"} {
		b.Run(name, func(b *testing.B) {
			m, store := archivedManager(b, 2<<20, 4096)
			key := store.snapshot.Key
			opts := SubmitOptions{WakePolicy: WakeTwoBeat, OmitPreviousArchive: name == "NoticeOnly"}
			b.ReportAllocs()
			for b.Loop() {
				first, err := m.Submit(b.Context(), key, mode.Request{}, opts)
				if err != nil || first.CodeExecuted || first.Notice == "" {
					b.Fatal("first beat", err)
				}
				second, err := m.Submit(b.Context(), key, mode.Request{}, opts)
				if err != nil || !second.CodeExecuted {
					b.Fatal("second beat", err)
				}
				if (first.PreviousArchive == nil) != opts.OmitPreviousArchive || (second.PreviousArchive == nil) != opts.OmitPreviousArchive {
					b.Fatal("previous archive copy option ignored")
				}
				if err = m.CloseSession(b.Context(), key); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
