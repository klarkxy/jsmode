package mode_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klarkxy/doro/mode"
)

func TestInterruptRunningSubscriberPreservesSharedReactions(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"host deadline", mode.ErrTimeout},
		{"explicit interrupt", mode.ErrInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, err := mode.New(mode.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				load := mode.NewFunc("load", func(ctx context.Context, _ []any) (any, error) {
					time.Sleep(10 * time.Millisecond)
					return "ok", ctx.Err()
				})
				// The first handler queues a second reaction. The timer registers
				// another subscriber after the interruptible one, in the same batch.
				_, err = s.Submit(t.Context(), mode.Request{
					Code: `const shared = inputs.load(), events = [];
						const first = shared.then(v => { events.push("first"); return v })
							.then(v => { events.push("chain"); return v + "1" });
						const last = sleep(5).then(() => shared.then(v => {
							events.push("last"); return v + "2"
						}));`,
					Inputs: map[string]any{"load": load},
				})
				if err != nil {
					t.Fatal(err)
				}

				parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				ctx := delayedDeadline{parent, time.Now().Add(time.Second)}
				block := mode.NewSyncFunc("block", func(ctx context.Context, _ []any) (any, error) {
					if tc.want == mode.ErrInterrupted {
						s.InterruptTop()
					}
					<-ctx.Done()
					return nil, ctx.Err()
				})
				got, err := s.Submit(ctx, mode.Request{
					Code: `await shared.then(() => {
						events.push("entered");
						try { inputs.block(); events.push("returned") }
						catch { events.push("caught") }
						finally { events.push("finally") }
					}).catch(() => events.push("resumed"))`,
					Inputs: map[string]any{"block": block},
				})
				if !errors.Is(err, tc.want) || got.SessionClosed || parent.Err() != nil {
					t.Fatalf("expected soft %v before parent cancellation: %+v, err=%v", tc.want, got, err)
				}
				got, err = s.Submit(t.Context(), mode.Request{
					Code:    `[await first, await last, await shared, ...events].join("|")`,
					Timeout: time.Second,
				})
				if err != nil || got.Value != "ok1|ok2|ok|first|entered|last|chain" || len(got.BackgroundLogs) != 0 {
					t.Fatalf("pending or misordered subscribers: %+v, err=%v", got, err)
				}
			})
		})
	}
}

func TestPromiseSubscriberCompatibility(t *testing.T) {
	s, err := mode.New(mode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Submit(t.Context(), mode.Request{
		Code: `class Derived extends Promise {}
			const thrown = {}, order = [];
			const handler = new Proxy(v => { order.push(v); throw thrown }, {});
			const chain = Derived.resolve("first").then(handler)
				.catch(e => { order.push("caught"); return e === thrown })
				.finally(() => order.push("finally"));
			Promise.resolve().then(() => order.push("second"));
			const identity = await chain;
			[chain instanceof Derived, identity, ...order].join("|")`,
		Timeout: time.Second,
	})
	if err != nil || got.Value != "true|true|first|second|caught|finally" || len(got.BackgroundLogs) != 0 {
		t.Fatalf("chained subscriber: %+v, err=%v", got, err)
	}
}
