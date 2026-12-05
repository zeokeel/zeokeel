// Port of DSH apps/desktop/tests/update-schedule.spec.ts for the polling
// settings, the shared deadline and the failure backoff.

package main

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTimer records one armed delay.
type fakeTimer struct {
	delay time.Duration
	fire  func()
	armed bool
}

func (t *fakeTimer) Stop() bool {
	if !t.armed {
		return false
	}
	t.armed = false
	return true
}

// testScheduler returns a scheduler with a controllable clock and timer.
type schedulerClock struct {
	mu    sync.Mutex
	now   time.Time
	timer *fakeTimer
	calls []bool
}

func (c *schedulerClock) after(delay time.Duration, fire func()) SchedulerTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer = &fakeTimer{delay: delay, fire: fire, armed: true}
	return c.timer
}

// jump moves the clock without firing the armed timer.
func (c *schedulerClock) jump(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *schedulerClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	fire := c.timer
	c.mu.Unlock()
	if fire != nil && fire.armed {
		fire.Stop()
		fire.fire()
	}
}

func (c *schedulerClock) lastDelay() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer == nil {
		return 0
	}
	return c.timer.delay
}

func newTestScheduler(t *testing.T, fail bool, random float64) (*UpdateScheduler, *schedulerClock) {
	t.Helper()
	clock := &schedulerClock{now: time.Unix(1_700_000_000, 0)}
	scheduler := NewUpdateScheduler(UpdateScheduleConfig{Interval: 10 * time.Minute, MaxBackoff: time.Hour, Jitter: 0.2},
		func(manual bool) error {
			clock.mu.Lock()
			clock.calls = append(clock.calls, manual)
			clock.mu.Unlock()
			if fail {
				return errors.New("network down")
			}
			return nil
		})
	scheduler.Now = func() time.Time {
		clock.mu.Lock()
		defer clock.mu.Unlock()
		return clock.now
	}
	scheduler.Random = func() float64 { return random }
	scheduler.After = clock.after
	return scheduler, clock
}

