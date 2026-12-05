// Port of DSH packages/subagent/subagent-codex/src/run.ts.
//
// One-shot Codex child lifecycle: spawn the real app-server through the
// subprocess seam, publish only after initialization and ephemeral thread
// creation, flatten post-publication failures, and dispose to whole-range
// quiescence.

package subagentcodex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	cryptoutil "github.com/zeokeel/zeokeel/packages/util/crypto"
)

// DefaultDisposeGraceMs is the default POSIX grace between subprocess
// termination tiers.
const DefaultDisposeGraceMs = 3000

// PermissionMode is a profile-selectable non-interactive Codex permission mode.
type PermissionMode string

// Native non-interactive Codex modes.
const (
	// PermissionNever runs without any interactive approval.
	PermissionNever PermissionMode = "never"
	// PermissionApproveForMe reviews approvals automatically.
	PermissionApproveForMe PermissionMode = "approve-for-me"
	// PermissionDangerouslyBypass skips approvals and the sandbox.
	PermissionDangerouslyBypass PermissionMode = "dangerously-bypass-approvals-and-sandbox"
)

// CodexPermissionModes are the native non-interactive Codex modes mapped to
// official `thread/start` fields.
var CodexPermissionModes = []PermissionMode{
	PermissionNever,
	PermissionApproveForMe,
	PermissionDangerouslyBypass,
}

// DefaultPermissionMode is the safe default for unattended Codex runs.
const DefaultPermissionMode = PermissionNever

// rollbackOutcomeYield bounds how long an unpublished rollback waits for an
// already-exiting child's outcome (DSH yields one event-loop turn there).
const rollbackOutcomeYield = 100 * time.Millisecond

// Failure stages appended to the wire's own stages.
const (
	FailureStageProcess  = "process"
	FailureStageTeardown = "teardown"
	// FailureStageInitialize covers the unpublished handshake.
	FailureStageInitialize = "initialize"
	// FailureStageThreadStart covers ephemeral thread creation.
	FailureStageThreadStart = "thread-start"
)

// CodexFailureFacts are the fixed safe facts of one run failure.
type CodexFailureFacts struct {
	// Stage is the lifecycle stage that failed.
	Stage string
	// Category is the failure category.
	Category string
	// HTTPStatus is the transport HTTP status, when known.
	HTTPStatus *int
	// Outcome is the observed process outcome, when known.
	Outcome *subprocess.Outcome
}

// codexFailureDiagnostic renders DSH's fixed diagnostic line.
func codexFailureDiagnostic(facts CodexFailureFacts) string {
	fields := []string{"product: Codex", "stage: " + facts.Stage, "category: " + facts.Category}
	if facts.HTTPStatus != nil {
		fields = append(fields, "HTTP status: "+strconv.Itoa(*facts.HTTPStatus))
	}
	if facts.Outcome != nil {
		if facts.Outcome.ExitCode != nil {
			fields = append(fields, "exit code: "+strconv.Itoa(*facts.Outcome.ExitCode))
		}
		if facts.Outcome.Signal != "" {
			fields = append(fields, "signal: "+facts.Outcome.Signal)
		}
	}
	return "Product subagent failure (" + strings.Join(fields, "; ") + ")"
}

// CodexRunFailure is one fixed-fact run failure.
type CodexRunFailure struct {
	// Facts are the provider-owned structured facts.
	Facts CodexFailureFacts
	// Cause is the original host failure, retained for internal diagnostics.
	Cause error
}

// Error implements error with DSH's safe message.
func (e *CodexRunFailure) Error() string { return "subagent-codex: " + codexFailureDiagnostic(e.Facts) }

// Unwrap exposes the original failure for internal diagnostics.
func (e *CodexRunFailure) Unwrap() error { return e.Cause }

// CodexStartupFailure hides an unpublished host failure behind fixed safe
// startup facts.
func CodexStartupFailure(cause error) error {
	return &CodexRunFailure{Facts: CodexFailureFacts{Stage: FailureStageInitialize, Category: WireCategoryUnknown}, Cause: cause}
}

