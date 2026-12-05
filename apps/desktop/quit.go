// Port of DSH apps/desktop/src/quit-confirmation.ts.
//
// Quitting proceeds silently only when the Host reports nothing to interrupt;
// an unknown state warns about running tasks rather than quitting silently, and
// one decision runs at a time because a repeated quit request joins the open
// confirmation instead of stacking a second dialog.

package main

import (
	"context"
	"errors"
	"sync"

	desktophost "github.com/zeokeel/zeokeel/apps/desktop-host"
)

// ErrNoInspection reports that no Host inspection is available yet. DSH's
// `inspect` is undefined until the Host is ready, and that state quits
// proceeds: nothing can be running before the Host starts.
var ErrNoInspection = errors.New("desktop quit: no inspection available")

// QuitPrompt is the explanation shown before quitting, or QuitSilent when
// quitting interrupts nothing.
type QuitPrompt string

// Quit prompts.
const (
	QuitSilent    QuitPrompt = ""
	QuitActive    QuitPrompt = "active"
	QuitScheduled QuitPrompt = "scheduled"
	QuitBoth      QuitPrompt = "both"
)

// ResolveQuitPrompt chooses the confirmation copy for one inspection result.
//
// known is false when the inspection failed or missed its deadline; that
// unknown state reads as interruptible work.
func ResolveQuitPrompt(inspection desktophost.DesktopQuitInspection, known bool) QuitPrompt {
	if !known {
		return QuitActive
	}
	switch {
	case inspection.ActiveTasks && inspection.ScheduledTasks:
		return QuitBoth
	case inspection.ActiveTasks:
		return QuitActive
	case inspection.ScheduledTasks:
		return QuitScheduled
	}
	return QuitSilent
}

// QuitConfirmer is one quit decision at a time.
type QuitConfirmer struct {
	// Inspect asks the Host what quitting would interrupt. A nil Inspect means
	// no Host is ready, so nothing can be running and the quit proceeds.
	Inspect func(context.Context) (desktophost.DesktopQuitInspection, error)
	// Ask shows the native confirmation and reports whether the user approved.
	Ask func(context.Context, QuitPrompt) (bool, error)

	mu        sync.Mutex
	pending   chan struct{}
	result    bool
	hasResult bool
	disposed  bool
}

// Confirm decides whether the quit may proceed.
//
// The inspection runs once per decision; work that starts or ends while the
// confirmation is open does not change its copy, and approval never
// re-inspects.
func (c *QuitConfirmer) Confirm(ctx context.Context) (bool, error) {
	c.mu.Lock()
	if c.disposed {
		c.mu.Unlock()
		return false, nil
	}
	if c.pending != nil {
		wait := c.pending
		c.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return false, ctx.Err()
		}
		c.mu.Lock()
		approved := c.hasResult && c.result
		c.mu.Unlock()
		return approved, nil
	}
	decided := make(chan struct{})
	c.pending = decided
	c.mu.Unlock()

	approved, err := c.decide(ctx)

	c.mu.Lock()
	c.pending = nil
	c.hasResult = true
	c.result = approved
	disposed := c.disposed
	c.mu.Unlock()
	close(decided)
	if disposed {
		return false, nil
	}
	return approved, err
}

// decide runs one inspection and, when needed, one confirmation.
func (c *QuitConfirmer) decide(ctx context.Context) (bool, error) {
	if c.Inspect == nil {
		return true, nil
	}
	inspection, err := c.Inspect(ctx)
	if errors.Is(err, ErrNoInspection) {
		return true, nil
	}
	known := err == nil
	if err != nil {
		// A failed inspection is an unknown state, never "nothing to lose".
		inspection = desktophost.DesktopQuitInspection{}
	}
	prompt := ResolveQuitPrompt(inspection, known)
	if prompt == QuitSilent {
		return true, nil
	}
	if c.Ask == nil {
		return false, errors.New("desktop quit: no confirmation dialog is available")
	}
	return c.Ask(ctx, prompt)
}

// Dispose stops deciding: a pending decision resolves to false and later
// requests do the same (DSH `quitConfirmation.dispose`).
func (c *QuitConfirmer) Dispose() {
	c.mu.Lock()
	c.disposed = true
	c.mu.Unlock()
}

// PromptText renders the confirmation body for one prompt.
func PromptText(prompt QuitPrompt, messages Messages) string {
	switch prompt {
	case QuitActive:
		return messages.QuitActiveTasks
	case QuitScheduled:
		return messages.QuitScheduledTasks
	case QuitBoth:
		return messages.QuitActiveAndScheduledTasks
	}
	return ""
}
