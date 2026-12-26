package host_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/klarkxy/doro/internal/host"
	"github.com/klarkxy/doro/mode"
)

func TestManager_BusyTurnCanceledBeforeVMClose(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"CloseSession", host.ErrSessionClosed},
		{"Close", host.ErrHostClosed},
		{"CallerCancel", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, done := make(chan struct{}), make(chan struct{})
			reg := mode.NewStaticRegistry(nil)
			if err := reg.RegisterNative("gate", map[string]any{
				"enter": mode.NewSyncFunc("gate.enter", func(context.Context, []any) (any, error) {
					close(entered)
					return nil, nil
				}),
			}); err != nil {
				t.Fatal(err)
			}
			factory := host.ModeVMFactory(mode.Options{Modules: reg})
			mgr, err := host.NewManager(host.Config{VMFactory: func(ctx context.Context, spec host.VMSpec) (host.VM, error) {
				vm, err := factory(ctx, spec)
				if err != nil {
					return nil, err
				}
				// Let the real VM report cancellation before it sees Close.
				return &trackingVM{inner: vm, onClose: func() {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("Submit did not drain on cancellation")
					}
				}}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.Close()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			key := host.SessionKey{Name: "busy"}
			var got host.SubmitResult
			var submitErr error
			go func() {
				defer close(done)
				got, submitErr = mgr.Submit(ctx, key, mode.Request{Code: `require("gate").enter(); while (true) {}`}, host.SubmitOptions{})
			}()
			select {
			case <-entered:
			case <-done:
				t.Fatalf("Submit returned before entering the gate: %v", submitErr)
			}
			switch tc.want {
			case host.ErrSessionClosed:
				err = mgr.CloseSession(t.Context(), key)
			case host.ErrHostClosed:
				err = mgr.Close()
			default:
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			<-done

			for _, want := range []error{mode.ErrInterrupted, mode.ErrCanceled, context.Canceled} {
				if !errors.Is(submitErr, want) {
					t.Errorf("Submit error %v lost %v", submitErr, want)
				}
			}
			var vmErr *mode.Error
			if !errors.As(submitErr, &vmErr) || vmErr != got.Result.Error || got.Result.Status != mode.StatusInterrupted || !got.Result.StatePartial {
				t.Errorf("lost original interruption: result=%+v err=%v", got.Result, submitErr)
			}
			for _, closed := range []error{host.ErrSessionClosed, host.ErrHostClosed, mode.ErrClosed} {
				want := tc.want == closed || (tc.want != nil && closed == mode.ErrClosed)
				if errors.Is(submitErr, closed) != want {
					t.Errorf("errors.Is(%v, %v) = %t, want %t", submitErr, closed, !want, want)
				}
			}
		})
	}
}