func TestResolveDurationMsValidatesTheEnvironment(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	if got, err := ResolveDurationMs(env(nil), "X", 5*time.Minute); err != nil || got != 5*time.Minute {
		t.Fatalf("unset = %v, %v; want the fallback", got, err)
	}
	for _, value := range []string{"1000", "2147483647"} {
		if _, err := ResolveDurationMs(env(map[string]string{"X": value}), "X", time.Minute); err != nil {
			t.Fatalf("%q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"999", "2147483648", "1.5", "abc", "-1"} {
		_, err := ResolveDurationMs(env(map[string]string{"X": value}), "X", time.Minute)
		if err == nil || !strings.Contains(err.Error(), "X must be an integer from 1000 through 2147483647") {
			t.Fatalf("%q = %v; want DSH's validation message", value, err)
		}
	}
}

func TestResolveUpdateScheduleConfigAppliesDSHsDefaults(t *testing.T) {
	noEnv := func(string) string { return "" }
	config, err := ResolveUpdateScheduleConfig(noEnv)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if config.Interval != 10*time.Minute || config.MaxBackoff != time.Hour || config.Jitter != 0.2 {
		t.Fatalf("config = %+v; want 10m/1h/0.2", config)
	}
	overridden := func(name string) string {
		switch name {
		case EnvUpdateCheckInterval:
			return "60000"
		case EnvUpdateCheckMaxBackoff:
			return "120000"
		case EnvUpdateCheckJitter:
			return "0"
		}
		return ""
	}
	config, err = ResolveUpdateScheduleConfig(overridden)
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	if config.Interval != time.Minute || config.MaxBackoff != 2*time.Minute || config.Jitter != 0 {
		t.Fatalf("config = %+v; want 1m/2m/0", config)
	}
	for name, values := range map[string]map[string]string{
		"jitter above one": {EnvUpdateCheckJitter: "1.5"},
		"backoff below":    {EnvUpdateCheckInterval: "600000", EnvUpdateCheckMaxBackoff: "300000"},
		"jitter text":      {EnvUpdateCheckJitter: "wide"},
	} {
		lookup := func(key string) string { return values[key] }
		if _, err := ResolveUpdateScheduleConfig(lookup); !errors.Is(err, ErrUpdateScheduleConfig) {
			t.Fatalf("%s = %v; want the shared validation error", name, err)
		}
	}
	// The default backoff covers a configured interval longer than an hour.
	longInterval := func(name string) string {
		if name == EnvUpdateCheckInterval {
			return "7200000"
		}
		return ""
	}
	config, err = ResolveUpdateScheduleConfig(longInterval)
	if err != nil {
		t.Fatalf("long interval: %v", err)
	}
	if config.MaxBackoff != 2*time.Hour {
		t.Fatalf("max backoff = %v; want the interval when it exceeds an hour", config.MaxBackoff)
	}
}

// TestResolveUpdateScheduleConfigDisablesOnAnyNonEmptyValue pins the privacy
// opt-out: every non-empty spelling disables, and the interval settings are no
// longer validated once checks are off.
func TestResolveUpdateScheduleConfigDisablesOnAnyNonEmptyValue(t *testing.T) {
	for _, value := range []string{"1", "true", "0", "false", "off", "no", " "} {
		lookup := func(name string) string {
			if name == EnvUpdateCheckDisabled {
				return value
			}
			// Deliberately invalid: a disabled switch must not depend on, or
			// be broken by, the interval settings.
			if name == EnvUpdateCheckJitter {
				return "wide"
			}
			return ""
		}
		config, err := ResolveUpdateScheduleConfig(lookup)
		if err != nil {
			t.Fatalf("%q: %v; want no error once checks are disabled", value, err)
		}
		if !config.Disabled {
			t.Fatalf("%q: Disabled = false; any non-empty value opts out", value)
		}
	}
	// Unset (or empty) keeps DSH's polling behaviour.
	for _, value := range []string{""} {
		lookup := func(name string) string {
			if name == EnvUpdateCheckDisabled {
				return value
			}
			return ""
		}
		config, err := ResolveUpdateScheduleConfig(lookup)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if config.Disabled || config.Interval != DefaultUpdateCheckInterval {
			t.Fatalf("%q: config = %+v; want the default polling schedule", value, config)
		}
	}
}

func TestUpdateSchedulerRunsImmediatelyThenWaitsForTheDeadline(t *testing.T) {
	scheduler, clock := newTestScheduler(t, false, 0.5)
	ran, err := scheduler.Run(false, false)
	if err != nil || !ran {
		t.Fatalf("first Run = %t, %v; want the initial check", ran, err)
	}
	if got := clock.lastDelay(); got != 10*time.Minute {
		t.Fatalf("next delay = %v; want the configured interval", got)
	}
	ran, err = scheduler.Run(false, false)
	if err != nil || ran {
		t.Fatalf("second Run = %t, %v; want the deadline to hold", ran, err)
	}
	// A focus event after the deadline starts a check without waiting for the
	// timer, which then stays armed for the next window.
	clock.jump(10 * time.Minute)
	ran, err = scheduler.Run(false, false)
	if err != nil || !ran {
		t.Fatalf("Run after the deadline = %t, %v; want a check", ran, err)
	}
	if len(clock.calls) != 2 {
		t.Fatalf("calls = %v; want the initial check and the foreground check", clock.calls)
	}
	// Once the timer fires it runs the check itself and re-arms.
	clock.mu.Lock()
	timer := clock.timer
	clock.mu.Unlock()
	timer.Stop()
	timer.fire()
	if len(clock.calls) != 3 {
		t.Fatalf("calls = %v; want the timer to run its own check", clock.calls)
	}
}

func TestUpdateSchedulerBacksOffOnFailureAndRecovers(t *testing.T) {
	scheduler, clock := newTestScheduler(t, true, 0.5)
	if _, err := scheduler.Run(false, true); err == nil {
		t.Fatal("a failed check must report the error")
	}
	if got := clock.lastDelay(); got != 20*time.Minute {
		t.Fatalf("delay after one failure = %v; want double the interval", got)
	}
	if _, err := scheduler.Run(false, true); err == nil {
		t.Fatal("a second failure must report the error")
	}
	if got := clock.lastDelay(); got != 40*time.Minute {
		t.Fatalf("delay after two failures = %v; want four intervals", got)
	}
	if _, err := scheduler.Run(false, true); err == nil {
		t.Fatal("a third failure must report the error")
	}
	// The cap bounds the jittered delay, so the sampled delay stays at or below
	// the backoff maximum (DSH clamps the upper bound the same way).
	capped := clock.lastDelay()
	if capped > time.Hour || capped < 48*time.Minute {
		t.Fatalf("delay after three failures = %v; want it capped by the one-hour backoff", capped)
	}
	// A success returns to the configured interval.
	success, successClock := newTestScheduler(t, false, 0.5)
	if _, err := success.Run(false, true); err != nil {
		t.Fatalf("successful check: %v", err)
	}
	if got := successClock.lastDelay(); got != 10*time.Minute {
		t.Fatalf("delay after success = %v; want the interval", got)
	}
}

func TestUpdateSchedulerJittersWithinItsBounds(t *testing.T) {
	for _, testCase := range []struct {
		random float64
		want   time.Duration
	}{
		{0, 8 * time.Minute},
		{0.999, 12 * time.Minute},
	} {
		scheduler, clock := newTestScheduler(t, false, testCase.random)
		if _, err := scheduler.Run(false, true); err != nil {
			t.Fatalf("check: %v", err)
		}
		want := testCase.want
		got := clock.lastDelay()
		if got > want+(want/50)+time.Second || got < want-(want/50)-time.Second {
			t.Fatalf("random %v: delay = %v; want about %v", testCase.random, got, want)
		}
	}
	// The floor never drops below one second.
	short, shortClock := newTestScheduler(t, false, 0)
	short.Config.Interval = 2 * time.Second
	short.Config.MaxBackoff = 2 * time.Second
	if _, err := short.Run(false, true); err != nil {
		t.Fatalf("check: %v", err)
	}
	if got := shortClock.lastDelay(); got < time.Second {
		t.Fatalf("delay = %v; want at least one second", got)
	}
}

func TestUpdateSchedulerManualChecksBypassTheDeadline(t *testing.T) {
	scheduler, clock := newTestScheduler(t, false, 0.5)
	if _, err := scheduler.Run(false, false); err != nil {
		t.Fatalf("initial: %v", err)
	}
	ran, err := scheduler.Run(true, true)
	if err != nil || !ran {
		t.Fatalf("manual Run = %t, %v; want the deadline bypassed", ran, err)
	}
	clock.mu.Lock()
	calls := append([]bool(nil), clock.calls...)
	clock.mu.Unlock()
	if len(calls) != 2 || !calls[1] {
		t.Fatalf("calls = %v; want the manual check recorded as manual", calls)
	}
}

func TestUpdateSchedulerAutomaticRequestsJoinTheCheckInFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	scheduler := NewUpdateScheduler(UpdateScheduleConfig{Interval: time.Minute, MaxBackoff: time.Hour, Jitter: 0},
		func(bool) error {
			close(started)
			<-release
			return nil
		})
	scheduler.Now = time.Now
	scheduler.Random = func() float64 { return 0.5 }
	scheduler.After = func(time.Duration, func()) SchedulerTimer { return &fakeTimer{armed: true} }
	done := make(chan bool, 1)
	go func() {
		ran, _ := scheduler.Run(false, true)
		done <- ran
	}()
	<-started
	joined := make(chan bool, 1)
	go func() {
		ran, _ := scheduler.Run(false, true)
		joined <- ran
	}()
	// The joined call must not start a second check, and it must return as soon
	// as the first one finishes.
	select {
	case ran := <-joined:
		t.Fatalf("joined Run returned %t before the check finished", ran)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if ran := <-joined; ran {
		t.Fatal("a joined automatic request must report that it did not run")
	}
	if ran := <-done; !ran {
		t.Fatal("the started check must report that it ran")
	}
}

func TestUpdateSchedulerDisposeStopsPolling(t *testing.T) {
	scheduler, clock := newTestScheduler(t, false, 0.5)
	if _, err := scheduler.Run(false, false); err != nil {
		t.Fatalf("initial: %v", err)
	}
	scheduler.Dispose()
	clock.mu.Lock()
	armed := clock.timer != nil && clock.timer.armed
	clock.mu.Unlock()
	if armed {
		t.Fatal("dispose must stop the armed timer")
	}
	if _, err := scheduler.Run(false, true); err == nil {
		t.Fatal("a disposed scheduler must reject new checks")
	}
}