// CodexAppServerArgv resolves the fixed app-server command.
//
// DSH spawns `process.execPath <@openai/codex package wrapper> app-server
// --stdio`. A Go host has neither the Node runtime nor the npm package tree, so
// the port resolves the user's own `codex` CLI from PATH — the same rule DSH
// applies to every other external product CLI — and never downloads or ships
// one. Tests replace this variable with a fake app-server binary.
var CodexAppServerArgv = func() ([]string, error) {
	path, err := exec.LookPath("codex")
	if err != nil {
		return nil, fmt.Errorf("subagent-codex: the codex CLI is not available on PATH: %w", err)
	}
	return []string{path, "app-server", "--stdio"}, nil
}

// CodexRunSpec is the fully resolved input for one Codex app-server run.
type CodexRunSpec struct {
	// Cwd is the selected child working directory, also supplied to
	// `thread/start`.
	Cwd string
	// Model is the profile-selected native model (used when HasModel).
	Model string
	// HasModel reports whether Model was configured.
	HasModel bool
	// PermissionMode is the profile-selected native non-interactive mode.
	PermissionMode PermissionMode
	// Env holds explicit deployment/test environment entries layered after
	// the shared scrub.
	Env map[string]string
	// DisposeGraceMs is the subprocess termination grace.
	DisposeGraceMs float64
	// Spawn is the shared subprocess service spawn operation.
	Spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)
	// OnError is the diagnostic sink for a post-publication error flattened
	// into a result.
	OnError func(error, subagent.StopReason)
}

// TextTask validates and preserves the one-shot task before crossing the
// process boundary.
func TextTask(prompt []llm.ContentBlock) ([]string, error) {
	if len(prompt) == 0 {
		return nil, newError("subagent-codex: the one-shot task must contain only text blocks")
	}
	texts := make([]string, 0, len(prompt))
	for _, block := range prompt {
		if block.Type != llm.BlockText {
			return nil, newError("subagent-codex: the one-shot task must contain only text blocks")
		}
		texts = append(texts, block.Text)
	}
	anyText := false
	for _, text := range texts {
		if len(trimmed(text)) > 0 {
			anyText = true
			break
		}
	}
	if !anyText {
		return nil, newError("subagent-codex: the one-shot task must not be empty")
	}
	return texts, nil
}

// DisposeCodexChild closes the private wire, terminates the managed range, and
// waits for the subprocess owner to prove it is quiescent.
func DisposeCodexChild(wire *CodexAppServerWire, child subprocess.Handle, outcome func() *subprocess.Outcome) error {
	wire.Close()
	if stdin := child.Stdin(); stdin != nil {
		_ = stdin.Close()
	}
	child.Terminate()
	if _, err := child.WaitForExit(nil); err != nil {
		return &CodexRunFailure{
			Facts: CodexFailureFacts{Stage: FailureStageTeardown, Category: WireCategoryUnknown, Outcome: outcomeOf(outcome)},
			Cause: err,
		}
	}
	_, _ = child.Done()
	return nil
}

// outcomeOf reads the observed process outcome.
func outcomeOf(outcome func() *subprocess.Outcome) *subprocess.Outcome {
	if outcome == nil {
		return nil
	}
	return outcome()
}

// aggregateError is DSH's `AggregateError` shape for a failure plus its
// cleanup failure.
type aggregateError struct {
	failures []error
	message  string
}

// Error implements error.
func (e *aggregateError) Error() string { return e.message }

// Unwrap exposes every aggregated failure.
func (e *aggregateError) Unwrap() []error { return e.failures }

// combine joins one primary failure with its cleanup failure.
func combine(primary, cleanup error) error {
	return &aggregateError{failures: []error{primary, cleanup}, message: primary.Error() + "; " + cleanup.Error()}
}

// envOverlay renders explicit environment entries as the seam's overlay.
func envOverlay(entries map[string]string) map[string]*string {
	if len(entries) == 0 {
		return nil
	}
	overlay := make(map[string]*string, len(entries))
	for name, value := range entries {
		overlay[name] = subprocess.Str(value)
	}
	return overlay
}

