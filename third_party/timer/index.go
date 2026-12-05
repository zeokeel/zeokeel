// Port of DSH vendor/timer/src/index.ts.
//
// DSH mixes the service methods into every Context (`ctx.timeout()`), and the
// effect belongs to the calling Context's fiber. Go has no mixins: every
// method takes that Context explicitly. Callbacks run on their own goroutine
// (time.AfterFunc), not on a single event loop. Delays are time.Duration
// (DSH: milliseconds).

package timer

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name.
const ServiceName = "timer"

// Key is the `timer` service.
var Key = cordis.NewServiceKey[*TimerService](ServiceName)

// ErrDisposed is the rejection of a pending Sleep or interval iterator whose
// Context unloaded.
var ErrDisposed = errors.New("Context has been disposed")

// Plugin provides `timer`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return ServiceName }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, &TimerService{})
	return err
}

// TimerService is the disposable timer helper service.
type TimerService struct{}

// effect registers body as a labelled effect of ctx; body receives the
// disposer of its own effect once registration completes (DSH reads the
// `dispose` binding from inside its timer callback).
func effect(ctx cordis.Context, label string, body func(self func()) func()) (func(), error) {
	ready := make(chan struct{})
	var disposer *cordis.Disposer
	self := func() {
		<-ready
		if disposer != nil {
			disposer.Dispose()
		}
	}
	d, err := ctx.EffectLabeled(label, func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(body(self))}
	})
	disposer = d
	close(ready)
	if err != nil {
		return nil, err
	}
	return d.Dispose, nil
}

// SetTimeout is the deprecated alias of Timeout.
func (t *TimerService) SetTimeout(ctx cordis.Context, callback func(), delay time.Duration) (func(), error) {
	return t.Timeout(ctx, callback, delay)
}

// SetInterval is the deprecated alias of Interval.
func (t *TimerService) SetInterval(ctx cordis.Context, callback func(), delay time.Duration) (func(), error) {
	return t.Interval(ctx, callback, delay)
}

// Timeout runs callback once after delay unless ctx unloads first; the
// returned func cancels it.
func (t *TimerService) Timeout(ctx cordis.Context, callback func(), delay time.Duration) (func(), error) {
	return effect(ctx, "ctx.timeout()", func(dispose func()) func() {
		timer := time.AfterFunc(delay, func() {
			dispose()
			callback()
		})
		return func() { timer.Stop() }
	})
}

// Sleep blocks for delay (DSH `ctx.timeout(delay)` promise). It returns
// ErrDisposed when ctx unloads first.
func (t *TimerService) Sleep(ctx cordis.Context, delay time.Duration) error {
	done := make(chan error, 1)
	dispose, err := effect(ctx, "ctx.timeout()", func(func()) func() {
		timer := time.AfterFunc(delay, func() {
			select {
			case done <- nil:
			default:
			}
		})
		return func() {
			timer.Stop()
			select {
			case done <- ErrDisposed:
			default:
			}
		}
	})
	if err != nil {
		return err
	}
	result := <-done
	dispose()
	return result
}

// Interval runs callback every delay until ctx unloads or the returned func
// is called.
func (t *TimerService) Interval(ctx cordis.Context, callback func(), delay time.Duration) (func(), error) {
	return effect(ctx, "ctx.interval()", func(func()) func() {
		ticker := time.NewTicker(max(delay, time.Millisecond))
		stop := make(chan struct{})
		var stopped atomic.Bool
		go func() {
			for {
				select {
				case <-ticker.C:
					if !stopped.Load() {
						callback()
					}
				case <-stop:
					return
				}
			}
		}()
		var once sync.Once
		return func() {
			once.Do(func() {
				stopped.Store(true)
				ticker.Stop()
				close(stop)
			})
		}
	})
}

// Ticks is the async iterator of `ctx.interval(delay)`: each Next waits for
// the next tick; ticks with no waiting Next are dropped.
type Ticks struct {
	mu      sync.Mutex
	done    bool
	reason  error
	waiters []chan error
	dispose func()
}

