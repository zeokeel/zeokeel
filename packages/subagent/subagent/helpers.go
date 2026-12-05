// Go-only helpers shared by the subagent packages of this port: JavaScript
// value rendering, cancel-cause plumbing, and the ordered-JSON writer for
// durable message sources.

package subagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// itoa renders one integer the way JavaScript's String() does.
func itoa(value int) string { return strconv.Itoa(value) }

// itoaValue renders any value the way DSH's `String(value)`/`${value}` does.
func itoaValue(value any) string { return fmt.Sprint(value) }

// cancelCause is the reason a subagent abort controller was cancelled (DSH
// `controller.abort({ kind })`).
type cancelCause struct {
	// Kind is "user" or "parent".
	Kind string
}

// Error implements error.
func (c *cancelCause) Error() string { return "aborted (" + c.Kind + ")" }

// abortController is the Go port of AbortController: a cancellable context
// whose cause records the abort reason.
type abortController struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	once   sync.Once
	// listeners run once when the controller aborts.
	listeners map[int]func()
	nextID    int
	mu        sync.Mutex
}

// newAbortController builds a controller rooted at parent (nil = background).
//
// Listeners run on the goroutine that aborts (DSH's AbortSignal listeners are
// invoked synchronously by `abort()`); no waiter goroutine is kept, because a
// naturally settled external run is never aborted and a waiting goroutine
// would outlive it.
func newAbortController(parent context.Context) *abortController {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancelCause(parent)
	return &abortController{ctx: ctx, cancel: cancel}
}

// Signal is the controller's context.
func (c *abortController) Signal() context.Context { return c.ctx }

// Aborted reports whether the controller aborted.
func (c *abortController) Aborted() bool { return c.ctx.Err() != nil }

// Abort cancels the controller with the given kind.
func (c *abortController) Abort(kind string) {
	c.AbortWith(&cancelCause{Kind: kind})
}

// AbortWith cancels the controller with a caller-supplied cause (DSH
// `controller.abort(signal.reason)`); the first cause wins.
func (c *abortController) AbortWith(cause error) {
	c.cancel(cause)
	c.fire()
}

// OnAbort registers a listener invoked once on cancellation and returns its
// removal (DSH `signal.addEventListener('abort', f, {once: true})` + removal).
func (c *abortController) OnAbort(listener func()) func() {
	c.mu.Lock()
	if c.listeners == nil {
		c.listeners = map[int]func(){}
	}
	c.nextID++
	id := c.nextID
	c.listeners[id] = listener
	aborted := c.ctx.Err() != nil
	c.mu.Unlock()
	if aborted {
		listener()
		return func() {}
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.listeners, id)
	}
}

// fire runs the abort listeners once.
func (c *abortController) fire() {
	c.once.Do(func() {
		c.mu.Lock()
		listeners := c.listeners
		c.listeners = nil
		c.mu.Unlock()
		for _, listener := range listeners {
			listener()
		}
	})
}

// aborted checks a cancellation context and reports the DSH-shaped
// cancellation failure.
func aborted(signal context.Context) error {
	if signal == nil {
		return nil
	}
	if err := signal.Err(); err != nil {
		return NewSubagentError("the operation was cancelled", CodeCancelled, errors.New("aborted"))
	}
	return nil
}

// objectWriter renders an ordered JSON object (DSH object-literal member
// order) without pulling the whole session-format package into every caller.
type objectWriter struct {
	buffer bytes.Buffer
	first  bool
	closed bool
	err    error
}

// newObjectWriter starts one object.
func newObjectWriter() *objectWriter {
	w := &objectWriter{first: true}
	w.buffer.WriteByte('{')
	return w
}

// field writes one member whose value encodes as JSON.
func (w *objectWriter) field(name string, value any) *objectWriter {
	encoded, err := json.Marshal(value)
	if err != nil {
		w.err = err
		return w
	}
	return w.raw(name, encoded)
}

// raw writes one member whose encoded value is already JSON.
func (w *objectWriter) raw(name string, encoded []byte) *objectWriter {
	if w.closed {
		return w
	}
	if !w.first {
		w.buffer.WriteByte(',')
	}
	w.first = false
	key, err := json.Marshal(name)
	if err != nil {
		w.err = err
		return w
	}
	w.buffer.Write(key)
	w.buffer.WriteByte(':')
	w.buffer.Write(encoded)
	return w
}

// bytes closes the object and returns its encoding.
func (w *objectWriter) bytes() ([]byte, error) {
	if !w.closed {
		w.closed = true
		w.buffer.WriteByte('}')
	}
	if w.err != nil {
		return nil, w.err
	}
	return w.buffer.Bytes(), nil
}

// keyedLock is a reentrant-safe mutual-exclusion helper for the manager's
// small critical sections (DSH relies on single-threaded execution instead;
// Go needs an explicit lock because callbacks may run on another goroutine).
type keyedLock struct {
	ch chan struct{}
}

// newKeyedLock builds an unlocked helper.
func newKeyedLock() *keyedLock {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	return &keyedLock{ch: ch}
}

// lock acquires the helper.
func (l *keyedLock) lock() { <-l.ch }

// unlock releases the helper.
func (l *keyedLock) unlock() { l.ch <- struct{}{} }

// sessionEventArgs reads the (session, event) pair of one `session/event`
// dispatch, tolerating a scope carrier in front (DSH passes the receiver; the
// Go kernel emits `carrier, session, event`).
func sessionEventArgs(args []cordis.Value) (*session.Session, session.SessionEvent, bool) {
	for index := 0; index+1 < len(args)+1; index++ {
		if index >= len(args) {
			break
		}
		owner, ok := args[index].(*session.Session)
		if !ok {
			continue
		}
		if index+1 >= len(args) {
			return nil, session.SessionEvent{}, false
		}
		event, ok := args[index+1].(session.SessionEvent)
		if !ok {
			return nil, session.SessionEvent{}, false
		}
		return owner, event, true
	}
	return nil, session.SessionEvent{}, false
}
