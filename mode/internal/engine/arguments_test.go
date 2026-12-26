package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
)

// Only the engine knows the concrete JS exception type. The public
// session test independently checks its exposed stack and host cause.
func TestSyncArgumentExceptionChain(t *testing.T) {
	r, err := NewRuntime(RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cause := &InputError{Category: ErrInvalidArgument, Path: "arg[0]", Message: "bad input"}
	fn := NewSyncFunc("check", func(context.Context, []any) (any, error) { return nil, cause })
	_, err = r.Eval(t.Context(), `
		const original = Promise.prototype.then
		Promise.prototype.then = function() { Promise.prototype.then = original; inputs.fn() }
		1`, map[string]any{"fn": fn})
	var ex *goja.Exception
	if !errors.As(err, &ex) || !errors.Is(err, cause) || len(ex.Stack()) == 0 {
		t.Fatalf("missing synchronous exception, stack or cause: %v", err)
	}
}

func TestArgumentGetterOverflowAfterAwait(t *testing.T) {
	for _, syncCall := range []bool{true, false} {
		name := "async"
		if syncCall {
			name = "sync"
		}
		t.Run(name, func(t *testing.T) {
			r, err := NewRuntime(RuntimeOptions{MaxCallStackSize: 32})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			var calls atomic.Int32
			fn := NewHostFunc(HostFuncOptions{Name: "echo", Sync: syncCall}, func(_ context.Context, args []any) (any, error) {
				calls.Add(1)
				return args[0], nil
			})
			inputs := map[string]any{"echo": fn}
			const call = `await inputs.echo(null, {get secret() { return this.secret }})`
			// A lost rejection previously left the turn waiting until cancellation.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err = r.Eval(ctx, "await sleep(1); "+call, inputs)
			var ev *EvalError
			if !errors.As(err, &ev) || ev.Kind != ErrKindRuntime ||
				!strings.Contains(ev.Message, "TypeError:") || !strings.Contains(ev.Message, "arg[1]") ||
				strings.Contains(ev.Message, "secret") {
				t.Fatalf("expected a bounded argument failure after await, got %v", err)
			}

			got := mustEval(t, r, `
				await sleep(1)
				let caught = false
				try { `+call+` } catch (e) { caught = e instanceof TypeError }
				caught && await inputs.echo(42)
			`, inputs)
			if got.Value != int64(42) || calls.Load() != 1 {
				t.Fatalf("after recovery: value=%v, handler calls=%d", got.Value, calls.Load())
			}
		})
	}
}