// Ticks opens an interval iterator owned by ctx.
func (t *TimerService) Ticks(ctx cordis.Context, delay time.Duration) (*Ticks, error) {
	ticks := &Ticks{}
	dispose, err := effect(ctx, "ctx.interval()", func(func()) func() {
		ticker := time.NewTicker(max(delay, time.Millisecond))
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-ticker.C:
					ticks.mu.Lock()
					if len(ticks.waiters) > 0 {
						waiter := ticks.waiters[0]
						ticks.waiters = ticks.waiters[1:]
						waiter <- nil
					}
					ticks.mu.Unlock()
				case <-stop:
					return
				}
			}
		}()
		var once sync.Once
		return func() {
			once.Do(func() {
				ticker.Stop()
				close(stop)
				ticks.finish(ErrDisposed)
			})
		}
	})
	if err != nil {
		return nil, err
	}
	ticks.dispose = dispose
	return ticks, nil
}

// finish ends the iterator once: reason nil is `return()`, else `throw()`.
func (t *Ticks) finish(reason error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.done, t.reason = true, reason
	}
	for _, waiter := range t.waiters {
		waiter <- reason
	}
	t.waiters = nil
}

// Next waits for the next tick. It returns false once the iterator returned,
// and the failure once it was thrown into or its Context unloaded.
func (t *Ticks) Next() (bool, error) {
	t.mu.Lock()
	if t.done {
		reason := t.reason
		t.mu.Unlock()
		return false, reason
	}
	waiter := make(chan error, 1)
	t.waiters = append(t.waiters, waiter)
	t.mu.Unlock()
	if err := <-waiter; err != nil {
		return false, err
	}
	t.mu.Lock()
	done := t.done && t.reason == nil
	t.mu.Unlock()
	return !done, nil
}

// Return ends the iterator: pending and later Next calls return false.
func (t *Ticks) Return() {
	t.finish(nil)
	if t.dispose != nil {
		t.dispose()
	}
}

// Throw ends the iterator with reason: pending Next calls fail with it.
func (t *Ticks) Throw(reason error) {
	t.finish(reason)
	if t.dispose != nil {
		t.dispose()
	}
}

// Scheduled is a throttled or debounced function: Call schedules it, Dispose
// cancels it permanently.
type Scheduled struct {
	mu       sync.Mutex
	disposed bool
	timer    *time.Timer
	trigger  func(args []any) *time.Timer
	dispose  func()
}

func (t *TimerService) schedule(ctx cordis.Context, label string, trigger func(args []any) *time.Timer) (*Scheduled, error) {
	scheduled := &Scheduled{trigger: trigger}
	dispose, err := effect(ctx, label, func(func()) func() {
		return func() {
			scheduled.mu.Lock()
			defer scheduled.mu.Unlock()
			scheduled.disposed = true
			if scheduled.timer != nil {
				scheduled.timer.Stop()
				scheduled.timer = nil
			}
		}
	})
	if err != nil {
		return nil, err
	}
	scheduled.dispose = dispose
	return scheduled, nil
}

// Call invokes the wrapper; it is a no-op after disposal.
func (s *Scheduled) Call(args ...any) {
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	next := s.trigger(args)
	s.mu.Lock()
	s.timer = next
	if s.disposed && next != nil {
		next.Stop()
	}
	s.mu.Unlock()
}

// Dispose cancels the pending call and withdraws the effect.
func (s *Scheduled) Dispose() { s.dispose() }

// Throttle returns a throttled callback whose pending trailing call is
// cancelled with ctx: a call runs immediately when delay has elapsed since
// the last run, else (unless noTrailing) once the remainder elapses.
func (t *TimerService) Throttle(ctx cordis.Context, callback func(args ...any), delay time.Duration, noTrailing bool) (*Scheduled, error) {
	var mu sync.Mutex
	lastCall := math.Inf(-1)
	execute := func(args []any) {
		mu.Lock()
		lastCall = float64(time.Now().UnixMilli())
		mu.Unlock()
		callback(args...)
	}
	return t.schedule(ctx, "ctx.throttle()", func(args []any) *time.Timer {
		now := float64(time.Now().UnixMilli())
		mu.Lock()
		remaining := float64(delay.Milliseconds()) - now + lastCall
		mu.Unlock()
		if remaining <= 0 {
			execute(args)
		} else if !noTrailing {
			return time.AfterFunc(time.Duration(remaining)*time.Millisecond, func() { execute(args) })
		}
		return nil
	})
}

// Debounce returns a debounced callback whose pending call is cancelled with
// ctx: each call restarts the delay.
func (t *TimerService) Debounce(ctx cordis.Context, callback func(args ...any), delay time.Duration) (*Scheduled, error) {
	return t.schedule(ctx, "ctx.debounce()", func(args []any) *time.Timer {
		return time.AfterFunc(delay, func() { callback(args...) })
	})
}
