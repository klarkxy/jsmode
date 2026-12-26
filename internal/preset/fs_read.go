package preset

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/klarkxy/doro/mode"
)

func (w *workspace) fsRead(ctx context.Context, args []any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx = w.withActiveCWD(ctx)
	if len(args) < 1 {
		return nil, fmt.Errorf("%w: fs.read(path, opts?) requires path", mode.ErrInvalidArgument)
	}
	rawPath, ok := args[0].(string)
	if !ok || strings.TrimSpace(rawPath) == "" {
		return nil, fmt.Errorf("%w: fs.read path must be a non-empty string", mode.ErrInvalidArgument)
	}

	var startLine, endLine int
	maxBytes := defaultReadMaxBytes
	numbered := false

	if len(args) >= 2 && args[1] != nil {
		opts, ok := args[1].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: fs.read opts must be an object", mode.ErrInvalidArgument)
		}
		if v, exists := opts["startLine"]; exists && v != nil {
			n, err := toPositiveInt(v, "startLine")
			if err != nil {
				return nil, err
			}
			startLine = n
		}
		if v, exists := opts["endLine"]; exists && v != nil {
			n, err := toPositiveInt(v, "endLine")
			if err != nil {
				return nil, err
			}
			endLine = n
		}
		if startLine > 0 && endLine > 0 && endLine < startLine {
			return nil, fmt.Errorf("%w: endLine (%d) must be >= startLine (%d)", mode.ErrInvalidArgument, endLine, startLine)
		}
		if v, exists := opts["maxBytes"]; exists && v != nil {
			n, err := toPositiveInt(v, "maxBytes")
			if err != nil {
				return nil, err
			}
			maxBytes = min(n, hardReadMaxBytes)
		}
		if v, exists := opts["numbered"]; exists && v != nil {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: numbered must be a boolean", mode.ErrInvalidArgument)
			}
			numbered = b
		}
	}

	absPath, displayPath, hops, err := w.guard.resolvePathFrom(w.readCWD(ctx), rawPath, false)
	if err != nil {
		return nil, err
	}
	if err := w.guard.CheckOperationWithHops(PathOpRead, rawPath, absPath, displayPath, hops); err != nil {
		return nil, err
	}

	info, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("file not found: %q", displayPath)
		}
		return nil, fmt.Errorf("cannot read %q", displayPath)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("cannot read directory %q as a file", displayPath)
	}

	f, err := os.Open(absPath)
	if err != nil {
		return nil, fmt.Errorf("open %q failed", displayPath)
	}
	defer f.Close()

	secrets := w.activeSecrets(ctx)
	if startLine > 0 || endLine > 0 || numbered {
		if startLine == 0 {
			startLine = 1
		}
		content, truncated, err := readLineRange(ctx, f, startLine, endLine, maxBytes, numbered, secrets, info.Size())
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", displayPath, err)
		}
		return map[string]any{
			"path":      displayPath,
			"content":   content,
			"bytes":     int64(len(content)),
			"truncated": truncated,
		}, nil
	}

	// Read iteratively with lookahead so multiple redacted secrets shortening the
	// buffer can never pull an incomplete second secret prefix across maxBytes.
	content, truncated, err := readRedactedBounded(ctx, f, maxBytes, secrets, info.Size())
	if err != nil {
		return nil, fmt.Errorf("read %q failed", displayPath)
	}

	return map[string]any{
		"path":      displayPath,
		"content":   content,
		"bytes":     int64(len(content)),
		"truncated": truncated,
	}, nil
}

