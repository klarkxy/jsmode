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

// multilineReader masks before splitting into physical lines. It checks
// for newly registered values after each source read.
type multilineReader struct {
	ctx      context.Context
	src      io.Reader
	secrets  *SecretScrubber
	stream   redactionStream
	grep     bool // allow ordinary single-line matches against original text
	pending  []byte
	ready    bytes.Buffer
	terminal error
}

// Reuse only storage, never unread bytes or terminal errors from a previous
// file. A files-only search can stop in the middle of the first buffer.
func (r *multilineReader) resetForGrep(ctx context.Context, src io.Reader, secrets *SecretScrubber) {
	r.ctx, r.src, r.secrets = ctx, src, secrets
	r.stream = redactionStream{}
	r.grep = true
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
		want := min(64<<10, max(len(p), 4096))
		var n int
		var err error
		if len(r.pending) == 0 && !r.needsMask() {
			n, err = r.src.Read(p)
			if !r.needsMask() {
				return n, err
			}
			r.pending = append(r.pending, p[:n]...)
		} else {
			r.pending = slices.Grow(r.pending, want)
			n, err = r.src.Read(r.pending[len(r.pending) : len(r.pending)+want])
			r.pending = r.pending[:len(r.pending)+n]
		}
		if err != nil {
			r.terminal = err
			if errors.Is(err, io.EOF) || err == errLineScanLimit {
				tail := string(r.pending)
				if err == errLineScanLimit {
					tail = truncateUTF8Bytes(tail, len(tail))
				}
				r.ready.WriteString(r.stream.finish(tail, r.secrets, true, err == errLineScanLimit))
			}
			r.pending = r.pending[:0]
			continue
		}
		if n == 0 {
			return 0, nil
		}
		used := r.stream.writeWindow(&r.ready, r.pending, r.secrets, true)
		r.pending = r.pending[:copy(r.pending, r.pending[used:])]
	}
	return r.ready.Read(p)
}

func (r *multilineReader) needsMask() bool {
	if r.grep {
		return r.secrets.HasMultilineSecret()
	}
	return r.secrets.MaxSecretLen() != 0
}
