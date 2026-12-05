// Port of DSH packages/interaction/user-questions/tests/timed-wait.spec.ts.
//
// Fake timers become short real durations.

package userquestions

import (
	"context"
	"errors"
	"testing"
	"time"
)

const unit = 40 * time.Millisecond

func startWait(t *testing.T, parent context.Context, deadline time.Duration) (*TimedQuestionWait, error) {
	t.Helper()
	timeout := errors.New("question timed out")
	wait := NewTimedQuestionWait(now().Add(deadline), parent, timeout)
	t.Cleanup(func() { wait.Close(errors.New("test ended")) })
	return wait, timeout
}

type attachment struct {
	frames chan int64
	ended  chan error
}

func attach(wait *TimedQuestionWait, signal context.Context) attachment {
	a := attachment{frames: make(chan int64, 1), ended: make(chan error, 1)}
	go func() {
		a.ended <- wait.Attach(signal, func(remaining int64) error { a.frames <- remaining; return nil })
		close(a.frames)
	}()
	return a
}

func aborted(wait *TimedQuestionWait) bool { return wait.Signal().Err() != nil }

func TestTimedWaitExpiresWithNoAnswerUI(t *testing.T) {
	wait, timeout := startWait(t, nil, 3*unit)
	time.Sleep(unit)
	if aborted(wait) {
		t.Fatal("expired early")
	}
	select {
	case <-wait.Done():
	case <-time.After(time.Second):
		t.Fatal("never expired")
	}
	if context.Cause(wait.Signal()) != timeout {
		t.Fatalf("reason = %v", context.Cause(wait.Signal()))
	}
	wait.mu.Lock()
	defer wait.mu.Unlock()
	if wait.timer != nil {
		t.Fatal("timer retained")
	}
}

func TestTimedWaitClaimKeepsOpenBeyondDeadline(t *testing.T) {
	wait, timeout := startWait(t, nil, 2*unit)
	first, cancelFirst := context.WithCancel(context.Background())
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelFirst()
	defer cancelSecond()
	a := attach(wait, first)
	if remaining := <-a.frames; remaining <= 0 || remaining > (2*unit).Milliseconds() {
		t.Fatalf("remaining = %d", remaining)
	}
	b := attach(wait, second)
	<-b.frames
	time.Sleep(4 * unit)
	cancelFirst()
	<-a.ended
	if aborted(wait) {
		t.Fatalf("expired while still claimed: %v", context.Cause(wait.Signal()))
	}
	cancelSecond()
	<-b.ended
	select {
	case <-wait.Done():
	case <-time.After(time.Second):
		t.Fatal("never expired after last claim")
	}
	if context.Cause(wait.Signal()) != timeout {
		t.Fatal("wrong reason")
	}
}

func TestTimedWaitResumesOriginalRemaining(t *testing.T) {
	base := time.Now()
	clock := base
	now = func() time.Time { return clock }
	defer func() { now = time.Now }()
	wait, _ := startWait(t, nil, 5*time.Second)
	clock = base.Add(time.Second)
	client, cancel := context.WithCancel(context.Background())
	a := attach(wait, client)
	if remaining := <-a.frames; remaining != 4000 {
		t.Fatalf("remaining = %d", remaining)
	}
	// Disconnect with 100ms left on the Host clock: the rescheduled timer
	// uses the remaining duration.
	clock = base.Add(5*time.Second - 3*unit)
	cancel()
	<-a.ended
	time.Sleep(unit)
	if aborted(wait) {
		t.Fatal("expired early")
	}
	select {
	case <-wait.Done():
	case <-time.After(time.Second):
		t.Fatal("never expired")
	}
}

func TestTimedWaitReleasesClaimWhenConsumerReturns(t *testing.T) {
	wait, _ := startWait(t, nil, 2*unit)
	stop := errors.New("consumer returned")
	err := wait.Attach(context.Background(), func(int64) error { return stop })
	if err != stop {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-wait.Done():
	case <-time.After(time.Second):
		t.Fatal("never expired")
	}
}

func TestTimedWaitEndsClaimsWithParentCancellation(t *testing.T) {
	parent, cancelParent := context.WithCancelCause(context.Background())
	wait, _ := startWait(t, parent, 5*time.Second)
	a := attach(wait, context.Background())
	<-a.frames
	reason := errors.New("turn ended")
	cancelParent(reason)
	if err := <-a.ended; err != nil {
		t.Fatal(err)
	}
	if context.Cause(wait.Signal()) != reason {
		t.Fatal("wrong reason")
	}
	wait.mu.Lock()
	if wait.timer != nil {
		t.Fatal("timer retained")
	}
	wait.mu.Unlock()

	otherParent, cancelOther := context.WithCancel(context.Background())
	defer cancelOther()
	other, _ := startWait(t, otherParent, unit)
	<-other.Done()
	if otherParent.Err() != nil {
		t.Fatal("expired the parent")
	}
}

func TestTimedWaitDoesNotClaimCancelledOrExpired(t *testing.T) {
	parent, cancelParent := context.WithCancelCause(context.Background())
	cancelParent(errors.New("already ended"))
	wait, _ := startWait(t, parent, 5*time.Second)
	yielded := false
	_ = wait.Attach(context.Background(), func(int64) error { yielded = true; return nil })
	if yielded {
		t.Fatal("claimed a cancelled wait")
	}

	base := time.Now()
	clock := base
	now = func() time.Time { return clock }
	defer func() { now = time.Now }()
	live, _ := startWait(t, nil, 5*time.Second)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_ = live.Attach(cancelled, func(int64) error { yielded = true; return nil })
	if yielded {
		t.Fatal("claimed with a cancelled signal")
	}
	clock = base.Add(6 * time.Second)
	_ = live.Attach(context.Background(), func(int64) error { yielded = true; return nil })
	if yielded || !aborted(live) {
		t.Fatal("claimed an expired wait")
	}
}