// sizeHint is a preallocation hint from stat, never an input bound. The
// file may have changed since stat or may report a size of zero despite data.
func readRedactedBounded(ctx context.Context, r io.Reader, maxBytes int, secrets *SecretScrubber, sizeHint int64) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	lookahead := secrets.MaxSecretLen()
	rawCap := int64(maxBytes) + 1
	if lookahead > 0 {
		// Masking can shorten the output, so allow bounded extra input and
		// retain enough uncommitted bytes to handle cross-chunk matches.
		rawCap = min(int64(hardReadMaxBytes)+int64(lookahead)+1, int64(maxBytes)*4+int64(lookahead)+4096)
		rawCap = max(rawCap, int64(maxBytes)+int64(lookahead)+1)
	}
	chunkSize := min(int64(max(64*1024, lookahead*2)), rawCap)
	var out strings.Builder
	if sizeHint > 0 {
		// Allow at most one chunk of overshoot on the redaction path.
		sizeHint = min(sizeHint, rawCap, int64(maxBytes)+chunkSize)
		out.Grow(int(sizeHint))
		chunkSize = min(chunkSize, max(4096, sizeHint))
	}

	chunk := make([]byte, chunkSize)
	var pending []byte
	var totalRawRead int64
	hitEOF := false
	for totalRawRead < rawCap && out.Len() <= maxBytes {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		want := min(chunkSize, rawCap-totalRawRead)
		n, err := r.Read(chunk[:want])
		if n > 0 {
			totalRawRead += int64(n)
			if lookahead == 0 {
				out.Write(chunk[:n])
			} else {
				pending = append(pending, chunk[:n]...)
				consumed := secrets.writeRedactedWindowPrefix(&out, pending, lookahead)
				pending = pending[:copy(pending, pending[consumed:])]
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return "", false, err
			}
			hitEOF = true
			break
		}
	}

	if out.Len() <= maxBytes && len(pending) > 0 {
		tail := secrets.Redact(string(pending))
		if !hitEOF && totalRawRead >= rawCap {
			tail = secrets.RedactTrailingPrefix(tail)
		}
		out.WriteString(tail)
	}
	if out.Len() > maxBytes {
		return truncateUTF8Bytes(out.String(), maxBytes), true, nil
	}
	return out.String(), !hitEOF, nil
}

func readLineRange(ctx context.Context, r io.Reader, startLine, endLine, maxBytes int, numbered bool, secrets *SecretScrubber, sizeHint int64) (string, bool, error) {
	var input io.Reader = &lineScanReader{io.LimitedReader{R: r, N: maxLineScanFileBytes + 1}}
	if secrets.HasMultilineSecret() {
		input = &multilineReader{ctx: ctx, src: input, secrets: secrets}
		secrets = nil // already masked before the line split
	}
	br := bufio.NewReaderSize(input, int(min(64*1024, max(4096, sizeHint))))
	var out strings.Builder
	lineNum := 0

	// Skip directly in the reader buffer, including lines larger than the
	// buffer. Avoid allocating discarded lines or retaining an entire long line.
	for lineNum+1 < startLine {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		_, err := br.ReadSlice('\n')
		switch err {
		case nil:
			lineNum++
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			return "", false, nil
		case errLineScanLimit:
			return "", true, nil
		default:
			return "", false, err
		}
	}

	// Stream the selected lines too. ReadString would materialize even a
	// multi-megabyte line before honoring a small preview or cancellation.
	lookahead := secrets.MaxSecretLen()
	var pending []byte
	var digits [20]byte
	continuing := false
	for {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		fragment, err := br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != errLineScanLimit && !errors.Is(err, io.EOF) {
			return "", false, err
		}
		if !continuing && len(fragment) > 0 {
			lineNum++
			if numbered {
				out.Write(strconv.AppendInt(digits[:0], int64(lineNum), 10))
				out.WriteString(": ")
			}
		}
		continuing = err == bufio.ErrBufferFull
		switch {
		case lookahead == 0:
			// Keep one extra byte to distinguish an exact fit. Truncate the
			// entire output so a UTF-8 rune may straddle the fragment boundary.
			out.Write(fragment[:min(len(fragment), max(0, maxBytes+1-out.Len()))])
		case continuing:
			pending = append(pending, fragment...)
			used := secrets.writeRedactedWindowPrefix(&out, pending, lookahead)
			pending = pending[:copy(pending, pending[used:])]
		default:
			// With no multiline secrets, a completed line is safe to flush.
			if len(pending) != 0 {
				fragment = append(pending, fragment...)
				pending = fragment[:0]
			}
			line := secrets.Redact(string(fragment))
			if err == errLineScanLimit {
				line = secrets.RedactTrailingPrefix(line)
			}
			out.WriteString(line)
		}
		if out.Len() > maxBytes || err == errLineScanLimit {
			return truncateUTF8Bytes(out.String(), maxBytes), true, nil
		}
		if continuing {
			continue
		}
		if err != nil || lineNum == endLine {
			return out.String(), false, nil
		}
		if out.Len() == maxBytes {
			// Probe only the next byte after an exactly fitting line.
			_, err = br.Peek(1)
			if err == errLineScanLimit {
				return out.String(), true, nil
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return "", false, err
			}
			return out.String(), err == nil, nil
		}
	}
}
