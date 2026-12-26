package host

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// BenchmarkArchiveIO separates cold persistence from VM inspection, startup,
// and the number of unrelated sessions on disk.
func BenchmarkArchiveIO(b *testing.B) {
	for _, size := range []struct {
		name        string
		turns, rows int
	}{
		{"Short", 8, 16},
		{"Long", 4096, 4096},
	} {
		b.Run(size.name, func(b *testing.B) {
			s, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: b.TempDir()})
			if err != nil {
				b.Fatal(err)
			}
			ctx := b.Context()
			now := time.Now().UTC()
			key := SessionKey{Namespace: "archive-io", Name: "test"}
			snap := PersistedSession{
				SessionID: "s-1-sample", Key: key, VMGeneration: 1, TurnCount: size.turns,
				CreatedAt: now, LastActiveAt: now, History: make([]TurnRecord, size.turns),
				Archive: ArchiveRecord{ArchivedAt: now, Snapshots: map[string]json.RawMessage{
					"table": json.RawMessage("[" + strings.Repeat(`{"id":42,"label":"a b","active":true},`, size.rows) + "null]"),
				}},
			}
			for i := range snap.History {
				snap.History[i] = TurnRecord{Turn: i + 1, VMGeneration: 1, Timestamp: now, Duration: time.Millisecond, Code: "table.length", Status: "completed", HasResult: true, ResultSummary: "42"}
			}
			if _, err := s.Save(ctx, snap, nil); err != nil {
				b.Fatal(err)
			}
			_, path := s.pathsForKey(key)
			info, err := os.Stat(path)
			if err != nil {
				b.Fatal(err)
			}
			b.Run("Save", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := s.Save(ctx, snap, nil); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(info.Size()), "bytes/file")
			})
			b.Run("Load", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if data, err := s.Load(ctx, key); err != nil || data == nil || len(data.History) != size.turns {
						b.Fatalf("load: %v", err)
					}
				}
			})
			b.Run("Lookup", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if k, ok, err := s.LookupSessionID(ctx, key.Namespace, snap.SessionID); err != nil || !ok || k != key {
						b.Fatalf("lookup: %v", err)
					}
				}
			})
			b.Run("List", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if items, err := s.List(ctx, key.Namespace); err != nil || len(items) != 1 {
						b.Fatalf("list: %v", err)
					}
				}
			})
		})
	}
}
