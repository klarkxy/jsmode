package engine

import (
	"encoding/json"
	"testing"
)

func TestSampledPreviewFloatBoundary(t *testing.T) {
	for _, number := range []string{"1e-7", "-1e-8", "1.23e-6", "1234567.89", "1e20", "1.23e24"} {
		t.Run(number, func(t *testing.T) {
			r, err := NewRuntime(RuntimeOptions{SamplePreviews: true})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			// A preflight overestimate can also reject a later string in
			// the same array, before the final JSON size check.
			code := `[` + number + `,"tail"]`
			v := mustEval(t, r, code, nil)
			raw, err := json.Marshal(v.Value)
			if err != nil || v.Preview {
				t.Fatal(v, err)
			}
			for _, delta := range []int{-1, 0, 1} {
				r.maxResultBytes = len(raw) + delta
				got := mustEval(t, r, code, nil)
				if got.Truncated != (delta < 0) || got.Preview != got.Truncated {
					t.Errorf("value=%s budget=%d: %+v", raw, len(raw)+delta, got)
				}
			}
		})
	}
}
