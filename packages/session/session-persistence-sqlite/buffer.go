// Port of DSH packages/session/session-persistence-sqlite/src/buffer.ts.
//
// Ordered live-event batching shared by the persistence backends.

package sessionpersistencesqlite

import (
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// liveWriteOptions are the backend-owned serialization and commit operations.
type liveWriteOptions struct {
	delay       time.Duration
	maxEvents   int
	enqueue     func(operation func() error) error
	persist     func(batch []session.SessionEvent) error
	retry       func(err error) bool
	canSchedule func() bool
}

type drainRun struct {
	done chan struct{}
	err  error
}

// liveWriteBuffer retains admitted copies until commit, pausing automatic
// retries after failure.
type liveWriteBuffer struct {
	options  liveWriteOptions
	mu       sync.Mutex
	events   []session.SessionEvent
	timer    *time.Timer
	draining *drainRun
	paused   bool
	report   func(error)
}

func (b *liveWriteBuffer) length() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.events) }

func (b *liveWriteBuffer) active() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.draining != nil }

// append admits exclusively owned event copies and schedules their deadline.
func (b *liveWriteBuffer) append(events []session.SessionEvent, report func(error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, events...)
	b.report = report
	if b.paused || !b.options.canSchedule() {
		return
	}
	if len(b.events) >= b.options.maxEvents {
		go func() {
			if err := b.drain(); err != nil {
				report(err)
			}
		}()
	} else if b.timer == nil {
		b.timer = time.AfterFunc(b.options.delay, func() {
			b.mu.Lock()
			b.timer = nil
			b.mu.Unlock()
			if err := b.drain(); err != nil {
				report(err)
			}
		})
	}
}

// drain commits all admitted events in order; concurrent callers join one drain.
func (b *liveWriteBuffer) drain() error {
	b.mu.Lock()
	if run := b.draining; run != nil {
		b.mu.Unlock()
		<-run.done
		return run.err
	}
	run := &drainRun{done: make(chan struct{})}
	b.draining = run
	b.cancelTimerLocked()
	b.paused = false
	b.mu.Unlock()
	run.err = b.commit()
	b.mu.Lock()
	b.draining = nil
	restart := len(b.events) > 0 && !b.paused && b.options.canSchedule() && b.report != nil
	report := b.report
	b.mu.Unlock()
	close(run.done)
	if restart {
		go func() {
			if err := b.drain(); err != nil {
				report(err)
			}
		}()
	}
	return run.err
}

func (b *liveWriteBuffer) cancelTimerLocked() {
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
}

func (b *liveWriteBuffer) commit() error {
	for b.length() > 0 {
		err := b.options.enqueue(func() error {
			b.mu.Lock()
			b.cancelTimerLocked()
			n := min(len(b.events), b.options.maxEvents)
			batch := append([]session.SessionEvent(nil), b.events[:n]...)
			b.events = b.events[n:]
			b.mu.Unlock()
			if err := b.options.persist(batch); err != nil {
				b.mu.Lock()
				if b.options.retry(err) {
					b.events = append(batch, b.events...)
				}
				b.paused = true
				b.mu.Unlock()
				return err
			}
			return nil
		})
		if err != nil {
			b.mu.Lock()
			b.paused = true
			b.mu.Unlock()
			return err
		}
	}
	return nil
}
