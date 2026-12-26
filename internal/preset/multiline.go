package preset

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
)

// Keep the raw scan limit independent of replacement lengths. Signal the
// limit only after observing one more byte, so an exact fit is still EOF.
var errLineScanLimit = errors.New("line scan limit reached")

type lineScanReader struct{ io.LimitedReader }

func (r *lineScanReader) Read(p []byte) (int, error) {
	n, err := r.LimitedReader.Read(p)
	if r.N == 0 && n > 0 {
		return n - 1, errLineScanLimit
	}
	return n, err
}

// multilineReader masks before splitting into physical lines. Only pass
// original bytes to the next window: a mask for a shorter value must not
// hide a longer match that continues in the next chunk.
type multilineReader struct {
	ctx      context.Context
	src      io.Reader
	secrets  *SecretScrubber
	pending  []byte
	ready    bytes.Buffer
	terminal error
}

// Reuse only storage, never unread bytes or terminal errors from a previous
// file. A files-only search can stop in the middle of the first buffer.
func (r *multilineReader) reset(ctx context.Context, src io.Reader, secrets *SecretScrubber) {
	r.ctx, r.src, r.secrets = ctx, src, secrets
	r.pending = r.pending[:0]
	r.ready.Reset()
	r.terminal = nil
}

func (r *multilineReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for r.ready.Len() == 0 {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
		if r.terminal != nil {
			return 0, r.terminal
		}
		if cap(r.pending)-len(r.pending) < 4096 {
			r.pending = slices.Grow(r.pending, min(64<<10, max(len(p), 8192)))
		}
		n, err := r.src.Read(r.pending[len(r.pending):cap(r.pending)])
		r.pending = r.pending[:len(r.pending)+n]
		if err != nil {
			r.terminal = err
			if errors.Is(err, io.EOF) || err == errLineScanLimit {
				tail := r.secrets.RedactPreservingLines(string(r.pending))
				if err == errLineScanLimit {
					tail = truncateUTF8Bytes(tail, len(tail))
					tail = r.secrets.redactTrailingPrefix(tail, true)
				}
				r.ready.WriteString(tail)
			}
			r.pending = r.pending[:0]
			continue
		}
		if n == 0 {
			return 0, nil
		}
		used := r.secrets.writeWindow(&r.ready, r.pending, 0, true)
		r.pending = r.pending[:copy(r.pending, r.pending[used:])]
	}
	return r.ready.Read(p)
}
