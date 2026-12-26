package mode_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klarkxy/doro/mode"
)

func TestAsyncContextCapturedAtDispatch(t *testing.T) {
	type sessionKey struct{}
	type callKey struct{}
	type callerKey struct{}
	var current atomic.Int32
	var captures atomic.Int32
	release := make(chan struct{})
	capture := mode.NewHostFunc(mode.HostFuncOptions{
		Name: "read", NoArgs: true,
		CaptureContext: func(ctx context.Context) context.Context {
			captures.Add(1)
			return context.WithValue(ctx, callKey{}, current.Load())
		},
	}, func(ctx context.Context, _ []any) (any, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
		}
		if ctx.Value(sessionKey{}) != "window" || ctx.Value(callerKey{}) != "caller" {
			return "missing parent", nil
		}
		return int64(ctx.Value(callKey{}).(int32)), nil
	})
	step := mode.NewSyncFunc("step", func(ctx context.Context, _ []any) (any, error) {
		if ctx.Value(sessionKey{}) != "window" {
			return "missing window", nil
		}
		current.Add(1)
		close(release)
		return true, nil
	})
	sess, err := mode.New(mode.Options{WithHostContext: func(ctx context.Context) context.Context {
		return context.WithValue(ctx, sessionKey{}, "window")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), callerKey{}, "caller"), 3*time.Second)
	defer cancel()
	res, err := sess.Submit(ctx, mode.Request{Inputs: map[string]any{"read": capture, "step": step}, Code: `
  try {await inputs.read(1)} catch(e) {}
  const first = inputs.read();
  inputs.step();
  [await first, await inputs.read()].join(",")
 `})
	if err != nil || res.Value != "0,1" || captures.Load() != 2 {
		t.Fatalf("dispatch: %+v, captures=%d, err=%v", res, captures.Load(), err)
	}
}

func TestWithHostContextInvalid(t *testing.T) {
	for _, modeName := range []string{"nil", "panic"} {
		t.Run(modeName, func(t *testing.T) {
			bad := func(ctx context.Context) context.Context {
				if modeName == "panic" {
					panic("bad callback")
				}
				return nil
			}
			if s, err := mode.New(mode.Options{WithHostContext: bad}); err == nil || s != nil {
				t.Fatalf("initialization accepted %s: %v", modeName, err)
			}
			type key struct{}
			s, err := mode.New(mode.Options{WithHostContext: func(ctx context.Context) context.Context {
				if ctx.Value(key{}) == true {
					return bad(ctx)
				}
				return ctx
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			res, err := s.Submit(context.WithValue(t.Context(), key{}, true), mode.Request{Code: "globalThis.bad=true"})
			if !errors.Is(err, mode.ErrInvalidInput) || res.TurnSeq != 0 {
				t.Fatalf("broken callback: %+v, %v", res, err)
			}
			res, err = s.Submit(t.Context(), mode.Request{Code: "typeof bad"})
			if err != nil || res.TurnSeq != 1 || res.Value != "undefined" {
				t.Fatalf("next turn: %+v, %v", res, err)
			}
		})
	}
}

func TestAsyncContextCaptureRejection(t *testing.T) {
	sess, err := mode.New(mode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	for _, want := range []string{"panicked", "returned nil"} {
		var entered atomic.Bool
		fn := mode.NewHostFunc(mode.HostFuncOptions{Name: "broken", CaptureContext: func(ctx context.Context) context.Context {
			if want == "panicked" {
				panic("fixture")
			}
			return nil
		}}, func(context.Context, []any) (any, error) { entered.Store(true); return nil, nil })
		res, err := sess.Submit(t.Context(), mode.Request{Inputs: map[string]any{"broken": fn}, Code: "await inputs.broken().catch(e => String(e))"})
		msg, _ := res.Value.(string)
		if err != nil || entered.Load() || !strings.Contains(msg, want) {
			t.Fatalf("want %q, got %q, handler called=%v err=%v", want, msg, entered.Load(), err)
		}
	}
}
