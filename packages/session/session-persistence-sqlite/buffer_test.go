// Port of DSH session-persistence-sqlite/tests/buffer.spec.ts: the shared live
// batching retains ordered work across backend and queue failures. DSH drives
// fake timers; here the deadlines are short real delays and the cases join on
// the buffer's own state, which is the same observable contract.

package sessionpersistencesqlite

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func bufferEvents(t *testing.T, seqs ...int) []session.SessionEvent {
	t.Helper()
	lines := make([]string, len(seqs))
	for index, seq := range seqs {
		lines[index] = `{"type":"turn/start","seq":` + itoa(seq) + `,"time":0,"data":{"turn":` + itoa(seq+1) + `}}`
	}
	return persistencetest.Events(t, lines...)
}

type bufferRecorder struct {
	mu      sync.Mutex
	batches [][]int
	seqs    func([]session.SessionEvent) []int
}

func newBufferRecorder() *bufferRecorder {
	return &bufferRecorder{seqs: func(batch []session.SessionEvent) []int {
		out := make([]int, len(batch))
		for index, event := range batch {
			out[index] = int(event.ToObject().At("seq").(float64))
		}
		return out
	}}
}

func (r *bufferRecorder) record(batch []session.SessionEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.batches = append(r.batches, r.seqs(batch))
}

func (r *bufferRecorder) snapshot() [][]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]int(nil), r.batches...)
}

func TestLiveWriteBufferKeepsFirstDeadline(t *testing.T) {
	recorder := newBufferRecorder()
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 20 * time.Millisecond, maxEvents: 8,
		enqueue: func(operation func() error) error { return operation() },
		persist: func(batch []session.SessionEvent) error { recorder.record(batch); return nil },
		retry:   func(error) bool { return true }, canSchedule: func() bool { return true },
	}}
	buffer.append(bufferEvents(t, 0), func(error) {})
	time.Sleep(10 * time.Millisecond)
	buffer.append(bufferEvents(t, 1), func(error) {})
	deadline := time.Now().Add(2 * time.Second)
	for buffer.length() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := recorder.snapshot(); len(got) != 1 || len(got[0]) != 2 || got[0][0] != 0 || got[0][1] != 1 {
		t.Fatalf("batches %v", got)
	}
}

func TestLiveWriteBufferRetainsAFailedBatch(t *testing.T) {
	recorder := newBufferRecorder()
	failure := errors.New("disk full")
	failed := false
	reported := make(chan error, 1)
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 5 * time.Millisecond, maxEvents: 2,
		enqueue: func(operation func() error) error { return operation() },
		persist: func(batch []session.SessionEvent) error {
			if !failed {
				failed = true
				return failure
			}
			recorder.record(batch)
			return nil
		},
		retry: func(error) bool { return true }, canSchedule: func() bool { return true },
	}}
	buffer.append(bufferEvents(t, 0), func(err error) { reported <- err })
	select {
	case err := <-reported:
		if !errors.Is(err, failure) {
			t.Fatalf("reported %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the failure was not reported")
	}
	if buffer.length() != 1 {
		t.Fatalf("buffer length %d", buffer.length())
	}
	must(t, buffer.drain())
	if got := recorder.snapshot(); len(got) != 1 || !equalInts(got[0], []int{0}) {
		t.Fatalf("batches %v", got)
	}
	if buffer.length() != 0 {
		t.Fatalf("buffer length %d", buffer.length())
	}
}

func TestLiveWriteBufferDoesNotReplayACommittedBatch(t *testing.T) {
	recorder := newBufferRecorder()
	calls := 0
	reported := make(chan error, 1)
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 5 * time.Millisecond, maxEvents: 2,
		enqueue: func(operation func() error) error { return operation() },
		persist: func(batch []session.SessionEvent) error {
			calls++
			return errors.New("routing publication failed")
		},
		retry: func(error) bool { return false }, canSchedule: func() bool { return true },
	}}
	buffer.append(bufferEvents(t, 0), func(err error) { reported <- err })
	select {
	case <-reported:
	case <-time.After(2 * time.Second):
		t.Fatal("the failure was not reported")
	}
	if buffer.length() != 0 {
		t.Fatalf("buffer length %d", buffer.length())
	}
	must(t, buffer.drain())
	if calls != 1 {
		t.Fatalf("persist calls %d", calls)
	}
	_ = recorder
}

