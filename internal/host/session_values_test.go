package host

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klarkxy/doro/mode"
)

func historyJSWindow(t testing.TB, records []TurnRecord) *mode.Session {
	t.Helper()
	m, key := historyManager(t, 0)
	m.mu.Lock()
	for _, rec := range records {
		m.sessions[key].recordTurnLocked(rec, 0)
	}
	m.sessions[key].turnCount = len(records)
	m.mu.Unlock()
	reg := mode.NewStaticRegistry(nil)
	if err := reg.RegisterNative("session", SessionModuleExports(m, key)); err != nil {
		t.Fatal(err)
	}
	window, err := mode.New(mode.Options{Modules: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { window.Close() })
	return window
}

func TestHistoryJSValues(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 67000000, time.FixedZone("offset", 19800))
	rows := []TurnRecord{
		{Turn: 1, VMGeneration: 3, Participant: "用户", Timestamp: now, Duration: 3 * time.Second, Code: "x = '中文'", Status: mode.StatusCompleted, HasResult: true, ResultSummary: "<a>🌳"},
		{Turn: 2, VMGeneration: 4, Status: mode.Status("failed"), ErrorMessage: "failure\nline2"},
	}
	s := historyJSWindow(t, rows)
	for _, limit := range []string{"", "1"} {
		res, err := s.Submit(t.Context(), mode.Request{Code: `await require("session").history(` + limit + `)`})
		if err != nil || res.Status != mode.StatusCompleted {
			t.Fatal(res, err)
		}
		var expected []HistoryEntryView
		for _, r := range rows {
			if limit != "" && r.Turn == 1 {
				continue
			}
			expected = append(expected, HistoryEntryView{TurnSeq: r.Turn, Turn: r.Turn, VMGeneration: r.VMGeneration, Actor: r.Participant, Participant: r.Participant, Timestamp: r.Timestamp, Duration: r.Duration, Code: r.Code, Status: r.Status, HasResult: r.HasResult, ResultSummary: r.ResultSummary, ErrorMessage: r.ErrorMessage})
		}
		want, err := json.Marshal(expected)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(res.Value)
		if err != nil {
			t.Fatal(err)
		}
		var a, b []any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("limit %s: got %s want %s", limit, got, want)
		}
	}
}

func TestTurnSummaryMatchesJSONPrefix(t *testing.T) {
	for _, text := range []string{"", strings.Repeat("汉😀", 500), strings.Repeat("\xff", 1000), strings.Repeat("a", 250) + "\u2028&<😀>", strings.Repeat("a", 254) + "🌳 more"} {
		for _, v := range []any{text, map[string]any{"key": text}, []any{text, true}} {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			got, msg := summarizeModeResult(mode.Result{HasResult: true, Value: v})
			if want := truncateUTF8(string(raw), maxTurnSummaryBytes); got != want || msg != "" {
				t.Fatalf("%T: got %q, want %q", v, got, want)
			}
		}
	}
}

func BenchmarkSessionHistoryJS(b *testing.B) {
	records := make([]TurnRecord, 2048)
	for i := range records {
		records[i] = TurnRecord{Turn: i + 1, VMGeneration: 1, Participant: "model", Timestamp: time.Unix(1750000000+int64(i), 123456789).UTC(), Duration: time.Millisecond, Code: "rows.filter(x => x.ok).length", Status: mode.StatusCompleted, HasResult: true, ResultSummary: "4"}
	}
	for _, n := range []int{5, 128, len(records)} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			s := historyJSWindow(b, records)
			req := mode.Request{Code: fmt.Sprintf(`(await require("session").history(%d)).length`, n)}
			b.ReportAllocs()
			for b.Loop() {
				got, err := s.Submit(b.Context(), req)
				if err != nil || got.Value != int64(n) {
					b.Fatal(got.Status, got.Error, err)
				}
			}
		})
	}
}

func BenchmarkTurnSummary(b *testing.B) {
	large := strings.Repeat("测试文档🌳", 3900)
	for _, tc := range []struct {
		name string
		v    any
	}{
		{"Small", "check"},
		{"String", large},
		{"Object", map[string]any{"text": large, "truncated": false}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			result := mode.Result{HasResult: true, Value: tc.v}
			b.ReportAllocs()
			for b.Loop() {
				if summary, _ := summarizeModeResult(result); len(summary) == 0 {
					b.Fatal("empty summary")
				}
			}
		})
	}
}
