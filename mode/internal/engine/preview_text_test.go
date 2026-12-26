package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dop251/goja"
)

func TestJSONTextBudget(t *testing.T) {
	const text = "a\b\f\n\r\t\x01\x00<>\u2028\u2029&\"\\中文😀\ufffd"
	raw, _ := json.Marshal(text)
	for budget := 0; budget <= len(raw); budget++ {
		for _, tail := range []bool{false, true} {
			got := takeJSONText(text, budget, tail)
			b, _ := json.Marshal(got)
			if !utf8.ValidString(got) || len(b)-2 > budget {
				t.Fatalf("budget=%d tail=%t: %q", budget, tail, got)
			}
			if len(got) == len(text) {
				continue
			}
			var longer string
			if tail {
				_, width := utf8.DecodeLastRuneInString(text[:len(text)-len(got)])
				longer = text[len(text)-len(got)-width:]
			} else {
				_, width := utf8.DecodeRuneInString(text[len(got):])
				longer = text[:len(got)+width]
			}
			if b, _ := json.Marshal(longer); len(b)-2 <= budget {
				t.Fatalf("budget=%d tail=%t: %q could still fit", budget, tail, longer)
			}
		}
	}
}

func TestTextPreviewCoverage(t *testing.T) {
	vm := goja.New()
	for _, s := range []string{
		"first" + strings.Repeat("🌲中\n\t\\<>\u2028", 3000) + "last",
		strings.Repeat("a", 10000), strings.Repeat("😀", 5000),
		// Only fails the byte budget after JSON encoding.
		strings.Repeat("&", 50),
	} {
		codes := utf16.Encode([]rune(s))
		for _, js := range []goja.String{vm.ToValue(s).(goja.String), goja.StringFromUTF16(codes)} {
			for _, budget := range []int{1, 2, 3, 4, 5, 12, 24, 65, 127, 255} {
				r := Runtime{samplePreviews: true, maxResultBytes: budget}
				got := r.buildResult(vm, js)
				p, ok := got.Value.(string)
				b, _ := json.Marshal(p)
				c := got.Coverage
				if !ok || !got.Truncated || !got.Preview || !utf8.ValidString(p) || len(b) > max(2, budget) ||
					c.Kind != "string" || c.Total != int64(len(codes)) || c.Redacted || c.Head+c.Tail >= c.Total {
					t.Fatalf("budget=%d, n=%d: %+v (%d bytes)", budget, len(codes), got, len(b))
				}
				head := string(utf16.Decode(codes[:c.Head]))
				tail := string(utf16.Decode(codes[c.Total-c.Tail:]))
				if !strings.HasPrefix(p, head) || !strings.HasSuffix(p, tail) || strings.ContainsRune(p, utf8.RuneError) ||
					(budget >= 65 && (head == "" || tail == "")) {
					t.Fatalf("invalid sample %q, expected edges %q/%q", p, head, tail)
				}
			}
		}
	}
}

func TestTextPreviewMaskedEdges(t *testing.T) {
	vm := goja.New()
	const secret = "fixture-秘密-\n-\"-😀"
	r := Runtime{samplePreviews: true, maxResultBytes: 80, redact: func(s string) string { return strings.ReplaceAll(s, secret, "***") }}
	got := r.buildResult(vm, vm.ToValue(secret+strings.Repeat("0", 50000)+secret))
	p := got.Value.(string)
	if !got.Coverage.Redacted || !strings.HasPrefix(p, "***") || !strings.HasSuffix(p, "***") || strings.Contains(p, "秘密") {
		t.Fatal(got)
	}
}

func TestTextPreviewReproducibleUTF16Edges(t *testing.T) {
	vm := goja.New()
	r := Runtime{samplePreviews: true, maxResultBytes: 64}
	for _, tc := range []struct {
		name, source, head, tail string
	}{
		{"both", `"😀\ufffd\ud800BAD" + "x".repeat(10000) + "BAD\udfff\ufffd😀"`, "😀\ufffd", "\ufffd😀"},
		{"outermost", `"\udc00" + "x".repeat(10000) + "\ud800"`, "", ""},
		{"multiple", `"a\ud800b\ud800c" + "x".repeat(10000) + "c\udfffb\udfffa"`, "a", "a"},
		{"outside", `"\ufffd😀" + "x".repeat(40) + "\ud800" + "y".repeat(40) + "😀\ufffd"`, "\ufffd😀" + strings.Repeat("x", 17), strings.Repeat("y", 16) + "😀\ufffd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := vm.RunString(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			got := r.buildResult(vm, v)
			c := got.Coverage
			if !got.Preview || !got.Truncated || c.Redacted || c.Kind != "string" ||
				got.Value != tc.head+truncatedResultSuffix+tc.tail || c.Total != int64(v.(goja.String).Length()) ||
				c.Head != utf16Units(tc.head) || c.Tail != utf16Units(tc.tail) {
				t.Fatalf("unexpected sample: %+v", got)
			}
			// Compare inside JS. Converting the slices to Go would mask the same loss.
			for name, value := range map[string]any{"source": v, "head": tc.head, "tail": tc.tail, "n": c.Head, "start": c.Total - c.Tail} {
				if err := vm.Set(name, value); err != nil {
					t.Fatal(err)
				}
			}
			match, err := vm.RunString(`source.slice(0,n) === head && source.slice(start) === tail`)
			if err != nil || !match.ToBoolean() {
				t.Fatalf("samples differ from JS slices: %+v, %v", got, err)
			}
		})
	}
}

func TestTextPreviewRedactsOverlappingWindowsOnce(t *testing.T) {
	vm := goja.New()
	const budget = 64
	for _, pad := range []string{"x", "界", "😀"} {
		for _, imported := range []bool{false, true} {
			// Native windows count UTF-16 units, imported windows count bytes.
			width := int(utf16Units(pad))
			if imported {
				width = len(pad)
			}
			edge := strings.Repeat(pad, 3000/width)
			source := edge + "ONLY-ONCE" + edge
			var js goja.String
			if imported {
				js = vm.ToValue(source).(goja.String)
			} else {
				js = goja.StringFromUTF16(utf16.Encode([]rune(source)))
			}
			var calls int
			r := Runtime{samplePreviews: true, maxResultBytes: budget, redact: func(s string) string {
				calls++
				return strings.Trim(s, pad)
			}}
			got := r.buildResult(vm, js)
			if calls != 1 || got.Value != "ONLY-ONCE" || !got.Truncated || !got.Preview ||
				!got.Coverage.Redacted || got.Coverage.Total != utf16Units(source) {
				t.Fatalf("pad=%q imported=%v calls=%d: %+v", pad, imported, calls, got)
			}
		}
	}
}
