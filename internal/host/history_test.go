package host

import (
	"context"
	"fmt"
	"testing"

	"github.com/klarkxy/doro/mode"
)

// Keep JS compilation and VM allocation out of the manager benchmarks.
type historyVM struct{}

func (historyVM) ID() string   { return "history-vm" }
func (historyVM) Closed() bool { return false }
func (historyVM) Close() error { return nil }
func (historyVM) Submit(context.Context, mode.Request) (mode.Result, error) {
	return mode.Result{Status: mode.StatusCompleted}, nil
}

func historyManager(t testing.TB, limit int) (*Manager, SessionKey) {
	t.Helper()
	m, err := NewManager(Config{MaxHistoryEntries: limit, VMFactory: func(context.Context, VMSpec) (VM, error) { return historyVM{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	key := SessionKey{Name: "history"}
	if _, err := m.Acquire(t.Context(), key, AcquireOptions{}); err != nil {
		t.Fatal(err)
	}
	return m, key
}

func TestHistoryTailAndSnapshots(t *testing.T) {
	for _, limit := range []int{0, 1, 3, 8} {
		t.Run(fmt.Sprintf("max=%d", limit), func(t *testing.T) {
			m, key := historyManager(t, limit)
			ctrl := m.SessionControl(key)
			empty, err := ctrl.History(1)
			if err != nil || empty == nil || len(empty) != 0 {
				t.Fatalf("empty history: %#v %v", empty, err)
			}
			var want []TurnRecord
			for turn := 1; turn <= 23; turn++ {
				code := fmt.Sprintf("n=%d", turn)
				res, err := m.Submit(t.Context(), key, mode.Request{Code: code}, SubmitOptions{})
				if err != nil || res.Turn != turn {
					t.Fatalf("submit: %+v %v", res, err)
				}
				want = append(want, TurnRecord{Turn: turn, Code: code})
				if limit > 0 && len(want) > limit {
					want = want[1:]
				}
				check := func(got, expected []TurnRecord) {
					t.Helper()
					if len(got) != len(expected) {
						t.Fatalf("turn %d: %d records, want %d", turn, len(got), len(expected))
					}
					for i, r := range got {
						if r.Turn != expected[i].Turn || r.Code != expected[i].Code {
							t.Fatalf("turn %d position %d: got %+v want %+v", turn, i, r, expected[i])
						}
					}
					// Returned copies must never alias later snapshots or the ring.
					got[len(got)-1].Code = "mutated"
				}
				for _, tail := range []int{-1, 0, 1, 2, 5, 100} {
					got, err := ctrl.History(tail)
					if err != nil {
						t.Fatal(err)
					}
					expected := want
					if tail > 0 && len(want) > tail {
						expected = want[len(want)-tail:]
					}
					check(got, expected)
				}
				snap, ok := m.Get(key)
				if !ok {
					t.Fatal("Get lost history")
				}
				check(snap.History, want)
				st, err := ctrl.Status()
				if err != nil || st.TurnCount != turn {
					t.Fatalf("status: %+v %v", st, err)
				}
				arch, err := ctrl.ArchiveInfo()
				if err != nil || arch.HistoryCount != len(want) {
					t.Fatalf("archive: %+v %v", arch, err)
				}
				if turn == 11 {
					archived, err := m.Archive(t.Context(), key, ArchiveReasonManual)
					if err != nil {
						t.Fatal(err)
					}
					check(archived.History, want)
					acquired, err := m.Acquire(t.Context(), key, AcquireOptions{})
					if err != nil || !acquired.WokeFromArchive {
						t.Fatalf("wake: %+v %v", acquired, err)
					}
					check(acquired.Session.History, want)
				}
			}
		})
	}
}

func TestHistoryRingDiskRoundTrip(t *testing.T) {
	store, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey{Name: "ring"}
	for i, limit := range []int{5, 3, 0} {
		m, err := NewManager(Config{MaxHistoryEntries: limit, ArchiveStore: store, VMFactory: func(context.Context, VMSpec) (VM, error) { return historyVM{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		for range 7 {
			if _, err := m.Submit(t.Context(), key, mode.Request{Code: "turn"}, SubmitOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		archived, err := store.Load(t.Context(), key)
		if err != nil || archived == nil {
			t.Fatalf("load: %v %v", archived, err)
		}
		count := []int{5, 3, 10}[i]
		if len(archived.History) != count {
			t.Fatalf("round %d length=%d, want %d", i, len(archived.History), count)
		}
		for j, r := range archived.History {
			if want := (i+1)*7 - count + j + 1; r.Turn != want {
				t.Fatalf("round %d: turn %d, want %d", i, r.Turn, want)
			}
		}
	}
}

func TestLookupSessionNamePrecedenceAndLifecycle(t *testing.T) {
	m, key := historyManager(t, 2)
	snap, _ := m.Get(key)
	id := snap.SessionID
	check := func(ns, input string, want SessionKey) {
		t.Helper()
		got, ok := m.LookupSession(ns, input)
		if got != want || ok != (want.Name != "") {
			t.Fatalf("lookup(%q,%q) = %+v,%v want %+v", ns, input, got, ok, want)
		}
	}
	check("", " "+id+" ", key)
	check("other", id, SessionKey{})
	if _, err := m.Archive(t.Context(), key, ArchiveReasonManual); err != nil {
		t.Fatal(err)
	}
	check("", id, key)
	alias := SessionKey{Name: id}
	if _, err := m.Acquire(t.Context(), alias, AcquireOptions{}); err != nil {
		t.Fatal(err)
	}
	check("", id, alias)
	if err := m.CloseSession(t.Context(), alias); err != nil {
		t.Fatal(err)
	}
	check("", id, key)
	if err := m.CloseSession(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	check("", id, SessionKey{})
}

func BenchmarkHotSession(b *testing.B) {
	for _, n := range []int{8, 4096} {
		b.Run(fmt.Sprintf("turns=%d", n), func(b *testing.B) {
			m, key := historyManager(b, n)
			for i := range n {
				m.sessions[key].recordTurnLocked(TurnRecord{Turn: i + 1, Code: "1+1"}, n)
			}
			m.sessions[key].turnCount = n
			ctrl := m.SessionControl(key)
			b.Run("Submit", func(b *testing.B) {
				ctx := b.Context()
				b.ReportAllocs()
				for b.Loop() {
					if _, err := m.Submit(ctx, key, mode.Request{Code: "1+1"}, SubmitOptions{}); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Status", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := ctrl.Status(); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("History5", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := ctrl.History(5); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("ArchiveInfo", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := ctrl.ArchiveInfo(); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
