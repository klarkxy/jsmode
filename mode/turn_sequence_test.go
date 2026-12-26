package mode_test

import (
	"errors"
	"testing"

	"github.com/klarkxy/doro/mode"
)

func TestLogicalTurnNumbers(t *testing.T) {
	s, err := mode.New(mode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, bad := range []int64{-1, mode.MaxSafeInteger + 1} {
		res, err := s.Submit(t.Context(), mode.Request{MinTurnSeq: bad, Code: "1"})
		if !errors.Is(err, mode.ErrInvalidInput) || res.TurnSeq != 0 {
			t.Fatalf("invalid seq %d: %+v %v", bad, res, err)
		}
	}
	for _, tc := range []struct {
		req   mode.Request
		seq   int64
		value any
	}{
		{mode.Request{Internal: true, MinTurnSeq: 1000, Code: "void 0"}, 0, nil},
		{mode.Request{MinTurnSeq: 40, Code: "42"}, 40, int64(42)},
		{mode.Request{MinTurnSeq: 3, Code: "_40+1"}, 41, int64(43)},
		{mode.Request{Code: "_41+1"}, 42, int64(44)},
	} {
		got, err := s.Submit(t.Context(), tc.req)
		if err != nil || got.TurnSeq != tc.seq || (!tc.req.Internal && got.Value != tc.value) {
			t.Fatalf("%s: %+v %v", tc.req.Code, got, err)
		}
	}
	bad, err := s.Submit(t.Context(), mode.Request{MinTurnSeq: 90, Code: "const x=("})
	if err == nil || bad.TurnSeq != 90 || bad.Error == nil || bad.Error.Filename != "turn-90.js" {
		t.Fatalf("syntax error: %+v %v", bad, err)
	}
	next, err := s.Submit(t.Context(), mode.Request{Code: "[_42,typeof _90,typeof _1].join('|')"})
	if err != nil || next.TurnSeq != 91 || next.Value != "44|undefined|undefined" {
		t.Fatalf("after syntax error: %+v %v", next, err)
	}
}
