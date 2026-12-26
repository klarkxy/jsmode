package window

import (
	"context"
	"testing"

	"github.com/klarkxy/doro/mode"
)

func TestInteractiveSessionHelpUsesRealExports(t *testing.T) {
	for _, save := range []bool{false, true} {
		cfg := Config{}
		if save {
			cfg.SaveFileFunc = func(context.Context, string, []byte) (string, error) {
				t.Error("help invoked session.save")
				return "", nil
			}
		}
		w, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		s := w.currentSession()
		res, err := s.Submit(t.Context(), mode.Request{
			Inputs: map[string]any{"save": save},
			Code: `
				const markers = {status:"floor_depth", history:"folded_result", show:"logs_dropped",
					set:"result_fold", reset:"Live bindings", close:"discarded", archive:"host-managed", restore:"skipped"};
				const details = Object.entries(markers).every(([key, marker]) =>
					help(session[key]).includes(marker) && help(session[key]).includes("Example:"));
				details && dir().includes("session") && help().includes("Host globals") &&
					help("session").includes("session.show(n)") && !require.available().includes("session") &&
					help(session.history).includes("(sync)") && help(session.archive).includes("(async)") &&
					help(session).includes("session.save") === inputs.save &&
					help(session.save).includes("overwrite") === inputs.save
			`,
		})
		if err != nil || res.Value != true {
			t.Fatalf("save=%v: %+v, %v", save, res, err)
		}
	}
}
