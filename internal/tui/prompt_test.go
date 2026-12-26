package tui

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nyaosorg/go-readline-ny/keys"
	"github.com/nyaosorg/go-ttyadapter/auto"
)

type promptEditor struct {
	read    func(context.Context, string) (string, error)
	history []string
}

func (e *promptEditor) ReadLine(ctx context.Context, prompt string) (string, error) {
	return e.read(ctx, prompt)
}

func (e *promptEditor) AddHistory(entry string) { e.history = append(e.history, entry) }
func (*promptEditor) Close() error              { return nil }

func TestPromptLateBorrowDuringMainRead(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		name := "superseded main prompt retries"
		if canceled {
			name = "already canceled borrow leaves main input intact"
		}
		t.Run(name, func(t *testing.T) {
			ed := &promptEditor{}
			var submitted []string
			ui := New(Config{
				Editor: ed, Stdout: io.Discard, Stderr: io.Discard,
				Backend: WindowBackendFunc{SubmitFunc: func(_ context.Context, req SubmitRequest, _ func(WindowEvent) error) (SubmitOutcome, error) {
					submitted = append(submitted, req.Code)
					return SubmitOutcome{Exit: true}, nil
				}},
			})
			defer ui.Close()
			borrow, cancel := context.WithCancel(t.Context())
			defer cancel()
			if canceled {
				cancel()
			}
			reads := 0
			ed.read = func(context.Context, string) (string, error) {
				reads++
				switch reads {
				case 1:
					// A detached callback reaches the TUI after the main read started.
					_, err := ui.PromptAskInput(borrow, 1, false)
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("borrow: %v", err)
					}
					return "41", nil
				case 2:
					cancel()
					return ".mode ai", nil
				case 3:
					return "42", nil
				}
				return "", io.EOF
			}
			if err := ui.Run(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := []string{"42"}
			if canceled {
				want = []string{"41"}
			}
			if !slices.Equal(submitted, want) || !slices.Equal(ed.history, want) {
				t.Fatalf("submitted %q, history %q, want %q", submitted, ed.history, want)
			}
		})
	}
}

func TestPromptInterruptAfterToolTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pilot := &auto.Pilot{Text: []string{"draft", keys.CtrlC}}
		ed := NewReadlineEditor(ReadlineConfig{Writer: io.Discard, Tty: pilot})
		defer ed.Close()
		ui := New(Config{Editor: ed, Stdout: io.Discard, Stderr: io.Discard})
		defer ui.Close()
		turn, finish := ui.InterruptController().BeginExecution(t.Context(), nil)
		defer finish()
		tool, cancel := context.WithTimeout(turn, time.Second)
		defer cancel()
		pilot.OnGetKey = func(p *auto.Pilot) error {
			if p.Text[0] == keys.CtrlC {
				<-tool.Done()
				if !errors.Is(tool.Err(), context.DeadlineExceeded) || turn.Err() != nil {
					t.Fatal("expected only the tool deadline to expire")
				}
			}
			return nil
		}
		_, _, err := ui.PromptAnswer(tool, "doro", 2, "continue?", false)
		if !errors.Is(err, ErrInterrupted) || !errors.Is(turn.Err(), context.Canceled) {
			t.Fatalf("nested Ctrl+C = %v, turn = %v", err, turn.Err())
		}
		time.Sleep(time.Second)
		if out := finish(); !out.SoftInterrupted || out.HardDestroyed || len(ed.History()) != 0 {
			t.Fatalf("interrupt = %+v, history = %q", out, ed.History())
		}
	})
}

func TestPromptStaleInterruptCannotCancelAnotherReadOrTurn(t *testing.T) {
	for _, newTurn := range []bool{false, true} {
		name := "new prompt"
		if newTurn {
			name = "new turn"
		}
		t.Run(name, func(t *testing.T) {
			ed := &promptEditor{}
			ui := New(Config{Editor: ed, Stdout: io.Discard, Stderr: io.Discard})
			defer ui.Close()
			ic := ui.InterruptController()
			turn, finish := ic.BeginExecution(t.Context(), nil)
			defer func() { finish() }()
			ed.read = func(context.Context, string) (string, error) {
				if newTurn {
					finish()
					turn, finish = ic.BeginExecution(t.Context(), nil)
				} else {
					ed.read = func(context.Context, string) (string, error) { return "42", nil }
					if got, err := ui.PromptAskInput(turn, 2, false); err != nil || got != "42" {
						t.Fatalf("new prompt: %q, %v", got, err)
					}
				}
				return "", ErrInterrupted
			}
			_, err := ui.PromptAskInput(turn, 1, false)
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrInterrupted) || turn.Err() != nil {
				t.Fatalf("stale interrupt = %v, active turn = %v", err, turn.Err())
			}
			if outcome := finish(); outcome.SoftInterrupted || outcome.HardDestroyed {
				t.Fatalf("active turn was interrupted: %+v", outcome)
			}
		})
	}
}
