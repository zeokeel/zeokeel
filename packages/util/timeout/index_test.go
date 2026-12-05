// Port of DSH packages/util/timeout/tests/timeout.spec.ts.
//
// DSH drives vitest fake timers; the Go spec uses short real timers.

package timeout

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }

func isDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func waitDone(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("signal never aborted")
	}
}

func TestTimeoutReasonCarriesTheCodeAndElapsedMs(t *testing.T) {
	reason := NewTimeoutReason("BASH_TIMEOUT", 100)
	var err error = reason
	if reason.Name() != "TimeoutReason" || reason.Code != "BASH_TIMEOUT" || reason.TimeoutMs != 100 || err.Error() != "BASH_TIMEOUT after 100ms" {
		t.Fatalf("got %+v %q", reason, err)
	}
}

func TestClampTimeout(t *testing.T) {
	cases := []struct {
		requested     *float64
		def, max, out float64
	}{
		{nil, 120_000, 600_000, 120_000},
		{f(999_999), 120_000, 600_000, 600_000},
		{f(5_000), 120_000, 600_000, 5_000},
		{nil, 900_000, 600_000, 600_000},
	}
	for _, c := range cases {
		if got, err := ClampTimeout(c.requested, c.def, c.max, ""); err != nil || got != c.out {
			t.Errorf("ClampTimeout(%v) = %v, %v", c.requested, got, err)
		}
	}
	if _, err := ClampTimeout(f(math.NaN()), 100, 200, "bash-local: request.timeoutMs"); err == nil ||
		err.Error() != "bash-local: request.timeoutMs must be a positive finite number" {
		t.Fatalf("err = %v", err)
	}
	for _, bad := range []float64{math.Inf(1), 0, -1} {
		if _, err := ClampTimeout(f(bad), 100, 200, ""); err == nil || err.Error() != "timeoutMs must be a positive finite number" {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestDeadlineAbortsOnTimeoutWithATimeoutReason(t *testing.T) {
	d, err := NewDeadline(nil, 20, "BASH_TIMEOUT")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Dispose()
	if isDone(d.Signal) {
		t.Fatal("aborted early")
	}
	waitDone(t, d.Signal)
	reason := TimeoutOf(d.Signal, "")
	if reason == nil || reason.Code != "BASH_TIMEOUT" || reason.TimeoutMs != 20 {
		t.Fatalf("reason %+v", reason)
	}
}

func TestDeadlineDisposeClearsTheTimer(t *testing.T) {
	d, _ := NewDeadline(nil, 20, "BASH_TIMEOUT")
	d.Dispose()
	time.Sleep(60 * time.Millisecond)
	if isDone(d.Signal) || TimeoutOf(d.Signal, "") != nil {
		t.Fatal("aborted after dispose")
	}
}

func TestDeadlineRejectsDelaysNodeWouldClamp(t *testing.T) {
	for _, bad := range []float64{MaxTimerDelayMs + 1, math.Inf(1)} {
		if _, err := NewDeadline(nil, bad, "BASH_TIMEOUT"); err == nil || !strings.Contains(err.Error(), "no greater than 2147483647") {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestDeadlineAbortsOnUpstreamCancellationNotATimeout(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	d, _ := NewDeadline(upstream, 60_000, "BASH_TIMEOUT")
	defer d.Dispose()
	cancel(errors.New("user cancelled"))
	waitDone(t, d.Signal)
	if TimeoutOf(d.Signal, "") != nil {
		t.Fatal("classified as timeout")
	}
}

func TestDeadlineCancelWinsWhenItFiresBeforeTheTimeout(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	d, _ := NewDeadline(upstream, 20, "BASH_TIMEOUT")
	defer d.Dispose()
	cancel(errors.New("user cancelled"))
	waitDone(t, d.Signal)
	time.Sleep(50 * time.Millisecond)
	if TimeoutOf(d.Signal, "") != nil {
		t.Fatal("timeout replaced the first cause")
	}
}

func TestDeadlineTimeoutWinsWhenItFiresBeforeUpstreamCancellation(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	d, _ := NewDeadline(upstream, 20, "WEB_FETCH_TIMEOUT")
	defer d.Dispose()
	waitDone(t, d.Signal)
	if r := TimeoutOf(d.Signal, ""); r == nil || r.Code != "WEB_FETCH_TIMEOUT" {
		t.Fatalf("reason %+v", r)
	}
	cancel(errors.New("too late"))
	time.Sleep(10 * time.Millisecond)
	if r := TimeoutOf(d.Signal, ""); r == nil || r.Code != "WEB_FETCH_TIMEOUT" {
		t.Fatalf("reason %+v", r)
	}
}

func TestDeadlineForwardsAPreAbortedUpstreamImmediately(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("already gone"))
	d, _ := NewDeadline(upstream, 60_000, "BASH_TIMEOUT")
	defer d.Dispose()
	if !isDone(d.Signal) || TimeoutOf(d.Signal, "") != nil {
		t.Fatal("not forwarded synchronously")
	}
}

func TestDeadlineNoTimerSentinelForwardsOnlyUpstream(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	d, _ := NewDeadline(upstream, 0, "BASH_TIMEOUT")
	defer d.Dispose()
	time.Sleep(20 * time.Millisecond)
	if isDone(d.Signal) {
		t.Fatal("timer armed")
	}
	cancel(errors.New("kill"))
	waitDone(t, d.Signal)
	if TimeoutOf(d.Signal, "") != nil {
		t.Fatal("classified as timeout")
	}
}

func TestDeadlineWithoutUpstreamNeverAborts(t *testing.T) {
	for _, ms := range []float64{0, -5} {
		d, err := NewDeadline(nil, ms, "BASH_TIMEOUT")
		if err != nil {
			t.Fatal(err)
		}
		d.Dispose()
		if isDone(d.Signal) || TimeoutOf(d.Signal, "") != nil {
			t.Fatal("aborted")
		}
	}
}

func TestTimeoutOfClassifiesReasonCarriers(t *testing.T) {
	reason := NewTimeoutReason("WEB_FETCH_TIMEOUT", 50)
	if TimeoutOf(reason, "") != reason || TimeoutOf(errors.Join(errors.New("wrapped"), reason), "") != reason {
		t.Fatal("bare reason not classified")
	}
	if TimeoutOf(errors.New("other"), "") != nil || TimeoutOf("user cancelled", "") != nil || TimeoutOf(nil, "") != nil {
		t.Fatal("non-timeout classified")
	}
	bash := NewTimeoutReason("BASH_TIMEOUT", 100)
	if TimeoutOf(bash, "BASH_TIMEOUT") != bash || TimeoutOf(bash, "WEB_FETCH_TIMEOUT") != nil {
		t.Fatal("code scoping")
	}
}

func TestNestedDeadlinesAreNotMisclassified(t *testing.T) {
	outer, cancel := context.WithCancelCause(context.Background())
	cancel(NewTimeoutReason("OUTER_TIMEOUT", 30))
	inner, _ := NewDeadline(outer, 60_000, "BASH_TIMEOUT")
	defer inner.Dispose()
	if !isDone(inner.Signal) || TimeoutOf(inner.Signal, "BASH_TIMEOUT") != nil {
		t.Fatal("outer timeout classified as inner")
	}
	if r := TimeoutOf(inner.Signal, ""); r == nil || r.Code != "OUTER_TIMEOUT" {
		t.Fatalf("reason %+v", r)
	}
}

type pending[T any] struct{ ch chan T }

func newPending[T any]() pending[T] { return pending[T]{ch: make(chan T, 1)} }

func TestIdleWatchdogArmsOnlyWhileNextIsOutstanding(t *testing.T) {
	w, err := NewIdleWatchdog(nil, 40, "LLM_STREAM_IDLE_TIMEOUT")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Dispose()
	stable := w.Signal
	first := newPending[int]()
	go func() { time.Sleep(10 * time.Millisecond); first.ch <- 1 }()
	got, err := w.Next(func() (int, error) { return <-first.ch, nil })
	if err != nil || got != 1 || isDone(stable) {
		t.Fatalf("got=%d err=%v", got, err)
	}
	time.Sleep(100 * time.Millisecond) // consumer think time does not count
	if isDone(stable) || w.Signal != stable {
		t.Fatal("aborted during think time")
	}
	second := newPending[error]()
	_, err = w.Next(func() (int, error) { return 0, <-second.ch })
	if r := TimeoutOf(stable, "LLM_STREAM_IDLE_TIMEOUT"); r == nil || r.TimeoutMs != 40 {
		t.Fatalf("reason %+v", r)
	}
	if err != context.Cause(stable) {
		t.Fatalf("err = %v", err)
	}
	second.ch <- context.Cause(stable)
}

func TestIdleWatchdogRearmsOnPulse(t *testing.T) {
	w, _ := NewIdleWatchdog(nil, 100, "LLM_STREAM_IDLE_TIMEOUT")
	w.Pulse() // no outstanding demand: no-op
	time.Sleep(150 * time.Millisecond)
	if isDone(w.Signal) {
		t.Fatal("pulse armed without demand")
	}
	block := make(chan struct{})
	result := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := w.Next(func() (int, error) { <-block; return 0, nil })
		result <- err
	}()
	time.Sleep(60 * time.Millisecond)
	w.Pulse()
	time.Sleep(60 * time.Millisecond)
	if isDone(w.Signal) {
		t.Fatal("pulse did not rearm")
	}
	err := <-result
	if time.Since(start) < 155*time.Millisecond {
		t.Fatal("expired too early")
	}
	if TimeoutOf(w.Signal, "LLM_STREAM_IDLE_TIMEOUT") == nil || err != context.Cause(w.Signal) {
		t.Fatalf("err = %v", err)
	}
	close(block)
	w.Dispose()
	w.Pulse()
}

func TestIdleWatchdogKeepsAnEarlierUpstreamAbortDistinct(t *testing.T) {
	upstream, cancel := context.WithCancelCause(context.Background())
	w, _ := NewIdleWatchdog(upstream, 20, "LLM_STREAM_IDLE_TIMEOUT")
	defer w.Dispose()
	callerCancelled := errors.New("caller cancelled")
	cancel(callerCancelled)
	waitDone(t, w.Signal)
	if TimeoutOf(w.Signal, "LLM_STREAM_IDLE_TIMEOUT") != nil {
		t.Fatal("classified as timeout")
	}
	time.Sleep(50 * time.Millisecond)
	if context.Cause(w.Signal) != callerCancelled {
		t.Fatalf("cause %v", context.Cause(w.Signal))
	}
}

func TestIdleWatchdogClearsAnOutstandingArmOnDisposal(t *testing.T) {
	w, _ := NewIdleWatchdog(nil, 20, "LLM_STREAM_IDLE_TIMEOUT")
	block := make(chan struct{})
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := w.Next(func() (int, error) { close(started); <-block; return 0, nil })
		result <- err
	}()
	<-started
	w.Dispose()
	time.Sleep(60 * time.Millisecond)
	if isDone(w.Signal) {
		t.Fatal("aborted after dispose")
	}
	close(block)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := w.Next(func() (int, error) { return 0, nil }); !errors.Is(err, ErrWatchdogDisposed) {
		t.Fatalf("err = %v", err)
	}
	w.Dispose()
}

func TestIdleWatchdogRejectsAnOutstandingDemandTheIteratorNeverSettles(t *testing.T) {
	w, _ := NewIdleWatchdog(nil, 20, "LLM_STREAM_IDLE_TIMEOUT")
	defer w.Dispose()
	never := make(chan struct{})
	defer close(never)
	_, err := w.Next(func() (int, error) { <-never; return 0, nil })
	if err != context.Cause(w.Signal) || TimeoutOf(w.Signal, "LLM_STREAM_IDLE_TIMEOUT") == nil {
		t.Fatalf("err = %v", err)
	}
}

func TestIdleWatchdogRejectsInvalidBoundsAndConcurrentDemand(t *testing.T) {
	for _, bad := range []float64{0, math.NaN()} {
		if _, err := NewIdleWatchdog(nil, bad, "IDLE"); err == nil || !strings.Contains(err.Error(), "positive finite") {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
	if _, err := NewIdleWatchdog(nil, MaxTimerDelayMs+1, "IDLE"); err == nil || !strings.Contains(err.Error(), "no greater than 2147483647") {
		t.Fatalf("err = %v", err)
	}
	w, _ := NewIdleWatchdog(nil, 10_000, "IDLE")
	defer w.Dispose()
	block := make(chan struct{})
	started := make(chan struct{})
	go func() { _, _ = w.Next(func() (int, error) { close(started); <-block; return 0, nil }) }()
	<-started
	if _, err := w.Next(func() (int, error) { return 0, nil }); !errors.Is(err, ErrWatchdogOutstanding) {
		t.Fatalf("err = %v", err)
	}
	close(block)
}
