// Port of DSH packages/boot/app-boot/src/index.ts `installFailLoud`: turn an
// unhandled failure, at any point in the process lifetime, into one labelled
// stderr diagnostic and `exit(1)`.
//
// Go has no process-level rejection events, so the port keeps DSH's contract
// at the two places a Go process can fail unhandled:
//
//   - `Recover` is the deferred hook a launcher installs around work that may
//     panic (a panic in the mounted tree is DSH's "fatal load failure"); and
//   - `Go` runs a goroutine whose panic would otherwise kill the process with
//     Go's own stack dump and status 2.
//
// The first reported failure is the diagnosis: later ones are swallowed while
// the teardown runs, because only the first failure explains the state. The
// release hook is awaited under `FailLoudReleaseTimeout` so a wedged disposer
// delays the fatal exit but never cancels it. Stdout stays untouched, which is
// what a machine-readable surface needs.

package appboot

import (
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// FailLoudReleaseTimeout is how long InstallFailLoud waits for its release
// hook before exiting anyway (DSH FAIL_LOUD_RELEASE_TIMEOUT_MS).
const FailLoudReleaseTimeout = 2 * time.Second

// FailLoud labels, verbatim from DSH; the web profile's expected-output tests
// match them.
const (
	// FailLoudLoadLabel marks a failure while the tree was loading.
	FailLoudLoadLabel = "fatal load failure"
	// FailLoudExceptionLabel marks an uncaught exception.
	FailLoudExceptionLabel = "fatal uncaught exception"
)

// FailLoudExitCode is the status a fatal failure reports.
const FailLoudExitCode = 1

// FailLoudProcess is the slice of the process InstallFailLoud needs —
// injectable so tests exercise the handler without exiting the test binary.
type FailLoudProcess interface {
	// Stderr is where the fatal line is written.
	Stderr() io.Writer
	// Exit terminates the process with the given status. Callers treat it as
	// the end of the run.
	Exit(code int)
}

// FailLoud reports the first fatal failure and owns the exit.
type FailLoud struct {
	binName string
	proc    FailLoudProcess
	release func()

	mu      sync.Mutex
	exiting bool
	done    chan struct{}
}

// InstallFailLoud installs the fatal-failure handlers: a panic recovered by
// `Recover` (or raised inside a `Go` goroutine) becomes one labelled stderr
// line and exit 1 after the optional release hook settles or times out. It
// returns the installed guard; `Uninstall` disarms it.
func InstallFailLoud(binName string, proc FailLoudProcess, release func()) *FailLoud {
	return &FailLoud{binName: binName, proc: proc, release: release, done: make(chan struct{})}
}

// LoadFailure reports a failure while the tree was loading.
func (f *FailLoud) LoadFailure(value any) { f.report(FailLoudLoadLabel, value) }

// UncaughtException reports an uncaught exception.
func (f *FailLoud) UncaughtException(value any) { f.report(FailLoudExceptionLabel, value) }

// Recover is the deferred hook: a recovered panic is reported as an uncaught
// exception. It must be deferred directly by the function whose panics it
// owns.
func (f *FailLoud) Recover() {
	value := recover()
	if value == nil {
		return
	}
	f.report(FailLoudExceptionLabel, panicDetail(value))
}

// RecoverLoadFailure is the deferred hook for the boot path: a recovered panic
// is reported as a fatal load failure.
func (f *FailLoud) RecoverLoadFailure() {
	value := recover()
	if value == nil {
		return
	}
	f.report(FailLoudLoadLabel, panicDetail(value))
}

// Go runs fn in its own goroutine, reporting a panic there as an uncaught
// exception instead of letting Go print a stack dump and exit 2.
func (f *FailLoud) Go(fn func()) {
	go func() {
		defer f.Recover()
		fn()
	}()
}

// Wait blocks until the fatal exit committed, or forever when the process
// keeps running. Tests use it to observe the release-then-exit order.
func (f *FailLoud) Wait() { <-f.done }

// Exiting reports whether a fatal failure is already being handled.
func (f *FailLoud) Exiting() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exiting
}

// Uninstall disarms the guard: later failures are ignored.
func (f *FailLoud) Uninstall() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exiting = true
}

// report writes one labelled line and owns the exit.
func (f *FailLoud) report(label string, value any) {
	f.mu.Lock()
	if f.exiting {
		// A release in flight already owns the exit; a later failure must not
		// overwrite the diagnosis.
		f.mu.Unlock()
		return
	}
	f.exiting = true
	f.mu.Unlock()
	fmt.Fprintf(f.proc.Stderr(), "%s: %s: %s\n", f.binName, label, inspectValue(value))
	if f.release == nil {
		f.proc.Exit(FailLoudExitCode)
		close(f.done)
		return
	}
	// The handler stays armed while the release runs — removing it would let a
	// second concurrent failure become an uncaught panic mid-teardown — so
	// `report`'s latch keeps the first failure the reported one.
	go func() {
		defer close(f.done)
		released := make(chan struct{})
		go func() {
			defer close(released)
			defer func() { _ = recover() }()
			f.release()
		}()
		select {
		case <-released:
		case <-time.After(FailLoudReleaseTimeout):
			// A wedged disposer must delay the fatal exit, never cancel it.
		}
		f.proc.Exit(FailLoudExitCode)
	}()
}

// panicDetail renders a recovered panic value the way a diagnostic line reads:
// the value, plus the stack that produced it.
func panicDetail(value any) string {
	return inspectValue(value) + "\n" + strings.TrimRight(string(debug.Stack()), "\n")
}

// inspectValue renders a failure value as `util.inspect` would in one line: an
// error's message, a string as itself, anything else formatted.
func inspectValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case error:
		return typed.Error()
	}
	return fmt.Sprintf("%+v", value)
}
