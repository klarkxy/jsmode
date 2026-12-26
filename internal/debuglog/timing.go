package debuglog

import (
	"context"
	"maps"
	"sync"
	"time"
)

// HostTiming summarizes one fixed operation category. No argument, path,
// command, tool/server identifier or result is collected here.
type HostTiming struct {
	Calls   int   `json:"calls"`
	Errors  int   `json:"errors,omitempty"`
	Pending int   `json:"pending,omitempty"`
	TotalUS int64 `json:"total_us"`
	MaxUS   int64 `json:"max_us"`
}

// Profile is a point-in-time summary of a single MCP submission. ActiveUS is
// the union of timed intervals, counting concurrently running calls only once.
// Per-operation totals cover finished handlers and can exceed wall time.
type Profile struct {
	LookupUS   int64                 `json:"lookup_us,omitempty"`
	ActiveUS   int64                 `json:"active_us"`
	Operations map[string]HostTiming `json:"operations,omitempty"`
}

type timerKey struct{}

// Timer is owned by one run_code invocation. Its context follows foreground
// HostFuncs, but is never installed on the persistent VM or on unrelated turns.
type Timer struct {
	mu        sync.Mutex
	start     time.Time
	lookup    time.Duration
	active    time.Duration
	busySince time.Time
	pending   int
	ops       map[string]HostTiming
}

func Start(ctx context.Context) (context.Context, *Timer) {
	t := &Timer{start: time.Now()}
	return context.WithValue(ctx, timerKey{}, t), t
}

// Resolved marks the end of named-session lookup, before dispatch to the VM.
func (t *Timer) Resolved() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lookup = time.Since(t.start)
}

func (t *Timer) begin(op string) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.pending == 0 {
		t.busySince = now
	}
	t.pending++
	if t.ops == nil {
		t.ops = make(map[string]HostTiming)
	}
	v := t.ops[op]
	v.Calls++
	v.Pending++
	t.ops[op] = v
	return now
}

func (t *Timer) end(op string, start time.Time, success bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	t.pending--
	if t.pending == 0 {
		t.active += now.Sub(t.busySince)
	}
	v := t.ops[op]
	v.Pending--
	if !success {
		v.Errors++
	}
	us := now.Sub(start).Microseconds()
	v.TotalUS += us
	v.MaxUS = max(v.MaxUS, us)
	t.ops[op] = v
}

// Snapshot may race with fire-and-forget calls. Copy their counters under
// lock so a late completion cannot mutate a record being encoded.
func (t *Timer) Snapshot() (time.Duration, *Profile) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	active := t.active
	if t.pending > 0 {
		active += now.Sub(t.busySince)
	}
	return now.Sub(t.start), &Profile{
		LookupUS: t.lookup.Microseconds(), ActiveUS: active.Microseconds(), Operations: maps.Clone(t.ops),
	}
}

type handler = func(context.Context, []any) (any, error)

// Measure wraps a preset handler at registration time. Use only fixed
// category names. In a release build the original handler is returned.
func Measure(op string, run handler) handler {
	if !Enabled {
		return run
	}
	return func(ctx context.Context, args []any) (any, error) {
		t, _ := ctx.Value(timerKey{}).(*Timer)
		if t == nil {
			return run(ctx, args)
		}
		start := t.begin(op)
		ok := false
		defer func() { t.end(op, start, ok) }()
		value, err := run(ctx, args)
		ok = err == nil
		return value, err
	}
}
