// Port of DSH packages/experimental/client-ui-office-frame-forwarding/src/channel.ts.
//
// Single-consumer queue that turns Host callbacks into a Remote stream.

package officeframeforwarding

import (
	"context"
	"sync"
)

// asyncChannel retains items pushed before iteration; pushes after the stream
// ends are ignored (DSH `AsyncChannel`). Every method is safe to call from any
// goroutine.
type asyncChannel[T any] struct {
	mu      sync.Mutex
	items   []T
	done    bool
	failure error
	wake    chan struct{}
}

func newAsyncChannel[T any]() *asyncChannel[T] {
	return &asyncChannel[T]{wake: make(chan struct{}, 1)}
}

func (c *asyncChannel[T]) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Push queues one item unless the stream has ended.
func (c *asyncChannel[T]) Push(item T) {
	c.mu.Lock()
	if !c.done {
		c.items = append(c.items, item)
	}
	c.mu.Unlock()
	c.signal()
}

// End ends the stream after already queued items.
func (c *asyncChannel[T]) End() {
	c.mu.Lock()
	c.done = true
	c.mu.Unlock()
	c.signal()
}

// Fail ends the stream with err, delivered after already queued items, unless
// it has already ended.
func (c *asyncChannel[T]) Fail(err error) {
	c.mu.Lock()
	if !c.done {
		c.failure = err
		c.done = true
	}
	c.mu.Unlock()
	c.signal()
}

// Iterate delivers queued items until the stream ends, fails, or its consumer
// cancels signal; closed (optional) runs once after the consumer stops
// reading. A yield error stops the iteration and is returned.
func (c *asyncChannel[T]) Iterate(signal context.Context, closed func(), yield func(T) error) error {
	defer func() {
		c.End()
		if closed != nil {
			closed()
		}
	}()
	if signal.Err() != nil {
		c.End()
	}
	for {
		c.mu.Lock()
		if len(c.items) > 0 {
			next := c.items[0]
			var zero T
			c.items[0] = zero
			c.items = c.items[1:]
			c.mu.Unlock()
			if err := yield(next); err != nil {
				return err
			}
			continue
		}
		failure, done := c.failure, c.done
		c.mu.Unlock()
		if failure != nil {
			return failure
		}
		if done {
			return nil
		}
		select {
		case <-c.wake:
		case <-signal.Done():
			c.End()
		}
	}
}
