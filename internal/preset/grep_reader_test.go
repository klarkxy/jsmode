package preset

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func testGrepPage(mode string, contextLines int) *grepPage {
	return &grepPage{
		grepMode: mode, contextLines: contextLines, maxMatches: 100,
		matcher: func(line []byte) bool { return bytes.Contains(line, []byte("hit")) },
		matches: make([]any, 0),
	}
}

func TestGrepReaderEarlyStop(t *testing.T) {
	var buffers grepBuffers
	for _, tc := range []struct {
		prefix string
		hits   int
	}{
		{"hit\r\n", 1},
		{"hit\r\n\x00", 0},
		{"hit\n" + strings.Repeat("x", 8187) + "\x00", 0},
		{"hit\n" + strings.Repeat("x", 8188) + "\x00", 1},
	} {
		text := tc.prefix + strings.Repeat("x", 256<<10)
		r := strings.NewReader(text)
		p := testGrepPage("files", 0)
		if err := p.scanReader(t.Context(), &buffers, r, int64(len(text)), "test.txt"); err != nil {
			t.Fatal(err)
		}
		if len(p.matches) != tc.hits || len(text)-r.Len() > 8192 {
			t.Fatalf("prefix length=%d hits=%d bytes read=%d", len(tc.prefix), len(p.matches), len(text)-r.Len())
		}
	}
}

func TestGrepPagingDiscardsLateReadFailure(t *testing.T) {
	for _, offset := range []int{0, 1} {
		page := testGrepPage("content", 0)
		page.offset, page.maxMatches = offset, 1
		var buffers grepBuffers
		data := "hit one\nhit two\n" + strings.Repeat("filler\n", 32000)
		bad := io.MultiReader(strings.NewReader(data), iotest.ErrReader(errors.New("late read failure")))
		if err := page.scanReader(t.Context(), &buffers, bad, int64(len(data)), "a.txt"); err != nil || page.seenItems != 0 || len(page.matches) != 0 || page.truncated {
			t.Errorf("partial file at offset %d: page=%+v err=%v", offset, page, err)
			continue
		}
		good := strings.NewReader("hit three\nhit four\n")
		err := page.scanReader(t.Context(), &buffers, good, 20, "b.txt")
		if (err != nil && !errors.Is(err, errGrepLimitReached)) || len(page.matches) != 1 || page.matches[0].(map[string]any)["line"] != int64(offset+1) {
			t.Errorf("later file at offset %d: %v, %v", offset, page.matches, err)
		}
	}
}

func TestGrepReaderFailedFileDoesNotConsumePage(t *testing.T) {
	for _, lines := range []int{0, 2} {
		p := testGrepPage("content", lines)
		p.offset = 1
		p.maxMatches = 5
		var buffers grepBuffers
		data := "hit\n" + strings.Repeat("abcdefghijklmn\n", 600) + "hit\n" + strings.Repeat("ok\n", 100)
		broken := io.MultiReader(strings.NewReader(data), iotest.ErrReader(errors.New("fixture failure")))
		if err := p.scanReader(t.Context(), &buffers, broken, int64(len(data)), "broken.txt"); err != nil {
			t.Fatal(err)
		}
		if len(p.matches) != 0 || p.seenItems != 0 || p.emittedContextLines != 0 || p.emittedBytes != 0 || p.truncated {
			t.Fatalf("context=%d failed read changed page: %+v", lines, p)
		}
		if err := p.scanReader(t.Context(), &buffers, strings.NewReader(data), int64(len(data)), "good.txt"); err != nil {
			t.Fatal(err)
		}
		if len(p.matches) != 1 || p.matches[0].(map[string]any)["path"] != "good.txt" || p.seenItems != 2 {
			t.Fatalf("page: %+v", p)
		}
	}
}

func TestGrepReaderLongLinesAndRetainedContext(t *testing.T) {
	var buffers grepBuffers
	p := testGrepPage("content", 2)
	// Retained context must survive scanner buffer reuse, CRLF splits and
	// multiple rotations through the context window before the next match.
	text := strings.Repeat("unused\n", 10000) + "before1\r\nbefore2\r\nhit1\nbetween1\nbetween2\nhit2\n后1\n后2\n" +
		strings.Repeat("无", 80000) + "\r\nleft1\nleft2\nhit3"
	if err := p.scanReader(t.Context(), &buffers, strings.NewReader(text), int64(len(text)), "lines"); err != nil {
		t.Fatal(err)
	}
	if len(p.matches) != 2 {
		t.Fatalf("hunks: %+v", p.matches)
	}
	for i, want := range [][]string{{"before1", "before2", "hit1", "between1", "between2", "hit2", "后1", "后2"}, {"left1", "left2", "hit3"}} {
		lines := p.matches[i].(map[string]any)["lines"].([]any)
		got := make([]string, len(lines))
		for j, v := range lines {
			got[j] = v.(map[string]any)["text"].(string)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("hunk %d: %q, want %q", i, got, want)
		}
	}
}

