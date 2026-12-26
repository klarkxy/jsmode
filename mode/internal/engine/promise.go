package engine

import "github.com/dop251/goja"

// guardReaction wraps a bootstrap JS closure, never a user-supplied object.
// goja drains a whole batch of Promise jobs together. An interrupt escaping
// the reaction would discard both its siblings and the next batch, including
// jobs belonging to other turns.
func (l *EventLoop) guardReaction(call goja.FunctionCall) goja.Value {
	// Object.Export provides the in-VM calling convention. AssertFunction
	// would re-enter the top-level microtask drain when the JS stack is empty.
	invoke := call.Argument(0).Export().(func(goja.FunctionCall) goja.Value)
	return l.vm.ToValue(func(args goja.FunctionCall) (result goja.Value) {
		if l.currentScopeCanceled() {
			return l.pendingPromise()
		}
		defer func() {
			if p := recover(); p != nil {
				if _, interrupted := p.(*goja.InterruptedError); !interrupted || !l.consumeReactionInterrupt() {
					panic(p)
				}
				// The interrupted handler has unwound past all JS catch/finally
				// blocks. Leave only its derived Promise pending.
				result = l.pendingPromise()
			}
		}()
		// Restore the VM stacks at this reaction boundary even on interrupt.
		// Ordinary throws must reach goja's own rejection path unchanged.
		if ex := l.vm.Try(func() { result = invoke(args) }); ex != nil {
			panic(ex)
		}
		return result
	})
}

func (l *EventLoop) pendingPromise() goja.Value {
	p, _, _ := l.vm.NewPromise()
	return l.vm.ToValue(p)
}

// Only consume an interrupt committed for this subscriber. Shutdown and
// unscoped interrupts must still unwind the whole job. The queued EndInterrupt
// barrier still verifies responsiveness before the turn can return.
func (l *EventLoop) consumeReactionInterrupt() bool {
	scope := l.CurrentExecScope()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing || l.closed || !l.isScopeCanceledLocked(scope) {
		return false
	}
	if l.selfInterruptedScope != scope && len(l.activeInterrupts) == 0 {
		return false
	}
	for _, target := range l.activeInterrupts {
		if target != scope {
			return false
		}
	}
	if l.selfInterruptedScope == scope {
		l.selfInterruptedScope = 0
	}
	l.releaseScopeInterruptsLocked(scope)
	l.vm.ClearInterrupt()
	return true
}
