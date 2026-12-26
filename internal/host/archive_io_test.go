package host

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Pause an expired Load after the read. A replacement should finish without
// waiting for decoding/retention checks, and the old cleanup must leave it alone.
func TestArchiveExpiredLoadDuringSave(t *testing.T) {
	now := time.Date(2026, 2, 10, 10, 0, 0, 0, time.UTC)
	entered := make(chan struct{}, 1)
	resume := make(chan struct{})
	clock := func() time.Time {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-resume
		return now
	}
	s, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: t.TempDir(), Retention: time.Hour, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey{Namespace: "test", Name: "replaced"}
	save := func(when time.Time) error {
		_, err := s.Save(t.Context(), PersistedSession{Key: key, SessionID: "same", Archive: ArchiveRecord{ArchivedAt: when}}, nil)
		return err
	}
	if err := save(now.Add(-2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		if snap, err := s.Load(t.Context(), key); err != nil || snap != nil {
			t.Errorf("expired Load = %v, %v", snap, err)
		}
	}()
	select {
	case <-entered:
	case <-read:
		close(resume)
		t.Fatal("Load never checked the retention period")
	case <-time.After(5 * time.Second):
		close(resume)
		<-read
		t.Fatal("Load did not reach retention check")
	}
	written := make(chan error, 1)
	go func() { written <- save(now) }()
	select {
	case err = <-written:
		close(resume)
	case <-time.After(3 * time.Second):
		close(resume)
		err = <-written
		t.Error("Save blocked during retention check")
	}
	<-read
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.Load(t.Context(), key)
	if err != nil || snap == nil || !snap.Archive.ArchivedAt.Equal(now) {
		t.Fatalf("lost replacement: %v, %v", snap, err)
	}
}

func TestArchiveCompactAndLegacySnapshots(t *testing.T) {
	s, err := NewFileArchiveStore(FileArchiveStoreConfig{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey{Namespace: "scope", Name: "one"}
	in := PersistedSession{Key: key, SessionID: "s-test", Archive: ArchiveRecord{
		ArchivedAt: time.Now().UTC(),
		Snapshots: map[string]json.RawMessage{
			"object": json.RawMessage(`{ "text": "two  spaces", "values": [ 1, 2 ] }`),
			"string": json.RawMessage(`"a  b\n\t"`),
			"nil":    json.RawMessage("null"),
		},
	}}
	ret, err := s.Save(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	ret.Snapshots["object"][0] = '!'
	if in.Archive.Snapshots["object"][0] != '{' {
		t.Fatal("Save aliased caller's raw bytes")
	}
	_, path := s.pathsForKey(key)
	compact, err := os.ReadFile(path)
	if err != nil || !bytes.HasSuffix(compact, []byte("\n")) || bytes.Count(compact, []byte("\n")) != 1 {
		t.Fatalf("expected compact newline-terminated archive: %v", err)
	}
	legacy, err := json.MarshalIndent(diskArchiveEnvelope{Version: ArchiveSchemaVersion, Session: in}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	for fixture, raw := range map[string][]byte{"current": compact, "legacy": legacy} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		out, err := s.Load(t.Context(), key)
		if err != nil || out == nil {
			t.Fatalf("%s Load: %v", fixture, err)
		}
		if got := out.Archive.Snapshots; string(got["object"]) != `{"text":"two  spaces","values":[1,2]}` ||
			string(got["string"]) != `"a  b\n\t"` || string(got["nil"]) != "null" {
			t.Fatalf("%s Load: %q", fixture, got)
		}
	}
}
