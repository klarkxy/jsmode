package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/klarkxy/doro/internal/host"
	"github.com/klarkxy/doro/mode"
)

type lookupVM struct{}

func (lookupVM) ID() string   { return "lookup-vm" }
func (lookupVM) Closed() bool { return false }
func (lookupVM) Close() error { return nil }
func (lookupVM) Submit(context.Context, mode.Request) (mode.Result, error) {
	return mode.Result{Status: mode.StatusCompleted}, nil
}

func BenchmarkResolveSession(b *testing.B) {
	ctx := b.Context()
	m, err := host.NewManager(host.Config{VMFactory: func(context.Context, host.VMSpec) (host.VM, error) { return lookupVM{}, nil }})
	if err != nil {
		b.Fatal(err)
	}
	defer m.Close()
	s := &Server{hostMgr: m, namespace: "bench"}
	var id string
	for i := range 16 {
		key := host.SessionKey{Namespace: s.namespace, Name: fmt.Sprintf("hot-%d", i)}
		for range 256 {
			r, err := m.Submit(ctx, key, mode.Request{Code: "1"}, host.SubmitOptions{})
			if err != nil {
				b.Fatal(err)
			}
			id = r.SessionID
		}
	}
	store, err := host.NewFileArchiveStore(host.FileArchiveStoreConfig{Dir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	s.archiveStore = store
	raw := json.RawMessage("\"" + strings.Repeat("a", 256<<10) + "\"")
	for i := range 12 {
		archive := host.PersistedSession{
			SessionID: fmt.Sprintf("sess_fixture_%d", i),
			Key:       host.SessionKey{Namespace: s.namespace, Name: fmt.Sprintf("archive-%d", i)},
			Archive:   host.ArchiveRecord{ArchivedAt: time.Now(), Snapshots: map[string]json.RawMessage{"data": raw}},
		}
		if _, err := store.Save(ctx, archive, nil); err != nil {
			b.Fatal(err)
		}
	}
	for _, c := range []struct{ name, input, want string }{
		{"Name", "hot-15", "hot-15"}, {"ID", id, "hot-15"},
		{"ColdID", "sess_fixture_9", "archive-9"}, {"NewName", "unseen", "unseen"},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				k, err := s.resolveSessionInput(ctx, c.input)
				if err != nil || k.Name != c.want {
					b.Fatalf("resolve %s = %v %v", c.input, k, err)
				}
			}
		})
	}
}