func TestLiveWriteBufferHoldsEventsWithoutScheduling(t *testing.T) {
	recorder := newBufferRecorder()
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 5 * time.Millisecond, maxEvents: 2,
		enqueue: func(operation func() error) error { return operation() },
		persist: func(batch []session.SessionEvent) error { recorder.record(batch); return nil },
		retry:   func(error) bool { return true }, canSchedule: func() bool { return false },
	}}
	buffer.append(bufferEvents(t, 0), func(error) {})
	time.Sleep(60 * time.Millisecond)
	if got := recorder.snapshot(); len(got) != 0 {
		t.Fatalf("persisted without scheduling: %v", got)
	}
	must(t, buffer.drain())
	if got := recorder.snapshot(); len(got) != 1 || !equalInts(got[0], []int{0}) {
		t.Fatalf("batches %v", got)
	}
}

func TestLiveWriteBufferPausesWhenTheQueueRejects(t *testing.T) {
	recorder := newBufferRecorder()
	failure := errors.New("queue unavailable")
	rejected := false
	enqueueCalls := 0
	reported := make(chan error, 1)
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 5 * time.Millisecond, maxEvents: 2,
		enqueue: func(operation func() error) error {
			enqueueCalls++
			if !rejected {
				rejected = true
				return failure
			}
			return operation()
		},
		persist: func(batch []session.SessionEvent) error { recorder.record(batch); return nil },
		retry:   func(error) bool { return true }, canSchedule: func() bool { return true },
	}}
	buffer.append(bufferEvents(t, 0), func(err error) { reported <- err })
	select {
	case err := <-reported:
		if !errors.Is(err, failure) {
			t.Fatalf("reported %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the rejection was not reported")
	}
	buffer.append(bufferEvents(t, 1, 2), func(error) {})
	time.Sleep(60 * time.Millisecond)
	if enqueueCalls != 1 {
		t.Fatalf("enqueue calls %d", enqueueCalls)
	}
	if buffer.length() != 3 {
		t.Fatalf("buffer length %d", buffer.length())
	}
	must(t, buffer.drain())
	if got := recorder.snapshot(); len(got) != 2 || !equalInts(got[0], []int{0, 1}) || !equalInts(got[1], []int{2}) {
		t.Fatalf("batches %v", got)
	}
	if buffer.length() != 0 {
		t.Fatalf("buffer length %d", buffer.length())
	}
}

func TestLiveWriteBufferJoinsDrains(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	recorder := newBufferRecorder()
	buffer := &liveWriteBuffer{options: liveWriteOptions{
		delay: 5 * time.Millisecond, maxEvents: 2,
		enqueue: func(operation func() error) error { return operation() },
		persist: func(batch []session.SessionEvent) error {
			recorder.record(batch)
			once.Do(func() { close(entered) })
			<-release
			return nil
		},
		retry: func(error) bool { return true }, canSchedule: func() bool { return true },
	}}
	buffer.append(bufferEvents(t, 0), func(error) {})
	drained := make(chan error, 1)
	go func() { drained <- buffer.drain() }()
	<-entered
	if !buffer.active() {
		t.Fatal("the buffer is not active during its commit")
	}
	joined := make(chan error, 1)
	go func() { joined <- buffer.drain() }()
	buffer.append(bufferEvents(t, 1, 2, 3), func(error) {})
	close(release)
	must(t, <-drained)
	must(t, <-joined)
	// The append past maxEvents drains on its own goroutine; it clears its
	// run just after its last batch empties the buffer.
	deadline := time.Now().Add(2 * time.Second)
	for (buffer.length() != 0 || buffer.active()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := recorder.snapshot(); len(got) != 3 || !equalInts(got[0], []int{0}) ||
		!equalInts(got[1], []int{1, 2}) || !equalInts(got[2], []int{3}) {
		t.Fatalf("batches %v", got)
	}
	if buffer.active() {
		t.Fatal("the buffer stayed active")
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