func TestGrepReaderExactCap(t *testing.T) {
	if testing.Short() {
		t.Skip("single 16 MiB line")
	}
	var buffers grepBuffers
	line := strings.Repeat("x", maxGrepFileBytes-3) + "hit"
	p := testGrepPage("count", 0)
	if err := p.scanReader(t.Context(), &buffers, strings.NewReader(line), maxGrepFileBytes, "long.txt"); err != nil {
		t.Fatal(err)
	}
	if len(p.matches) != 1 || p.matches[0].(map[string]any)["count"] != int64(1) {
		t.Fatalf("exact cap: %+v", p)
	}
}

func TestGrepReaderCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var buffers grepBuffers
	r := testReaderFunc(func(b []byte) (int, error) { cancel(); return copy(b, "hit"), io.EOF })
	if err := testGrepPage("files", 0).scanReader(ctx, &buffers, r, 3, "test"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestGrepReaderCancelDuringRefill(t *testing.T) {
	for _, stop := range []int{1, 4} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		r := testReaderFunc(func(b []byte) (int, error) {
			calls++
			if calls == stop {
				cancel()
			}
			if calls > stop {
				return 0, io.EOF
			}
			return copy(b, strings.Repeat("x", 4096)), nil
		})
		err := testGrepPage("files", 0).scanReader(ctx, &grepBuffers{}, r, 100000, "test")
		cancel()
		if !errors.Is(err, context.Canceled) || calls != stop {
			t.Errorf("cancel on refill %d: err=%v, reads=%d", stop, err, calls)
		}
	}
}

func TestGrepReaderOffsetAndLongLines(t *testing.T) {
	const secret = "fixture-0123456789"
	hit := "hit" + strings.Repeat("x", maxGrepLineChars-5) + secret + "后"
	line := strings.Repeat("字", maxGrepLineChars)
	for _, scrub := range []*SecretScrubber{nil, NewSecretScrubber(secret)} {
		for _, contextLines := range []int{0, 1} {
			p := testGrepPage("content", contextLines)
			p.offset, p.maxMatches, p.secrets = 1, 1, scrub
			data := "hit\na\nb\n" + line + "\n" + hit + "\nx\ny\nz\nhit\n"
			err := p.scanReader(t.Context(), &grepBuffers{}, strings.NewReader(data), int64(len(data)), "f")
			if !errors.Is(err, errGrepLimitReached) || !p.truncated || p.truncatedReason != "maxMatches" || len(p.matches) != 1 {
				t.Fatalf("ctx=%d page=%+v err=%v", contextLines, p, err)
			}
			row := p.matches[0].(map[string]any)
			if contextLines > 0 {
				lines := row["lines"].([]any)
				if got := lines[0].(map[string]any)["text"]; got != truncateUTF8Bytes(line, maxGrepLineChars)+"..." {
					t.Fatalf("preceding context truncated mid-rune: %v", got)
				}
				row = lines[1].(map[string]any)
			}
			want := truncateUTF8Bytes(scrub.Redact(hit), maxGrepLineChars) + "..."
			if row["text"] != want || row["line"] != int64(5) {
				t.Fatalf("wrong page or masking at output boundary: %v", row)
			}
		}
	}
}

func BenchmarkGrepPaging(b *testing.B) {
	for _, tc := range []struct {
		name, text      string
		offset, context int
	}{
		{"Tiny", "hit\n", 0, 0},
		{"DeepPage", strings.Repeat("hit file completed an event\r\n", 50002), 50000, 0},
		{"LongLine", strings.Repeat("y", 4<<20) + "hit\n", 0, 0},
		{"LongContext", strings.Repeat("y", 4<<20) + "\nhit\n", 0, 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				p := testGrepPage("content", tc.context)
				p.offset, p.maxMatches = tc.offset, 1
				err := p.scanReader(b.Context(), &grepBuffers{}, strings.NewReader(tc.text), int64(len(tc.text)), "file.log")
				if (err != nil && !errors.Is(err, errGrepLimitReached)) || len(p.matches) != 1 {
					b.Fatalf("grep: err=%v, results=%d", err, len(p.matches))
				}
			}
		})
	}
}
