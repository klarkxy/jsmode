package mode_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klarkxy/doro/mode"
)

func TestBackgroundCallKeepsOriginalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := mode.New(mode.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		type key struct{}
		caller, cancel := context.WithTimeout(context.WithValue(t.Context(), key{}, "caller"), time.Minute)
		defer cancel()
		deadline, _ := caller.Deadline()
		started := make(chan context.Context, 1)
		wait := mode.NewFunc("wait", func(ctx context.Context, _ []any) (any, error) {
			started <- ctx
			<-ctx.Done()
			return nil, ctx.Err()
		})
		_, err = s.Submit(caller, mode.Request{
			Code:    `const pending = inputs.wait().catch(e => String(e))`,
			Inputs:  map[string]any{"wait": wait},
			Timeout: time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		cancel() // The request is over. Its earlier deadline still bounds the host call.
		call := <-started
		if got, ok := call.Deadline(); !ok || !got.Equal(deadline) || call.Value(key{}) != "caller" || call.Err() != nil {
			t.Fatalf("call after submit: deadline=%v, value=%v, err=%v", got, call.Value(key{}), call.Err())
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if !errors.Is(call.Err(), context.DeadlineExceeded) {
			t.Fatalf("call after deadline: %v", call.Err())
		}
		got, err := s.Submit(t.Context(), mode.Request{Code: `(await pending).includes("deadline exceeded")`})
		if err != nil || got.Value != true || len(got.BackgroundLogs) != 0 {
			t.Fatalf("late rejection: %+v, err=%v", got, err)
		}
	})
}

func TestForegroundCallCannotCatchItsOwnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := mode.New(mode.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		wait := mode.NewFunc("wait", func(ctx context.Context, _ []any) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		got, err := s.Submit(t.Context(), mode.Request{
			Code:    `let handled = false; try { await inputs.wait() } catch { handled = true }`,
			Inputs:  map[string]any{"wait": wait},
			Timeout: time.Second,
		})
		if !errors.Is(err, mode.ErrTimeout) || got.SessionClosed {
			t.Fatalf("expected a soft timeout, got %+v, err=%v", got, err)
		}
		got, err = s.Submit(t.Context(), mode.Request{Code: "handled"})
		if err != nil || got.Value != false || len(got.BackgroundLogs) != 0 {
			t.Fatalf("aborted continuation resumed: %+v, err=%v", got, err)
		}
	})
}
