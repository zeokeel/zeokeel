// Port of DSH packages/experimental/client-ui-office-frame-forwarding/tests/channel.host.spec.ts:
// Remote stream queues deliver callbacks in order and end once.

package officeframeforwarding

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
)

func drain[T any](channel *asyncChannel[T], signal context.Context, closed func()) ([]T, error) {
	var items []T
	err := channel.Iterate(signal, closed, func(item T) error {
		items = append(items, item)
		return nil
	})
	return items, err
}

func TestItemsQueuedBeforeAndAfterIterationAreDeliveredUntilTheStreamEnds(t *testing.T) {
	channel := newAsyncChannel[int]()
	var closed atomic.Int32
	channel.Push(1)
	type result struct {
		items []int
		err   error
	}
	done := make(chan result, 1)
	started := make(chan struct{})
	go func() {
		var items []int
		err := channel.Iterate(context.Background(), func() { closed.Add(1) }, func(item int) error {
			items = append(items, item)
			if item == 1 {
				close(started)
			}
			return nil
		})
		done <- result{items, err}
	}()
	<-started
	channel.Push(2)
	channel.End()
	channel.Push(3)
	channel.Fail(errors.New("ignored"))
	got := <-done
	if got.err != nil || !reflect.DeepEqual(got.items, []int{1, 2}) {
		t.Fatal(got)
	}
	if closed.Load() != 1 {
		t.Fatal(closed.Load())
	}
}

func TestAFailureIsDeliveredAfterQueuedItems(t *testing.T) {
	channel := newAsyncChannel[string]()
	channel.Push("first")
	channel.Fail(errors.New("engine failed"))
	received, err := drain(channel, context.Background(), nil)
	expectError(t, err, "engine failed")
	if !reflect.DeepEqual(received, []string{"first"}) {
		t.Fatal(received)
	}
}

func TestConsumerCancellationEndsAWaitingOrAlreadyCancelledIteration(t *testing.T) {
	waiting := newAsyncChannel[int]()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []int, 1)
	go func() {
		items, _ := drain(waiting, ctx, nil)
		done <- items
	}()
	cancel()
	if items := <-done; len(items) != 0 {
		t.Fatal(items)
	}
	waiting.Push(1)
	cancelled := newAsyncChannel[int]()
	cancelled.Push(1)
	aborted, abort := context.WithCancel(context.Background())
	abort()
	if items, err := drain(cancelled, aborted, nil); err != nil || !reflect.DeepEqual(items, []int{1}) {
		t.Fatal(items, err)
	}
}