// graceDuration converts a millisecond grace to a Go duration.
func graceDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// StartCodexRun starts the real app-server child and publishes its one-shot
// run.
func StartCodexRun(request subagent.StartRequest, spec CodexRunSpec) (*subagent.Run, error) {
	texts, err := TextTask(request.Prompt)
	if err != nil {
		return nil, err
	}
	if isAborted(request.Signal) {
		return nil, newError("subagent-codex: request was aborted before app-server startup")
	}
	argv, err := CodexAppServerArgv()
	if err != nil {
		return nil, &CodexRunFailure{Facts: CodexFailureFacts{Stage: FailureStageInitialize, Category: WireCategoryUnknown}, Cause: err}
	}
	if spec.Spawn == nil {
		return nil, &CodexRunFailure{
			Facts: CodexFailureFacts{Stage: FailureStageInitialize, Category: WireCategoryUnknown},
			Cause: newError("subagent-codex: the subprocess service is unavailable"),
		}
	}
	child, err := spec.Spawn(subprocess.SpawnSpec{
		Argv: argv,
		Cwd:  spec.Cwd,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Pipe(),
		},
		GraceMs: spec.DisposeGraceMs,
		Env:     envOverlay(spec.Env),
	})
	if err != nil {
		return nil, &CodexRunFailure{Facts: CodexFailureFacts{Stage: FailureStageInitialize, Category: WireCategoryUnknown}, Cause: err}
	}

	wire := NewCodexAppServerWire(child.Stdout(), child.Stdin(), spec.PermissionMode, spec.Model, spec.HasModel)
	wire.Start()

	// Stderr is an observation sink, never a failure authority: forward it
	// verbatim and stop with the run.
	if stderr := child.Stderr(); stderr != nil {
		go func() {
			_, _ = io.Copy(os.Stderr, stderr)
		}()
	}

	// One shared watcher owns the process outcome; both disposal and failure
	// classification read it.
	var processMu sync.Mutex
	var processOutcome *subprocess.Outcome
	processWatcherDone := make(chan struct{})
	go func() {
		outcome, doneErr := child.Done()
		processMu.Lock()
		if doneErr == nil {
			recorded := outcome
			processOutcome = &recorded
		}
		processMu.Unlock()
		close(processWatcherDone)
	}()
	observedOutcome := func() *subprocess.Outcome {
		processMu.Lock()
		defer processMu.Unlock()
		return processOutcome
	}

	var disposeMu sync.Mutex
	var disposal error
	var disposed bool
	disposeProcess := func() error {
		disposeMu.Lock()
		if disposed {
			defer disposeMu.Unlock()
			return disposal
		}
		disposed = true
		disposeMu.Unlock()
		err := DisposeCodexChild(wire, child, observedOutcome)
		disposeMu.Lock()
		disposal = err
		disposeMu.Unlock()
		return err
	}

	runCtx, runCancel := context.WithCancelCause(context.Background())
	requestCancel := func() {
		if runCtx.Err() != nil {
			return
		}
		runCancel(newError("subagent-codex: run cancelled locally"))
		wire.Interrupt()
	}
	onAbort := func() { requestCancel() }
	stopAbort := context.AfterFunc(request.Signal, onAbort)
	cleanupAbort := func() {
		stopAbort()
		onAbort = func() {}
	}
	// awaitOutcome gives an already-exiting child the scheduling turn DSH grants
	// with setImmediate before an unpublished failure publishes its facts: the
	// protocol stream ends before the exit is observable, so a rollback that
	// reads the outcome immediately would lose "exit code"/"signal"
	// non-deterministically. A child that is still alive is not waited for
	// beyond the short bound; disposal terminates it either way.
	awaitOutcome := func() *subprocess.Outcome {
		wired := wire.EndedBeforeTerminal() && runCtx.Err() == nil
		if wired {
			timer := time.NewTimer(rollbackOutcomeYield)
			select {
			case <-processWatcherDone:
			case <-timer.C:
			}
			timer.Stop()
		}
		return observedOutcome()
	}

	startupStage := FailureStageInitialize
	if err := wire.Initialize(request.Signal); err != nil {
		return nil, codexRollback(err, startupStage, request.Signal, runCtx, cleanupAbort, disposeProcess, awaitOutcome)
	}
	startupStage = FailureStageThreadStart
	if err := wire.StartThread(request.Signal, spec.Cwd); err != nil {
		return nil, codexRollback(err, startupStage, request.Signal, runCtx, cleanupAbort, disposeProcess, awaitOutcome)
	}

	var diagnosticMu sync.Mutex
	var diagnostic string
	recordFailureDiagnostic := func(facts CodexFailureFacts) string {
		failure := codexFailureDiagnostic(facts)
		permission, hasPermission := wire.CollectDiagnostic()
		value := failure
		if hasPermission {
			value = failure + "\n" + permission
		}
		diagnosticMu.Lock()
		diagnostic = value
		diagnosticMu.Unlock()
		return value
	}
	withProcessOutcome := func(facts CodexFailureFacts) CodexFailureFacts {
		if outcome := observedOutcome(); outcome != nil && facts.Outcome == nil {
			facts.Outcome = outcome
		}
		return facts
	}

	future := subagent.NewResultFuture()
	go func() {
		result := subagent.SettleRunResult(subagent.RunResultSettlement{
			Attempt: func() (subagent.Result, error) {
				terminal, runErr := wire.RunTurn(runCtx, texts)
				if runErr != nil {
					if wire.EndedBeforeTerminal() && observedOutcome() == nil && runCtx.Err() == nil {
						waitCtx, cancel := context.WithTimeout(context.Background(), graceDuration(spec.DisposeGraceMs))
						_, _ = child.WaitForExit(waitCtx)
						cancel()
					}
					wireFacts := wire.CollectFailure()
					facts := withProcessOutcome(CodexFailureFacts{
						Stage: wireFacts.Stage, Category: wireFacts.Category, HTTPStatus: wireFacts.HTTPStatus,
					})
					var failure *CodexRunFailure
					if errors.As(runErr, &failure) {
						facts = withProcessOutcome(failure.Facts)
					}
					recordFailureDiagnostic(facts)
					if errors.As(runErr, &failure) {
						return subagent.Result{}, runErr
					}
					return subagent.Result{}, &CodexRunFailure{Facts: facts, Cause: runErr}
				}
				if terminal.StopReason != subagent.StopCompleted {
					wireFacts := wire.CollectFailure()
					facts := withProcessOutcome(CodexFailureFacts{
						Stage: wireFacts.Stage, Category: wireFacts.Category, HTTPStatus: wireFacts.HTTPStatus,
					})
					terminal.Diagnostic = recordFailureDiagnostic(facts)
					return terminal, nil
				}
				return terminal, nil
			},
			CollectOutput: func() []llm.ContentBlock { return wire.CollectOutput() },
			CollectDiagnostic: func() string {
				diagnosticMu.Lock()
				defer diagnosticMu.Unlock()
				return diagnostic
			},
			Cancelled: func() bool { return runCtx.Err() != nil },
			OnError:   spec.OnError,
			Signal:    request.Signal,
			OnAbort:   cleanupAbort,
		})
		future.Resolve(result)
	}()

	return subagent.SubprocessRunHandle(subagent.SubprocessRunHandleParts{
		ID:            session.SessionID(cryptoutil.RandomUUID()),
		Result:        future,
		Signal:        request.Signal,
		OnAbort:       cleanupAbort,
		RequestCancel: requestCancel,
		Teardown:      disposeProcess,
	}), nil
}

