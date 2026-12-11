package panel

import (
	"sync"
	"sync/atomic"
)

var dispositionObserver struct {
	sync.RWMutex
	hook func(string, bool)
}
var dispositionHeld atomic.Int32

// SetDispositionLockHookForTest observes work and whether this process holds a
// disposition lock. Tests that install it must not run in parallel.
func SetDispositionLockHookForTest(hook func(string, bool)) func() {
	dispositionObserver.Lock()
	old := dispositionObserver.hook
	dispositionObserver.hook = hook
	dispositionObserver.Unlock()
	return func() {
		dispositionObserver.Lock()
		dispositionObserver.hook = old
		dispositionObserver.Unlock()
	}
}

// MarkDispositionEvent reports a validation, storage or token-check event.
func MarkDispositionEvent(event string) {
	dispositionObserver.RLock()
	hook := dispositionObserver.hook
	dispositionObserver.RUnlock()
	if hook != nil {
		hook(event, dispositionHeld.Load() > 0)
	}
}
