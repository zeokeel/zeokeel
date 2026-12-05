// Go-only helper: a settle-once value shared by any number of waiters (the
// role a JavaScript Promise plays in DSH).

package subprocesslocal

import "sync"

type promise[T any] struct {
	once  sync.Once
	done  chan struct{}
	value T
	err   error
	// beforeSettle runs while the settlement is being published and before
	// `done` closes, so every waiter observes its effect. It is installed
	// before the settling goroutine starts (at construction), never later.
	beforeSettle func(T, error)
}

func newPromise[T any]() *promise[T] { return &promise[T]{done: make(chan struct{})} }

// newObservedPromise builds a promise whose pre-settlement observer is in place
// before any settling goroutine can exist, so no settlement can miss it.
func newObservedPromise[T any](beforeSettle func(T, error)) *promise[T] {
	return &promise[T]{done: make(chan struct{}), beforeSettle: beforeSettle}
}

// resolve settles with value; later settlements are ignored.
func (p *promise[T]) resolve(value T) {
	p.once.Do(func() {
		p.value = value
		p.notify()
		close(p.done)
	})
}

// reject settles with err; later settlements are ignored.
func (p *promise[T]) reject(err error) {
	p.once.Do(func() {
		p.err = err
		p.notify()
		close(p.done)
	})
}

// notify runs the pre-settlement observer, if one is installed.
func (p *promise[T]) notify() {
	if p.beforeSettle != nil {
		p.beforeSettle(p.value, p.err)
	}
}

// wait blocks until settlement.
func (p *promise[T]) wait() (T, error) {
	<-p.done
	return p.value, p.err
}

// settled reports whether the promise has settled.
func (p *promise[T]) settled() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
