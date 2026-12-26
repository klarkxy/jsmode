package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileArchiveLookupByID(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	store, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: t.TempDir(), Retention: time.Hour, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		dir, path := store.pathsForKey(SessionKey{Namespace: "space", Name: name})
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	key := func(name string) SessionKey { return SessionKey{Namespace: "space", Name: name} }
	save := func(k SessionKey, id string, ts time.Time) {
		t.Helper()
		_, err := store.Save(t.Context(), PersistedSession{Key: k, SessionID: id, Archive: ArchiveRecord{ArchivedAt: ts}}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	lookup := func(id string, want SessionKey) {
		t.Helper()
		got, ok, err := store.LookupSessionID(t.Context(), " space ", id)
		if err != nil || ok != (want.Name != "") || got != want {
			t.Fatalf("lookup %q got %+v,%v,%v want %+v", id, got, ok, err, want)
		}
	}
	lookup("missing", SessionKey{})
	save(SessionKey{Namespace: "other", Name: "alpha"}, "shared", now)
	save(key("expired"), "stale", now.Add(-time.Hour))
	save(key("zeta"), "shared", now)
	save(key("beta"), "shared", now)
	save(key("winner"), "unique", now)
	lookup("shared", key("beta"))
	lookup("unique", key("winner"))
	lookup("stale", SessionKey{})
	// Old v1 envelopes may omit the top-level timestamp, use arbitrary
	// session IDs, and put large fields before session_id.
	write("legacy", fmt.Sprintf(`{"version":%d,"session":{"key":{"name":"legacy","namespace":"space"},"cwd":%q,"session_id":"legacy-id","archive":{"archived_at":%q}}}`, ArchiveSchemaVersion, strings.Repeat("d", 10000), now.Format(time.RFC3339)))
	lookup("legacy-id", key("legacy"))
	write("duplicate", fmt.Sprintf(`{"version":%d,"session":{"session_id":"first","key":{"name":"duplicate","namespace":"space"},"cwd":%q,"SESSION_ID":"curr\u0065nt","archive":{"archived_at":%q}}}`, ArchiveSchemaVersion, strings.Repeat("x", 72000), now.Format(time.RFC3339)))
	lookup("current", key("duplicate"))
	lookup("first", SessionKey{})
	write("bad", `{"version":1,"session":{"session_id":"damaged","key":{"name":"bad","namespace":"space"},"history":[`)
	write("wrong", `{"version":1,"session":{"session_id":"wrong-ns","key":{"name":"wrong","namespace":"other"}}}`)
	write("wrong-file", `{"version":1,"session":{"session_id":"wrong-path","key":{"name":"elsewhere","namespace":"space"}}}`)
	write("future", `{"version":99999,"session":{"session_id":"future","key":{"name":"future","namespace":"space"}}}`)
	for _, id := range []string{"damaged", "wrong-ns", "wrong-path", "future", ""} {
		lookup(id, SessionKey{})
	}
	save(key("winner"), "new-id", now)
	lookup("unique", SessionKey{})
	lookup("new-id", key("winner"))
	if err := store.Delete(t.Context(), key("winner")); err != nil {
		t.Fatal(err)
	}
	lookup("new-id", SessionKey{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.LookupSessionID(ctx, "space", "shared"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup: %v", err)
	}
}

// Saving publishes a fresh file under the same key. Readers must see either
// complete version and must not prevent the atomic rename on Windows.
func TestFileArchiveLookupDuringSave(t *testing.T) {
	store, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey{Namespace: "lookup", Name: "same"}
	item := PersistedSession{Key: key, SessionID: "fixture", History: []TurnRecord{{Code: strings.Repeat("x", 128<<10)}}}
	if _, err := store.Save(t.Context(), item, nil); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			got, ok, err := store.LookupSessionID(t.Context(), key.Namespace, item.SessionID)
			if err != nil || !ok || got != key {
				done <- fmt.Errorf("lookup during save: got %+v, found=%v, err=%v", got, ok, err)
				return
			}
		}
	}()
	<-started
	for range 12 {
		if _, err := store.Save(t.Context(), item, nil); err != nil {
			t.Error(err)
			break
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFileArchiveLoadOwnsData(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey{Name: "copy"}
	_, err = store.Save(t.Context(), PersistedSession{
		Key: key, SessionID: "copy-id", Env: map[string]string{"TAG": "one"}, UnsetEnv: []string{"Delta"},
		History: []TurnRecord{{Code: "original"}},
		Archive: ArchiveRecord{Snapshots: map[string]json.RawMessage{"v": json.RawMessage(`{"n": 12}`)}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rec, err := store.Load(t.Context(), key)
		if err != nil || rec == nil {
			t.Fatalf("Load %s: %v", filepath.Base(dir), err)
		}
		if rec.History[0].Code != "original" || rec.Env["TAG"] != "one" || rec.UnsetEnv[0] != "Delta" || string(rec.Archive.Snapshots["v"]) != `{"n":12}` {
			t.Fatalf("mutated load: %+v", rec)
		}
		rec.History[0].Code = "changed"
		rec.Env["TAG"] = "changed"
		rec.UnsetEnv[0] = "changed"
		rec.Archive.Snapshots["v"][0] = '!'
	}
}
