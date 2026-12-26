package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

func (s *FileArchiveStore) readScopeEntries(dir string) ([]os.DirEntry, error) {
	if runtime.GOOS == "windows" {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	return os.ReadDir(dir)
}

// readArchiveFile returns a consistent file and its identity for conditional
// cleanup. A nonempty id skips obvious non-matches before reading bulky fields.
// Save uses atomic replacement. On Windows an open handle may block replacement,
// so protect only the lifetime of that handle, never decoding or a whole scan.
func (s *FileArchiveStore) readArchiveFile(ctx context.Context, path, id string) ([]byte, os.FileInfo, error) {
	if runtime.GOOS == "windows" {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if id != "" {
		// Legacy envelopes can have a different field order, or an ID
		// outside the prefix. In doubt validate the whole file.
		dec := json.NewDecoder(io.LimitReader(f, 8192))
		if jsonField(dec, "session") && jsonField(dec, "session_id") {
			var candidate string
			if dec.Decode(&candidate) == nil && candidate != id {
				return nil, nil, nil
			}
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return nil, nil, err
		}
	}
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	// Leave enough room for ReadFrom's final EOF probe. Bound the hint
	// without imposing a new limit on the size of a valid archive.
	if size := info.Size(); size > 0 {
		buf.Grow(int(min(size, 16<<20)) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(f); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), info, nil
}

// A concurrent Save can replace path while we decode an expired or damaged
// envelope. Only unlink the file actually read, with the same guard as prune.
func (s *FileArchiveStore) removeIfUnchanged(path string, original os.FileInfo, cleanupDir bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(original, current) ||
		!original.ModTime().Equal(current.ModTime()) || original.Size() != current.Size() {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if cleanupDir {
		removeDirIfEmpty(filepath.Dir(path))
	}
	return true, nil
}
