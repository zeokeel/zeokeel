// Port of DSH apps/desktop/src/update-schedule.ts and src/duration-env.ts.
//
// DSH polls the update feed on its own: one completion-based deadline is shared
// by the periodic timer, foreground (window focus) checks, resume checks and
// explicit menu requests, so a focus storm cannot turn into a request storm.
// A failed check doubles the delay up to a cap, a successful one returns to the
// configured interval, and every delay is jittered to keep a fleet from
// polling in lockstep.
//
// Go deviations (PARITY.md): the toolkit exposes window focus but no
// power-monitor resume, so "resume" is the focus path here; the toolkit's
// scheduling primitives are injected (`After`, `Now`, `Random`) so the
// deadline arithmetic is testable without a clock.

package main

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"
)

// Update polling defaults (DSH update-schedule.ts).
const (
	// DefaultUpdateCheckInterval is the ordinary polling delay: ten minutes.
	DefaultUpdateCheckInterval = 10 * time.Minute
	// DefaultUpdateCheckJitter is the fraction a delay may move either way.
	DefaultUpdateCheckJitter = 0.2
	// MinUpdateCheckDelay is the floor of every scheduled delay.
	MinUpdateCheckDelay = time.Second
	// MaxDurationMs is the largest `setTimeout`-safe duration DSH accepts.
	MaxDurationMs = 2_147_483_647
)

// Update schedule environment variables (HANDOFF D15 renames the DSH_* names).
const (
	// EnvUpdateCheckInterval overrides the polling interval.
	EnvUpdateCheckInterval = "ZEOKEEL_DESKTOP_UPDATE_CHECK_INTERVAL_MS"
	// EnvUpdateCheckMaxBackoff caps the failure backoff.
	EnvUpdateCheckMaxBackoff = "ZEOKEEL_DESKTOP_UPDATE_CHECK_MAX_BACKOFF_MS"
	// EnvUpdateCheckJitter overrides the jitter fraction.
	EnvUpdateCheckJitter = "ZEOKEEL_DESKTOP_UPDATE_CHECK_JITTER"
	// EnvUpdateCheckDisabled is the launch-time opt-out of every automatic
	// check. Any non-empty value turns them off (Go-only, privacy): the shell
	// otherwise contacts its release host on its own schedule, which is the
	// only outbound connection the product makes without a user action. The
	// manual "Check for Updates…" entry is unaffected.
	EnvUpdateCheckDisabled = "ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED"
)

// ErrUpdateScheduleConfig is the validation failure of the polling settings;
// the message is DSH's.
var ErrUpdateScheduleConfig = errors.New("desktop update: check jitter must be in [0, 1] and max backoff must cover the check interval")

// UpdateScheduleConfig is the validated polling configuration.
type UpdateScheduleConfig struct {
	// Disabled reports the launch-time opt-out: no automatic check is
	// scheduled, and the remaining fields carry no meaning.
	Disabled bool
	// Interval is the delay after a successful check.
	Interval time.Duration
	// MaxBackoff caps the delay after failures.
	MaxBackoff time.Duration
	// Jitter is the fractional spread of each delay, in [0, 1].
	Jitter float64
}

// ResolveDurationMs reads one millisecond setting that the scheduler can
// schedule without clamping.
//
// A value must be an integer from 1000 through 2147483647; DSH ignores the
// fraction and rejects everything else with a message naming the variable.
func ResolveDurationMs(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 1000 || value > MaxDurationMs {
		return 0, fmt.Errorf("%s must be an integer from 1000 through 2147483647", name)
	}
	return time.Duration(value) * time.Millisecond, nil
}

// ResolveUpdateScheduleConfig resolves the polling settings from the
// environment, applying DSH's defaults and validation.
func ResolveUpdateScheduleConfig(getenv func(string) string) (UpdateScheduleConfig, error) {
	// Any non-empty value opts out, `0` and `false` included: a privacy switch
	// prefers off-by-mistake over on-by-mistake (the rule
	// $ZEOKEEL_TELEMETRY_DISABLED already follows). The interval settings are
	// then irrelevant, so they are not validated either.
	if getenv(EnvUpdateCheckDisabled) != "" {
		return UpdateScheduleConfig{Disabled: true}, nil
	}
	interval, err := ResolveDurationMs(getenv, EnvUpdateCheckInterval, DefaultUpdateCheckInterval)
	if err != nil {
		return UpdateScheduleConfig{}, err
	}
	fallbackBackoff := interval
	if fallbackBackoff < time.Hour {
		fallbackBackoff = time.Hour
	}
	maxBackoff, err := ResolveDurationMs(getenv, EnvUpdateCheckMaxBackoff, fallbackBackoff)
	if err != nil {
		return UpdateScheduleConfig{}, err
	}
	jitter := DefaultUpdateCheckJitter
	if raw := getenv(EnvUpdateCheckJitter); raw != "" {
		parsed, parseErr := strconv.ParseFloat(raw, 64)
		if parseErr != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return UpdateScheduleConfig{}, ErrUpdateScheduleConfig
		}
		jitter = parsed
	}
	if jitter < 0 || jitter > 1 || maxBackoff < interval {
		return UpdateScheduleConfig{}, ErrUpdateScheduleConfig
	}
	return UpdateScheduleConfig{Interval: interval, MaxBackoff: maxBackoff, Jitter: jitter}, nil
}

