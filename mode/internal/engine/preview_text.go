package engine

import (
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dop251/goja"
)

// PreviewCoverage describes samples of the top-level JS value, not upstream
// input. Head and Tail are counts in the same units as Total.
type PreviewCoverage struct {
	Kind              string
	Total, Head, Tail int64
	Redacted          bool // replacements may have shifted string offsets
}

// takeJSONText returns a prefix or suffix that fits inside a JSON string.
// Charge the same escapes as encoding/json.Marshal without encoding the
// entire value or cutting through an escape sequence.
func takeJSONText(s string, budget int, tail bool) string {
	rest := s
	for len(rest) > 0 && budget > 0 {
		var ch rune
		var width int
		if tail {
			ch, width = utf8.DecodeLastRuneInString(rest)
		} else {
			ch, width = utf8.DecodeRuneInString(rest)
		}
		cost := width
		switch ch {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			cost = 2
		case '<', '>', '&', '\u2028', '\u2029':
			cost = 6
		default:
			if ch < ' ' || ch == utf8.RuneError && width == 1 {
				cost = 6
			}
		}
		if cost > budget {
			break
		}
		budget -= cost
		if tail {
			rest = rest[:len(rest)-width]
		} else {
			rest = rest[width:]
		}
	}
	if tail {
		return s[len(rest):]
	}
	return s[:len(s)-len(rest)]
}

func fitPreview(s string, maxBytes int) (string, bool) {
	// Even an empty JSON string needs two quotes. MCP omits a cut empty
	// preview while keeping the result flags and live reference.
	if maxBytes < 2 {
		return "", true
	}
	room := maxBytes - 2
	if len(takeJSONText(s, room, false)) == len(s) {
		return s, false
	}
	const ellipsis = "…"
	if room <= len(ellipsis) {
		return takeJSONText(s, room, false), true
	}
	return takeJSONText(s, room-len(ellipsis), false) + ellipsis, true
}

func utf16Units(s string) int64 {
	var units int64
	for _, r := range s {
		units += int64(utf16.RuneLen(r))
	}
	return units
}

// stringEdges only decodes the edges of a JS-created UTF-16 value.
// For a direct Go string, return -1 to defer the full length scan until
// a top-level receipt needs it. Repeated nested samples stay bounded.
func (r *Runtime) stringEdges(js goja.String, limit int) (first, last string, total int64) {
	if hasDirectString(js, r.hostStringType) {
		s := js.String()
		start := max(0, len(s)-limit)
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
		return trimToUTF8Bytes(s, limit), s[start:], -1
	}
	n := js.Length()
	if n <= limit {
		s := js.String()
		return s, s, int64(n)
	}
	end, start := limit, n-limit
	// Boundaries are outside the displayed sample. Include the adjoining
	// code unit for pairs straddling the redaction lookahead.
	if utf16.IsSurrogate(rune(js.CharAt(end - 1))) {
		end++
	}
	if utf16.IsSurrogate(rune(js.CharAt(start))) {
		start--
	}
	return js.Substring(0, end).String(), js.Substring(start, n).String(), int64(n)
}

// Go replaces unpaired UTF-16 surrogates with U+FFFD. Keep only the part
// of each displayed edge that a JS slice can reproduce, including genuine
// U+FFFD characters. Call this only on native UTF-16 values.
func reproducibleEdge(js goja.String, text string, tail bool) string {
	if !strings.ContainsRune(text, utf8.RuneError) {
		return text
	}
	offset := 0
	if tail {
		offset = js.Length() - int(utf16Units(text))
	}
	start := 0
	for i, ch := range text {
		if ch == utf8.RuneError && utf16.IsSurrogate(rune(js.CharAt(offset))) {
			if !tail {
				return text[:i]
			}
			start = i + utf8.RuneLen(ch)
		}
		offset += utf16.RuneLen(ch)
	}
	return text[start:]
}

func (r *Runtime) textPreview(js goja.String, maxBytes int) ExecResult {
	lookahead := min(maxBytes, math.MaxInt-previewRedactSlackBytes) + previewRedactSlackBytes
	first, last, total := r.stringEdges(js, lookahead)
	if total < 0 {
		total = utf16Units(js.String())
	}
	c := PreviewCoverage{Kind: "string", Total: total}
	if r.redact != nil {
		if total-utf16Units(first) <= utf16Units(last) {
			// Together the windows cover the entire string. Redact it once
			// so shrinking replacements cannot expose the same sample twice.
			whole := js.String()
			if masked := r.redact(whole); masked != whole {
				c.Redacted = true
				text, _ := fitPreview(masked, maxBytes)
				return ExecResult{HasResult: true, Preview: true, Truncated: true, Value: text, Coverage: c}
			}
		} else {
			a, b := r.redact(first), r.redact(last)
			c.Redacted = a != first || b != last
			first, last = a, b
		}
	}
	room := maxBytes - 2
	marker := truncatedResultSuffix
	if room < len(marker)+2*utf8.UTFMax {
		marker = "…"
	}
	if room < len(marker) {
		marker, last = "", ""
	}
	room -= len(marker)
	first = takeJSONText(first, (room+1)/2, false)
	last = takeJSONText(last, room/2, true)
	if !c.Redacted && !hasDirectString(js, r.hostStringType) {
		first = reproducibleEdge(js, first, false)
		last = reproducibleEdge(js, last, true)
	}
	c.Head, c.Tail = utf16Units(first), utf16Units(last)
	return ExecResult{
		HasResult: true, Preview: true, Truncated: true,
		Value: first + marker + last, Coverage: c,
	}
}
