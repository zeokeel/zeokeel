// Port of DSH packages/host/directory-picker-native/src/win32-dialog.ts and
// win32-dialog-worker.ts.
//
// The Win32 folder dialog behind an abortable worker: DSH runs the COM
// conversation in a spawned Node child; Go runs it on a dedicated,
// OS-locked goroutine (see PARITY.md). Abort is serviced by posting WM_CLOSE
// to the dialog thread's windows until the worker reports, with a bounded
// budget after which the worker is abandoned.

package directorypickernative

import (
	"context"
	"errors"
	"time"
)

// Win32DialogWorkerMessage is one worker report: `showing` (with the dialog
// thread id), `done` (with the path, nil on cancel), or `error`.
type Win32DialogWorkerMessage struct {
	Kind     string
	ThreadID uint32
	Path     *string
	Message  string
}

// Win32DialogEvent is one worker event: a message, a worker failure, or exit.
type Win32DialogEvent struct {
	Message *Win32DialogWorkerMessage
	Err     error
	Exit    bool
}

// Win32DialogWorker is the dialog worker's event stream and kill switch.
type Win32DialogWorker interface {
	Events() <-chan Win32DialogEvent
	Kill()
}

// Win32DialogInternals are test hooks.
type Win32DialogInternals struct {
	SpawnWorker        func(title string) Win32DialogWorker
	CloseThreadWindows func(threadID uint32) error
	CloseRetry         time.Duration
}

const (
	closeRetry       = 150 * time.Millisecond
	closeMaxAttempts = 20
)

// PickWin32Directory opens the folder dialog worker and waits for its
// result; ctx cancellation closes the dialog.
func PickWin32Directory(ctx context.Context, internals Win32DialogInternals) (*string, error) {
	if ctx.Err() != nil {
		return nil, errors.New("native directory picker aborted")
	}
	spawn := internals.SpawnWorker
	if spawn == nil {
		spawn = spawnDialogWorker
	}
	closeWindows := internals.CloseThreadWindows
	if closeWindows == nil {
		closeWindows = closeThreadWindows
	}
	retry := internals.CloseRetry
	if retry == 0 {
		retry = closeRetry
	}

	worker := spawn(DialogTitle)
	events := worker.Events()
	var dialogThread *uint32
	postClose := func() {
		if dialogThread != nil {
			id := *dialogThread
			go func() { _ = closeWindows(id) }()
		}
	}
	abort := ctx.Done()
	var tick <-chan time.Time
	attempts := 0
	for {
		select {
		case <-abort:
			abort = nil
			ticker := time.NewTicker(retry)
			defer ticker.Stop()
			tick = ticker.C
			postClose()
		case <-tick:
			attempts++
			if attempts > closeMaxAttempts {
				worker.Kill()
				return nil, errors.New("native directory picker aborted (dialog unresponsive; worker killed)")
			}
			postClose()
		case event, ok := <-events:
			switch {
			case !ok || event.Exit:
				return nil, errors.New("win32 folder dialog worker exited before reporting a result")
			case event.Err != nil:
				return nil, event.Err
			case event.Message == nil:
				continue
			}
			switch message := event.Message; message.Kind {
			case "showing":
				id := message.ThreadID
				dialogThread = &id
				if ctx.Err() != nil {
					postClose()
				}
			case "done":
				if ctx.Err() != nil {
					return nil, errors.New("native directory picker aborted")
				}
				return message.Path, nil
			case "error":
				return nil, errors.New("win32 folder dialog failed: " + message.Message)
			}
		}
	}
}

// goroutineWorker runs the conversation on one OS-locked goroutine.
type goroutineWorker struct{ events chan Win32DialogEvent }

func (w *goroutineWorker) Events() <-chan Win32DialogEvent { return w.events }

// Kill abandons the worker: a goroutine cannot be killed, so the dialog
// thread stays until its modal loop returns (see PARITY.md).
func (w *goroutineWorker) Kill() {}

func startWorker(title string, run func(title string, onShowing func(uint32)) (*string, error)) Win32DialogWorker {
	worker := &goroutineWorker{events: make(chan Win32DialogEvent, 4)}
	go func() {
		path, err := run(title, func(threadID uint32) {
			worker.events <- Win32DialogEvent{Message: &Win32DialogWorkerMessage{Kind: "showing", ThreadID: threadID}}
		})
		if err != nil {
			worker.events <- Win32DialogEvent{Message: &Win32DialogWorkerMessage{Kind: "error", Message: err.Error()}}
		} else {
			worker.events <- Win32DialogEvent{Message: &Win32DialogWorkerMessage{Kind: "done", Path: path}}
		}
		worker.events <- Win32DialogEvent{Exit: true}
	}()
	return worker
}
