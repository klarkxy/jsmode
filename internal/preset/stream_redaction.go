package preset

import (
	"bytes"
	"io"
	"strings"
)

// redactionStream applies the same ordered ReplaceAll passes as Redact.
// Each pass owns just its unresolved suffix. A single raw lookahead cannot
// model a chain of overlapping values: a later chunk can change a match
// which, in turn, changes an earlier match in the following pass.
type redactionStream struct {
	values []string
	tails  []string
}

// Values are only added. Carry pending input along with its original pass
// if a new registration changes the order between reads.
func (r *redactionStream) sync(vals []string) {
	if len(vals) == len(r.values) {
		return
	}
	tails := make([]string, len(vals))
	j := 0
	for i, v := range vals {
		if j < len(r.values) && r.values[j] == v {
			tails[i] = r.tails[j]
			j++
		}
	}
	r.values, r.tails = vals, tails
}

type redactionWriter interface {
	io.Writer
	io.StringWriter
}

func replacement(secret string, preserveLines bool) string {
	if preserveLines {
		return maskPreservingLines(secret)
	}
	return SecretMask
}

// writeWindow returns the number of input bytes consumed. Keep the final
// raw bytes intact until we know whether this is EOF or a hard cutoff.
func (r *redactionStream) writeWindow(dst redactionWriter, raw []byte, s *SecretScrubber, preserveLines bool) int {
	vals, patterns := s.snapshot()
	if len(vals) == 0 {
		dst.Write(raw)
		return len(raw)
	}
	keep := len(vals[0])
	if len(raw) <= keep {
		return 0
	}
	if len(r.values) == 0 {
		// Most file chunks contain no matches. Bypass the string pipeline
		// if all passes can commit the prefix unchanged.
		matched := false
		safe := len(raw) - keep
		for _, pattern := range patterns {
			if bytes.Contains(raw, pattern) {
				matched = true
				break
			}
			safe -= len(pattern) - 1
		}
		if !matched {
			chunk := truncateUTF8Bytes(raw, safe)
			dst.Write(chunk)
			return len(chunk)
		}
	}

	r.sync(vals)
	chunk := truncateUTF8Bytes(raw, len(raw)-keep)
	text := string(chunk)
	for i, secret := range vals {
		text = r.tails[i] + text
		// All complete, nonoverlapping matches in this pass are final.
		// Only the unmatched text following the last one can continue.
		end := 0
		for {
			at := strings.Index(text[end:], secret)
			if at < 0 {
				break
			}
			end += at + len(secret)
		}
		cut := end + len(truncateUTF8Bytes(text[end:], len(text)-end-len(secret)+1))
		r.tails[i] = strings.Clone(text[cut:])
		text = text[:cut]
		if end > 0 {
			text = strings.ReplaceAll(text, secret, replacement(secret, preserveLines))
		}
	}
	dst.WriteString(text)
	return len(chunk)
}

// finish locates the partial suffix on the original bytes, before a
// shorter complete match can erase the evidence. Carry that boundary
// through each pass, including complete matches that straddle it.
func (r *redactionStream) finish(text string, s *SecretScrubber, preserveLines, truncated bool) string {
	vals, _ := s.snapshot()
	if len(r.values) > 0 {
		r.sync(vals)
	}
	cut := -1
	if truncated {
		if start := trailingPrefixStart(text, vals); start < len(text) {
			cut = start
		}
	}
	for i, secret := range vals {
		if len(r.tails) > 0 {
			if cut >= 0 {
				cut += len(r.tails[i])
			}
			text = r.tails[i] + text
		}
		if !strings.Contains(text, secret) {
			continue
		}
		mask := replacement(secret, preserveLines)
		if cut >= 0 {
			offset, delta := 0, 0
			for offset < cut {
				at := strings.Index(text[offset:], secret)
				if at < 0 || offset+at >= cut {
					break
				}
				offset += at
				if offset+len(secret) > cut {
					cut = offset
					break
				}
				delta += len(mask) - len(secret)
				offset += len(secret)
			}
			cut += delta
		}
		text = strings.ReplaceAll(text, secret, mask)
	}
	*r = redactionStream{}
	if cut >= 0 {
		return text[:cut] + replacement(text[cut:], preserveLines)
	}
	return text
}
