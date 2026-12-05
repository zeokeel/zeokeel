// Port of DSH packages/subagent/subagent/src/out-of-process.ts.
//
// Provider-side vocabulary for OUT-OF-PROCESS subagent backends — the pieces
// that enforce this seam's own contracts around a child in another process:
// the no-capabilities advertisement, timing-bound validation, child
// working-directory validation, the never-reject result settlement, and the
// standard run-handle publication. The process machinery itself belongs to the
// `dsh-subprocess` seam.

package subagent

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// MAX_SUBAGENT_DIAGNOSTIC_BYTES is the maximum UTF-8 size of
// Result.Diagnostic.
const MAX_SUBAGENT_DIAGNOSTIC_BYTES = 4096

// DiagnosticTruncationSuffix marks a truncated diagnostic.
const DiagnosticTruncationSuffix = "\n[diagnostic truncated]"

// NO_START_CAPABILITIES is the capability advertisement of an out-of-process
// backend: NONE. A child in another process cannot honor parent-enforced start
// features, so the service rejects a request needing any of them before start
// runs — never accepted-then-ignored.
var NO_START_CAPABILITIES = Capabilities{
	AgentOptions: false,
	AgentPreset:  false,
	OutputSchema: false,
	DepthLimit:   false,
}

// LimitSubagentDiagnostic limits provider-authored failure detail without
// splitting a UTF-8 sequence.
func LimitSubagentDiagnostic(diagnostic string) string {
	if len(diagnostic) <= MAX_SUBAGENT_DIAGNOSTIC_BYTES {
		return diagnostic
	}
	prefix := MAX_SUBAGENT_DIAGNOSTIC_BYTES - len(DiagnosticTruncationSuffix)
	for prefix > 0 && prefix < len(diagnostic) && !utf8.RuneStart(diagnostic[prefix]) {
		prefix--
	}
	return diagnostic[:prefix] + DiagnosticTruncationSuffix
}

// normalizeSubagentDiagnostic enforces the byte limit on a provider-returned
// diagnostic.
func normalizeSubagentDiagnostic(result Result) Result {
	if result.Diagnostic == "" {
		return result
	}
	result.Diagnostic = LimitSubagentDiagnostic(result.Diagnostic)
	return result
}

// AssertPositiveFinite asserts a configured timing bound is a positive finite
// number (it bounds a teardown or shutdown wait; zero, negative, or NaN would
// skip or wedge it).
func AssertPositiveFinite(prefix, name string, value float64) error {
	if value <= 0 || value != value || value > 1e308 || value < -1e308 {
		return &TypeError{Message: prefix + ": " + name + " must be a positive finite number"}
	}
	return nil
}

// isEnterableDirectory reports whether path names an existing directory the
// harness can ENTER: a subprocess cwd needs search permission or spawn fails
// EACCES.
func isEnterableDirectory(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	return searchable(path)
}

// AssertUsableCwd asserts cwd can actually host the child: absolute (it doubles
// as the child's workspace identity) and an existing directory (fail here,
// before the process boundary, instead of as an ambiguous spawn ENOENT).
func AssertUsableCwd(prefix, label, cwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", NewSubagentError(prefix+": "+label+" must be an absolute path: "+cwd, CodeInvalidCwd, nil)
	}
	if !isEnterableDirectory(cwd) {
		return "", NewSubagentError(prefix+": "+label+" is not an accessible directory: "+cwd, CodeInvalidCwd, nil)
	}
	return cwd, nil
}

// RunResultSettlement is the input to SettleRunResult.
type RunResultSettlement struct {
	// Attempt is the turn attempt (typically racing local cancellation); it
	// returns the terminal result.
	Attempt func() (Result, error)
	// CollectOutput snapshots the output when cancellation or failure wins
	// settlement.
	CollectOutput func() []llm.ContentBlock
	// CollectDiagnostic snapshots safe provider-authored detail (nil = none).
	CollectDiagnostic func() string
	// Cancelled reports whether local cancellation settled before the
	// attempt's outcome is observed.
	Cancelled func() bool
	// OnError is the diagnostic sink for a failure flattened to a stop reason
	// (nil = none); a panic from it is contained.
	OnError func(err error, stopReason StopReason)
	// Signal is the request's cancellation signal.
	Signal context.Context
	// OnAbort is the abort cleanup registered at start.
	OnAbort func()
}

// SettleRunResult settles an out-of-process run result under the seam
// contract: Result never rejects after publication. A normally completed or
// failed attempt resolves as `aborted` when cancellation already settled
// locally; another failure is flattened to StopError through the contained
// diagnostic sink. Provider-returned diagnostics use the same byte limit.
func SettleRunResult(parts RunResultSettlement) Result {
	defer parts.OnAbort()
	result, err := func() (Result, error) {
		defer func() {
			// A panicking attempt is the failure the seam must flatten.
		}()
		return parts.Attempt()
	}()
	if err != nil {
		// Cover a failure already queued when cancellation arrives.
		if parts.Cancelled != nil && parts.Cancelled() {
			return Result{Output: parts.CollectOutput(), StopReason: StopAborted}
		}
		if parts.OnError != nil {
			func() {
				defer func() { _ = recover() }()
				parts.OnError(err, StopError)
			}()
		}
		diagnostic := ""
		if parts.CollectDiagnostic != nil {
			diagnostic = LimitSubagentDiagnostic(parts.CollectDiagnostic())
		}
		return Result{Output: parts.CollectOutput(), Diagnostic: diagnostic, StopReason: StopError}
	}
	if parts.Cancelled != nil && parts.Cancelled() {
		return Result{Output: parts.CollectOutput(), StopReason: StopAborted}
	}
	return normalizeSubagentDiagnostic(result)
}

// SubprocessRunHandleParts is the input to SubprocessRunHandle.
type SubprocessRunHandleParts struct {
	// ID is the parent-scoped run id.
	ID session.SessionID
	// Result is the flattened, never-rejecting result.
	Result *ResultFuture
	// Signal is the request's cancellation signal.
	Signal context.Context
	// OnAbort removes the abort wiring.
	OnAbort func()
	// RequestCancel settles local cancellation so Result resolves without the
	// child.
	RequestCancel func()
	// Teardown tears the child process down to quiescence.
	Teardown func() error
}

// SubprocessRunHandle publishes the seam run handle for an out-of-process
// child. Dispose is idempotent (one memoized teardown): it removes the abort
// wiring, settles local cancellation — there is no assumption the child
// cooperates — and then awaits the backend's teardown to actual exit.
func SubprocessRunHandle(parts SubprocessRunHandleParts) *Run {
	var mu sync.Mutex
	var disposal error
	var disposed bool
	return &Run{
		ID:     parts.ID,
		Result: parts.Result,
		Dispose: func() error {
			mu.Lock()
			if disposed {
				defer mu.Unlock()
				return disposal
			}
			disposed = true
			mu.Unlock()
			parts.OnAbort()
			parts.RequestCancel()
			err := parts.Teardown()
			mu.Lock()
			disposal = err
			mu.Unlock()
			return err
		},
	}
}
