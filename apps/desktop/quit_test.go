// Port of DSH apps/desktop/tests/main-startup.spec.ts (quit confirmation) for
// the confirmation state machine.

package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	desktophost "github.com/zeokeel/zeokeel/apps/desktop-host"
)

func TestResolveQuitPrompt(t *testing.T) {
	cases := []struct {
		inspection desktophost.DesktopQuitInspection
		known      bool
		want       QuitPrompt
	}{
		{desktophost.DesktopQuitInspection{}, true, QuitSilent},
		{desktophost.DesktopQuitInspection{ActiveTasks: true}, true, QuitActive},
		{desktophost.DesktopQuitInspection{ScheduledTasks: true}, true, QuitScheduled},
		{desktophost.DesktopQuitInspection{ActiveTasks: true, ScheduledTasks: true}, true, QuitBoth},
		{desktophost.DesktopQuitInspection{}, false, QuitActive},
	}
	for _, testCase := range cases {
		if got := ResolveQuitPrompt(testCase.inspection, testCase.known); got != testCase.want {
			t.Fatalf("ResolveQuitPrompt(%+v, %t) = %q; want %q", testCase.inspection, testCase.known, got, testCase.want)
		}
	}
	if PromptText(QuitSilent, DefaultMessages) != "" {
		t.Fatal("a silent quit has no explanation")
	}
}

func TestQuitConfirmerSkipsTheDialogWhenNothingRuns(t *testing.T) {
	asked := false
	confirmer := &QuitConfirmer{
		Inspect: func(context.Context) (desktophost.DesktopQuitInspection, error) {
			return desktophost.DesktopQuitInspection{}, nil
		},
		Ask: func(context.Context, QuitPrompt) (bool, error) {
			asked = true
			return false, nil
		},
	}
	approved, err := confirmer.Confirm(context.Background())
	if err != nil || !approved {
		t.Fatalf("Confirm = %t, %v; want approval without a dialog", approved, err)
	}
	if asked {
		t.Fatal("the confirmation dialog was shown for idle work")
	}
}

func TestQuitConfirmerAsksAboutRunningWorkAndHonorsTheAnswer(t *testing.T) {
	var askedPrompt QuitPrompt
	confirmer := &QuitConfirmer{
		Inspect: func(context.Context) (desktophost.DesktopQuitInspection, error) {
			return desktophost.DesktopQuitInspection{ScheduledTasks: true}, nil
		},
		Ask: func(_ context.Context, prompt QuitPrompt) (bool, error) {
			askedPrompt = prompt
			return true, nil
		},
	}
	approved, err := confirmer.Confirm(context.Background())
	if err != nil || !approved || askedPrompt != QuitScheduled {
		t.Fatalf("Confirm = %t, %v (prompt %q); want approval after the scheduled prompt", approved, err, askedPrompt)
	}

	confirmer.Ask = func(context.Context, QuitPrompt) (bool, error) { return false, nil }
	approved, err = confirmer.Confirm(context.Background())
	if err != nil || approved {
		t.Fatalf("Confirm = %t, %v; want a cancelled quit", approved, err)
	}
}

func TestQuitConfirmerTreatsAFailedInspectionAsInterruptible(t *testing.T) {
	askedPrompt := QuitSilent
	confirmer := &QuitConfirmer{
		Inspect: func(context.Context) (desktophost.DesktopQuitInspection, error) {
			return desktophost.DesktopQuitInspection{}, errors.New("host gone")
		},
		Ask: func(_ context.Context, prompt QuitPrompt) (bool, error) {
			askedPrompt = prompt
			return true, nil
		},
	}
	if approved, err := confirmer.Confirm(context.Background()); err != nil || !approved {
		t.Fatalf("Confirm = %t, %v", approved, err)
	}
	if askedPrompt != QuitActive {
		t.Fatalf("prompt = %q; an unknown state must warn about running tasks", askedPrompt)
	}
}

func TestQuitConfirmerProceedsWithoutAHost(t *testing.T) {
	confirmer := &QuitConfirmer{}
	approved, err := confirmer.Confirm(context.Background())
	if err != nil || !approved {
		t.Fatalf("Confirm = %t, %v; want approval when no Host is ready", approved, err)
	}
}

func TestQuitConfirmerJoinsOneOpenDecision(t *testing.T) {
	var calls sync.WaitGroup
	var askCount int
	var mu sync.Mutex
	release := make(chan struct{})
	confirmer := &QuitConfirmer{
		Inspect: func(context.Context) (desktophost.DesktopQuitInspection, error) {
			return desktophost.DesktopQuitInspection{ActiveTasks: true}, nil
		},
		Ask: func(context.Context, QuitPrompt) (bool, error) {
			mu.Lock()
			askCount++
			mu.Unlock()
			<-release
			return true, nil
		},
	}
	calls.Add(2)
	results := make(chan bool, 2)
	confirm := func() {
		defer calls.Done()
		approved, _ := confirmer.Confirm(context.Background())
		results <- approved
	}
	go confirm()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		count := askCount
		mu.Unlock()
		if count > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// The first dialog is open, so the decision is pending: the second call
	// can only join it. Give it time to enter Confirm before the answer lands
	// (releasing first would let it open a fresh decision — a fixture race).
	go confirm()
	time.Sleep(100 * time.Millisecond)
	close(release)
	calls.Wait()
	close(results)
	approved := 0
	for result := range results {
		if result {
			approved++
		}
	}
	if askCount != 1 || approved != 2 {
		t.Fatalf("ask count = %d, approvals = %d; want one dialog and two approvals", askCount, approved)
	}
}

func TestQuitConfirmerDisposeCancels(t *testing.T) {
	confirmer := &QuitConfirmer{
		Inspect: func(context.Context) (desktophost.DesktopQuitInspection, error) {
			return desktophost.DesktopQuitInspection{ActiveTasks: true}, nil
		},
		Ask: func(context.Context, QuitPrompt) (bool, error) { return true, nil },
	}
	confirmer.Dispose()
	approved, err := confirmer.Confirm(context.Background())
	if err != nil || approved {
		t.Fatalf("Confirm after Dispose = %t, %v; want a refused quit", approved, err)
	}
}
