// Port of DSH packages/experimental/speech-to-text-deepseek/tests/availability.spec.ts:
// latest-wins readiness inspections, failure publication, and disposal.

package speechtotextdeepseek

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

type state = speechtotext.SpeechPreparationState

var (
	ready       = state{Phase: speechtotext.PhaseReady}
	signInFirst = state{Phase: speechtotext.PhaseUnavailable, Reason: speechtotext.ReasonSignInRequired}
)

func failedState(message string) state {
	return state{Phase: speechtotext.PhaseFailed, Message: message}
}

// pendingInspections hands each inspection call a channel the test settles.
type pendingInspections struct {
	mu    sync.Mutex
	calls []chan state
	added chan struct{}
}

func (p *pendingInspections) inspect() (state, error) {
	settle := make(chan state)
	p.mu.Lock()
	p.calls = append(p.calls, settle)
	p.mu.Unlock()
	p.added <- struct{}{}
	return <-settle, nil
}

// refresh starts a refresh and waits until its inspection is pending.
func (p *pendingInspections) refresh(r *CloudReadiness) (settle chan state, done chan struct{}) {
	done = make(chan struct{})
	go func() { r.Refresh(); close(done) }()
	<-p.added
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[len(p.calls)-1], done
}

func TestPublishesOnlyTheLatestInspectionAndNothingAfterDisposal(t *testing.T) {
	pending := &pendingInspections{added: make(chan struct{})}
	readiness := NewCloudReadiness(pending.inspect)
	var mu sync.Mutex
	var seen []state
	unsubscribe := readiness.Subscribe(func() { mu.Lock(); seen = append(seen, readiness.Snapshot()); mu.Unlock() })
	if got := readiness.Snapshot(); !reflect.DeepEqual(got, signInFirst) {
		t.Fatalf("initial %+v", got)
	}
	settleFirst, first := pending.refresh(readiness)
	settleSecond, second := pending.refresh(readiness)
	settleSecond <- ready
	<-second
	settleFirst <- failedState("stale")
	<-first
	mu.Lock()
	if !reflect.DeepEqual(seen, []state{ready}) {
		t.Fatalf("seen %+v", seen)
	}
	mu.Unlock()
	unsubscribe()
	settleThird, third := pending.refresh(readiness)
	settleThird <- signInFirst
	<-third
	mu.Lock()
	if len(seen) != 1 {
		t.Fatalf("seen after unsubscribe %+v", seen)
	}
	mu.Unlock()
	readiness.Dispose()
	settleFourth, fourth := pending.refresh(readiness)
	settleFourth <- failedState("late")
	<-fourth
	if got := readiness.Snapshot(); !reflect.DeepEqual(got, signInFirst) {
		t.Fatalf("after dispose %+v", got)
	}
}

func TestPublishesInspectionFailuresAsFailedReadinessAndReinspectsOnPrepare(t *testing.T) {
	failures := []error{errors.New("credential store locked"), errors.New("store offline")}
	var mu sync.Mutex
	inspections := 0
	readiness := NewCloudReadiness(func() (state, error) {
		mu.Lock()
		defer mu.Unlock()
		inspections++
		err := failures[0]
		failures = failures[1:]
		return state{}, err
	})
	readiness.Refresh()
	if got := readiness.Snapshot(); !reflect.DeepEqual(got, failedState("credential store locked")) {
		t.Fatalf("got %+v", got)
	}
	if err := readiness.Prepare(speechtotext.SpeechPreparationOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := readiness.Cancel(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return reflect.DeepEqual(readiness.Snapshot(), failedState("store offline")) })
	mu.Lock()
	defer mu.Unlock()
	if inspections != 2 {
		t.Fatalf("inspections %d", inspections)
	}
}

// eventually polls check for up to five seconds (vitest `vi.waitFor`).
func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
