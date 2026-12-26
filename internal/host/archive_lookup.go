package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// LookupSessionID resolves just one ID without building a List of every
// archived history and snapshot in the workspace. Save publishes complete
// files atomically. Never hold the store lock for a whole scan or decode.
func (s *FileArchiveStore) LookupSessionID(ctx context.Context, namespace, id string) (SessionKey, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SessionKey{}, false, err
	}
	if s.disabled || id == "" {
		return SessionKey{}, false, nil
	}
	ns := strings.TrimSpace(namespace)
	dir := filepath.Join(s.dir, scopeDirName(ns))
	files, err := s.readScopeEntries(dir)
	if os.IsNotExist(err) {
		return SessionKey{}, false, nil
	}
	if err != nil {
		return SessionKey{}, false, err
	}
	var match SessionKey
	now := s.clock()
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return SessionKey{}, false, err
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, _, err := s.readArchiveFile(ctx, filepath.Join(dir, entry.Name()), id)
		if err != nil && ctx.Err() != nil {
			return SessionKey{}, false, ctx.Err()
		}
		if len(raw) == 0 {
			continue
		}
		var env diskArchiveEnvelope
		if json.Unmarshal(raw, &env) != nil || env.Version != ArchiveSchemaVersion ||
			env.Session.SessionID != id || s.isExpired(env.Session.Archive.ArchivedAt, now) {
			continue
		}
		key := env.Session.Key.Normalize()
		if key.Namespace != ns || key.Validate() != nil || sessionFileName(key.Name) != entry.Name() {
			continue
		}
		if match.Name == "" || key.Name < match.Name {
			match = key
		}
	}
	return match, match.Name != "", nil
}

// jsonField positions dec immediately before the requested object field.
func jsonField(dec *json.Decoder, field string) bool {
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		if key == field {
			return true
		}
		if skipJSONValue(dec) != nil {
			return false
		}
	}
	return false
}