// SchedulerTimer is one armed delay.
type SchedulerTimer interface {
	// Stop cancels the timer; false means it already fired.
	Stop() bool
}

// AfterFunc arms one delayed callback.
type AfterFunc func(delay time.Duration, fire func()) SchedulerTimer

// UpdateScheduler owns the shared update-check deadline.
type UpdateScheduler struct {
	// Config is the validated polling configuration.
	Config UpdateScheduleConfig
	// Check runs one update check; manual marks a check the user asked for,
	// whose failure is visible.
	Check func(manual bool) error
	// Now is the clock the deadline is measured on (monotonic in production).
	Now func() time.Time
	// Random samples [0, 1) for the jitter.
	Random func() float64
	// After arms the next periodic check.
	After AfterFunc
	// OnError receives a failed automatic check; a manual failure reaches the
	// caller through Run instead.
	OnError func(error)

	mu           sync.Mutex
	timer        SchedulerTimer
	pending      chan struct{}
	activeChecks int
	disposed     bool
	nextCheck    time.Time
	delay        time.Duration
}

// NewUpdateScheduler builds the scheduler around one check operation.
func NewUpdateScheduler(config UpdateScheduleConfig, check func(manual bool) error) *UpdateScheduler {
	return &UpdateScheduler{
		Config: config,
		Check:  check,
		Now:    time.Now,
		Random: randFloat64,
		After: func(delay time.Duration, fire func()) SchedulerTimer {
			return time.AfterFunc(delay, fire)
		},
		delay: config.Interval,
	}
}

// Run evaluates the shared deadline.
//
// It starts immediately when due, a manual request bypasses the deadline and
// joins work already in flight, and `force` lets an arrival or explicit intent
// bypass the automatic deadline. ran reports whether this call started or
// joined a check; a call that is not due only reports the current state.
func (s *UpdateScheduler) Run(manual, force bool) (ran bool, err error) {
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return false, errors.New("desktop update: polling is disposed")
	}
	// An automatic request joins the check in flight; a manual one starts its
	// own (the coordinator joins the network work) and only one completion
	// advances the retry delay (DSH activeChecks).
	if s.pending != nil && !manual {
		wait := s.pending
		s.mu.Unlock()
		<-wait
		return false, nil
	}
	// A zero deadline is the initial state: DSH starts `nextCheck` at -Infinity
	// so the first evaluation runs immediately.
	if !force && !s.nextCheck.IsZero() && s.now().Before(s.nextCheck) {
		s.mu.Unlock()
		return false, nil
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.activeChecks++
	done := make(chan struct{})
	s.pending = done
	s.mu.Unlock()

	checkErr := s.runCheck(manual)

	s.mu.Lock()
	s.activeChecks--
	finish := s.activeChecks == 0
	if finish {
		s.pending = nil
	}
	s.mu.Unlock()
	if finish {
		s.schedule(checkErr != nil)
	}
	close(done)
	return true, checkErr
}

// Dispose stops timers; a check already in flight completes without rearming.
func (s *UpdateScheduler) Dispose() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disposed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

// runCheck runs the injected operation.
func (s *UpdateScheduler) runCheck(manual bool) error {
	if s.Check == nil {
		return nil
	}
	return s.Check(manual)
}

// schedule arms the next check from the last outcome.
func (s *UpdateScheduler) schedule(failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disposed {
		return
	}
	interval := s.Config.Interval
	maxBackoff := s.Config.MaxBackoff
	if failed {
		s.delay *= 2
		if s.delay > maxBackoff {
			s.delay = maxBackoff
		}
	} else {
		s.delay = interval
	}
	jitter := s.Config.Jitter
	lower := float64(s.delay) * (1 - jitter)
	if lower < float64(MinUpdateCheckDelay) {
		lower = float64(MinUpdateCheckDelay)
	}
	upper := float64(s.delay) * (1 + jitter)
	if upper > float64(maxBackoff) {
		upper = float64(maxBackoff)
	}
	delay := time.Duration(math.Round(lower + (upper-lower)*s.random()))
	s.nextCheck = s.now().Add(delay)
	s.timer = s.after(delay, func() {
		if _, err := s.Run(false, true); err != nil && s.OnError != nil {
			s.OnError(err)
		}
	})
}

// now reads the injected clock.
func (s *UpdateScheduler) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// random reads the injected sampler.
func (s *UpdateScheduler) random() float64 {
	if s.Random == nil {
		return randFloat64()
	}
	return s.Random()
}

// after arms the injected timer.
func (s *UpdateScheduler) after(delay time.Duration, fire func()) SchedulerTimer {
	if s.After == nil {
		return time.AfterFunc(delay, fire)
	}
	return s.After(delay, fire)
}

// randFloat64 samples [0, 1) from the process random source.
func randFloat64() float64 {
	return rand.Float64()
}