// codexRollback reaps the still-private process after an unpublished failure.
func codexRollback(
	cause error,
	stage string,
	signal context.Context,
	runCtx context.Context,
	cleanupAbort func(),
	disposeProcess func() error,
	awaitOutcome func() *subprocess.Outcome,
) error {
	cleanupAbort()
	cancelledBeforeCleanup := runCtx.Err() != nil
	var failure *CodexRunFailure
	facts := CodexFailureFacts{Stage: stage, Category: WireCategoryUnknown}
	if errors.As(cause, &failure) {
		facts.Outcome = failure.Facts.Outcome
	}
	if facts.Outcome == nil {
		facts.Outcome = awaitOutcome()
	}
	startupFailure := &CodexRunFailure{Facts: facts, Cause: cause}
	if disposeErr := disposeProcess(); disposeErr != nil {
		return combine(startupFailure, disposeErr)
	}
	if cancelledBeforeCleanup || isAborted(signal) {
		return newError("subagent-codex: request was aborted before run publication")
	}
	return startupFailure
}

// isAborted reports caller cancellation.
func isAborted(signal context.Context) bool { return signal != nil && signal.Err() != nil }

// newError builds one DSH-shaped plain error.
func newError(message string) error { return errors.New(message) }

// itoa renders one integer.
func itoa(value int) string { return strconv.Itoa(value) }
