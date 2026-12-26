package engine

import (
	"io"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
)

// Sample a non-ASCII Go string once on the event loop. Calling Reader on
// every value allocates, and imported strings can change their reader after JS
// inspects .length. This is only a fast path: both callers check the exact
// UTF-8 byte count regardless of the representation.
func (r *Runtime) importedStringType(vm *goja.Runtime) reflect.Type {
	if r.hostStringType == nil {
		r.hostStringType = reflect.TypeOf(vm.ToValue("UTF-8 host string ✓"))
	}
	return r.hostStringType
}

func hasDirectString(v goja.String, imported reflect.Type) bool {
	t := reflect.TypeOf(v)
	return t.Kind() == reflect.String || t == imported
}

// String() maps unpaired UTF-16 code units to U+FFFD. Only values containing
// that rune need a second look. A genuine U+FFFD is valid and must round-trip.
func hasLoneSurrogate(v goja.String, decoded string) bool {
	if !strings.ContainsRune(decoded, utf8.RuneError) {
		return false
	}
	reader := v.Reader()
	for {
		if _, _, err := reader.ReadRune(); err != nil {
			return err == goja.InvalidRuneError
		}
	}
}

// A UTF-16 code unit needs at least one byte in UTF-8. Direct strings
// already have a Go string, so avoid forcing a UTF-16 copy via Length.
func fitJSString(js goja.String, imported reflect.Type, limit int) (string, bool) {
	if hasDirectString(js, imported) {
		s := js.String()
		return s, len(s) <= limit
	}
	units := js.Length()
	if units > limit {
		return "", false
	}
	var s string
	if units <= 128 {
		s = js.String()
	} else {
		s = readUTF8Prefix(js.Reader(), units, limit)
	}
	return s, len(s) <= limit
}

// previewString includes one extra rune when clipping to tell the caller
// that the original did not fit. Keep direct strings as-is for cheap slicing.
func previewString(js goja.String, limit int) string {
	if reflect.TypeOf(js).Kind() == reflect.String {
		return js.String()
	}
	reader := js.Reader()
	if _, direct := reader.(*strings.Reader); direct {
		return js.String()
	}
	units := js.Length()
	if units <= 128 {
		return js.String()
	}
	return readUTF8Prefix(reader, units, limit)
}

func readUTF8Prefix(reader io.RuneReader, units, limit int) string {
	var prefix strings.Builder
	// One UTF-16 unit expands to at most three UTF-8 bytes. Cap the
	// initial allocation too when a caller disables the usual byte limit.
	hint := min(units, math.MaxInt/3) * 3
	prefix.Grow(min(hint, min(limit, math.MaxInt-utf8.UTFMax)+utf8.UTFMax, 8<<20))
	for prefix.Len() <= limit {
		ch, _, err := reader.ReadRune()
		if err == goja.InvalidRuneError {
			// Match String() for an unpaired JavaScript surrogate.
			ch = utf8.RuneError
		} else if err != nil {
			break
		}
		prefix.WriteRune(ch)
	}
	return prefix.String()
}
