// Port of DSH packages/subagent/subagent-dsh-sdk/src/run.ts.
//
// Fresh-process SDK subagent client. Drives one child DeepSeek Harness runtime
// over stdio JSON-RPC through the SDK client and owns cancellation and
// quiescent disposal. It publishes after the child handshake, maps child
// failures to stop reasons, and tears down to quiescence.

package subagentdshsdk

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sdkclient "github.com/zeokeel/zeokeel/packages/sdk/client"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	cryptoutil "github.com/zeokeel/zeokeel/packages/util/crypto"
)

// DefaultDisposeEofGraceMs is the EOF grace for child flush and
// nested-process teardown.
const DefaultDisposeEofGraceMs = 6000

// DefaultDisposeGraceMs is the default POSIX grace between termination tiers.
const DefaultDisposeGraceMs = 3000

// DefaultShutdownTimeoutMs is the default bound on the protocol `shutdown`
// exchange during dispose.
const DefaultShutdownTimeoutMs = 1000

// Failure stages and categories.
const (
	stageInitialize         = "initialize"
	stageSessionRun         = "session-run"
	stageShutdown           = "shutdown"
	categoryConfig          = "configuration"
	categoryProtocol        = "protocol"
	categoryTransport       = "transport"
	categoryChildErr        = "child-error"
	categoryDisposed        = "child-disposed"
	categoryChildUnknown    = "child-unknown"
	categoryMissingTerminal = "missing-terminal"
	categoryUnknown         = "unknown"
)

// SdkFailureFacts are the fixed safe facts of one SDK failure.
type SdkFailureFacts struct {
	// Stage is the lifecycle stage that failed.
	Stage string
	// Category is the failure category.
	Category string
}

// sdkFailureDiagnostic renders DSH's fixed diagnostic line.
func sdkFailureDiagnostic(facts SdkFailureFacts) string {
	return "Subagent failure (provider: DSH SDK; stage: " + facts.Stage + "; category: " + facts.Category + ")"
}

// SdkRunFailure is one fixed-fact SDK failure.
type SdkRunFailure struct {
	// Facts are the provider-owned structured facts.
	Facts SdkFailureFacts
	// Cause is the original failure.
	Cause error
}

// Error implements error.
func (e *SdkRunFailure) Error() string { return "subagent-dsh-sdk: " + sdkFailureDiagnostic(e.Facts) }

// Unwrap exposes the original failure.
func (e *SdkRunFailure) Unwrap() error { return e.Cause }

// SdkConfigurationFailure hides a pre-spawn workspace/configuration failure
// behind fixed safe facts.
func SdkConfigurationFailure(cause error) error {
	return &SdkRunFailure{Facts: SdkFailureFacts{Stage: stageInitialize, Category: categoryConfig}, Cause: cause}
}

// SdkRunSpec is the resolved spawn spec for an SDK runtime child process.
type SdkRunSpec struct {
	// DshBin is an explicit dsh CLI module ("" uses the SDK client's runtime).
	DshBin string
	// Profile is the named child profile.
	Profile string
	// Patches are ordered per-launch profile patch files.
	Patches []string
	// DshHome is the absolute isolated harness home.
	DshHome string
	// Cwd is the absolute initial working directory.
	Cwd string
	// OriginCwd is the parent origin directory.
	OriginCwd string
	// Provider is the child provider route.
	Provider string
	// Model is the child model.
	Model string
	// ReasoningEffort is the adapter-owned reasoning effort.
	ReasoningEffort string
	// MaxTokens is the optional output-token cap.
	MaxTokens *int
	// Env holds extra environment variables for the child process.
	Env map[string]string
	// ShutdownTimeoutMs bounds the protocol `shutdown` exchange.
	ShutdownTimeoutMs float64
	// DisposeEofGraceMs is the child's EOF-driven quiesce window.
	DisposeEofGraceMs float64
	// DisposeGraceMs is the termination confirmation window.
	DisposeGraceMs float64
	// OnError is the host sink for startup, published-run, or shutdown
	// failures.
	OnError func(error, subagent.StopReason)
}

// harnessFactory builds the child runtime client. Package-local tests replace
// it with a fake runtime to drive startup classification.
var harnessFactory = func(options sdkclient.HarnessOptions) (*sdkclient.Harness, error) {
	return sdkclient.NewHarness(options)
}

// SetHarnessFactory replaces the runtime constructor (test seam only).
func SetHarnessFactory(factory func(sdkclient.HarnessOptions) (*sdkclient.Harness, error)) func() {
	previous := harnessFactory
	harnessFactory = factory
	return func() { harnessFactory = previous }
}

// sdkFailure classifies one SDK rejection without reading its message.
func sdkFailure(err error, stage string) *SdkRunFailure {
	facts := SdkFailureFacts{Stage: stage, Category: categoryUnknown}
	if sdkclient.IsTransportClosed(err) {
		facts.Category = categoryTransport
	} else {
		var protocolErr *sdkclient.SdkProtocolError
		var responseErr *protocol.ResponseError
		if errors.As(err, &protocolErr) || errors.As(err, &responseErr) {
			facts.Category = categoryProtocol
		}
	}
	return &SdkRunFailure{Facts: facts, Cause: err}
}

// SdkChildOutcome maps one child terminal reason to its complete shared result
// outcome.
func SdkChildOutcome(reason *session.TurnEndReason) (subagent.StopReason, string) {
	if reason == nil {
		return subagent.StopError, sdkFailureDiagnostic(SdkFailureFacts{Stage: stageSessionRun, Category: categoryMissingTerminal})
	}
	switch reason.Kind {
	case "completed":
		return subagent.StopCompleted, ""
	case "max-tokens":
		return subagent.StopMaxTokens, ""
	case "aborted":
		if reason.Reason != nil && reason.Reason.Kind == "disposed" {
			return subagent.StopAborted, sdkFailureDiagnostic(SdkFailureFacts{Stage: stageSessionRun, Category: categoryDisposed})
		}
		return subagent.StopAborted, ""
	case "blocked":
		return subagent.StopRefusal, ""
	case "error":
		return subagent.StopError, sdkFailureDiagnostic(SdkFailureFacts{Stage: stageSessionRun, Category: categoryChildErr})
	case "interrupted":
		return subagent.StopError, ""
	default:
		return subagent.StopError, sdkFailureDiagnostic(SdkFailureFacts{Stage: stageSessionRun, Category: categoryChildUnknown})
	}
}

// reportFailure reports an original host failure without letting the
// observation sink replace it.
func reportFailure(spec SdkRunSpec, err error) {
	if spec.OnError == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		spec.OnError(err, subagent.StopError)
	}()
}

// sdkStartupFailure maps an SDK-owned failed-start aggregate into safe
// initialize/shutdown lines.
func sdkStartupFailure(spec SdkRunSpec, err error) error {
	var aggregate *aggregateFailures
	if !errors.As(err, &aggregate) || len(aggregate.failures) < 2 {
		reportFailure(spec, err)
		return sdkFailure(err, stageInitialize)
	}
	initializeError := aggregate.failures[0]
	cleanupError := aggregate.failures[1]
	reportFailure(spec, initializeError)
	reportFailure(spec, cleanupError)
	initializeFailure := sdkFailure(initializeError, stageInitialize)
	cleanupFailure := &SdkRunFailure{Facts: SdkFailureFacts{Stage: stageShutdown, Category: categoryUnknown}, Cause: cleanupError}
	return &aggregateFailures{
		failures: []error{initializeFailure, cleanupFailure},
		message:  initializeFailure.Error() + "; " + cleanupFailure.Error(),
	}
}

// aggregateFailures is DSH's `AggregateError` shape.
type aggregateFailures struct {
	failures []error
	message  string
}

// Error implements error.
func (e *aggregateFailures) Error() string { return e.message }

// Unwrap exposes every aggregated failure.
func (e *aggregateFailures) Unwrap() []error { return e.failures }

// environmentList renders the complete child environment: the shared scrub
// first, then this adapter's explicit entries.
func environmentList(extra map[string]string) []string {
	merged := subprocess.ScrubbedParentEnv()
	for name, value := range extra {
		merged[name] = value
	}
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)
	environment := make([]string, 0, len(names))
	for _, name := range names {
		environment = append(environment, name+"="+merged[name])
	}
	return environment
}

// StartSdkRun starts and publishes one SDK runtime child after its initialize
// handshake.
func StartSdkRun(request subagent.StartRequest, spec SdkRunSpec) (*subagent.Run, error) {
	if isAborted(request.Signal) {
		return nil, newError("subagent request was aborted before the SDK child started")
	}
	// The run id lives in the parent namespace; the child runtime's session id
	// is private to the wire.
	id := session.SessionID(cryptoutil.RandomUUID())

	options := sdkclient.HarnessOptions{
		Cwd:       spec.OriginCwd,
		Provider:  spec.Provider,
		Model:     spec.Model,
		MaxTokens: spec.MaxTokens,
	}
	if spec.OriginCwd == "" {
		options.Cwd = spec.Cwd
	}
	if spec.ReasoningEffort != "" {
		options.ReasoningEffort = llm.ReasoningEffortID(spec.ReasoningEffort)
	}
	options.Options = sdkclient.Options{
		DshBin:            spec.DshBin,
		Profile:           spec.Profile,
		Patches:           spec.Patches,
		DshHome:           spec.DshHome,
		ProcessCwd:        spec.Cwd,
		Env:               environmentList(spec.Env),
		ShutdownTimeoutMs: int(spec.ShutdownTimeoutMs),
		DisposeEOFGraceMs: int(spec.DisposeEofGraceMs),
		DisposeGraceMs:    int(spec.DisposeGraceMs),
	}
	harness, err := harnessFactory(options)
	if err != nil {
		reportFailure(spec, err)
		return nil, sdkFailure(err, stageInitialize)
	}

	flagsMu := sync.Mutex{}
	cancelled := false
	signalCancel := make(chan struct{})
	var cancelOnce sync.Once
	requestCancel := func() {
		cancelOnce.Do(func() {
			flagsMu.Lock()
			cancelled = true
			flagsMu.Unlock()
			close(signalCancel)
		})
	}
	isCancelled := func() bool {
		flagsMu.Lock()
		defer flagsMu.Unlock()
		return cancelled
	}
	onAbort := func() { requestCancel() }
	stopAbort := context.AfterFunc(request.Signal, onAbort)
	cleanupAbort := func() { stopAbort() }

	// Establish the child handshake before publishing a handle.
	started := make(chan error, 1)
	go func() { started <- harness.Start() }()
	select {
	case startErr := <-started:
		if startErr != nil {
			cleanupAbort()
			return nil, sdkStartupFailure(spec, startErr)
		}
	case <-signalCancel:
		cleanupAbort()
		// A racing start result must not leak a private child.
		select {
		case startErr := <-started:
			if startErr == nil {
				if closeErr := harness.Close(); closeErr != nil {
					reportFailure(spec, closeErr)
					cleanupFailure := &SdkRunFailure{Facts: SdkFailureFacts{Stage: stageShutdown, Category: categoryUnknown}, Cause: closeErr}
					return nil, &aggregateFailures{failures: []error{cleanupFailure}, message: cleanupFailure.Error()}
				}
			}
		case <-time.After(graceDurationOf(spec.DisposeGraceMs)):
		}
		return nil, newError("subagent request was aborted before the SDK child started")
	}
	if isCancelled() {
		cleanupAbort()
		if closeErr := harness.Close(); closeErr != nil {
			reportFailure(spec, closeErr)
			cleanupFailure := &SdkRunFailure{Facts: SdkFailureFacts{Stage: stageShutdown, Category: categoryUnknown}, Cause: closeErr}
			return nil, &aggregateFailures{failures: []error{cleanupFailure}, message: cleanupFailure.Error()}
		}
		return nil, newError("subagent request was aborted before the SDK child started")
	}

	childSessionID := "session-" + strings.ReplaceAll(cryptoutil.RandomUUID(), "-", "")
	fold := &subagent.AssistantOutputFold{}
	clientOf := harness.Client()
	subscription := clientOf.Subscribe(func(notification sdkclient.Notification) bool {
		if notification.Method != protocol.NotificationSessionEvent {
			return false
		}
		event := decodeSessionEventNotification(notification.Params)
		return event != nil && event.SessionID == childSessionID
	})

	var stateMu sync.Mutex
	var lastEnd *session.TurnEndReason
	drainNotifications := func() {
		for {
			notification, ok := subscription.TryNext()
			if !ok {
				return
			}
			event := decodeSessionEventNotification(notification.Params)
			if event == nil {
				continue
			}
			fold.Push(event.Event)
			if event.Event.Type == session.EventTurnEnd {
				if data, err := session.DecodeData[session.TurnEndData](event.Event); err == nil {
					reason := data.Reason
					stateMu.Lock()
					lastEnd = &reason
					stateMu.Unlock()
				}
			}
		}
	}
	collectOutput := func() []llm.ContentBlock { return fold.Collect() }

	var diagnosticMu sync.Mutex
	var diagnostic string
	setDiagnostic := func(value string) {
		diagnosticMu.Lock()
		diagnostic = value
		diagnosticMu.Unlock()
	}
	teardown := func() error {
		if err := harness.Close(); err != nil {
			reportFailure(spec, err)
			return &SdkRunFailure{Facts: SdkFailureFacts{Stage: stageShutdown, Category: categoryUnknown}, Cause: err}
		}
		return nil
	}

	future := subagent.NewResultFuture()
	go func() {
		result := subagent.SettleRunResult(subagent.RunResultSettlement{
			Attempt: func() (subagent.Result, error) {
				defer subscription.Close()
				runErr := func() error {
					defer drainNotifications()
					if _, err := harness.Session(childSessionID).SetWorkingDirectory(spec.Cwd); err != nil {
						return err
					}
					if isCancelled() {
						return nil
					}
					done := make(chan error, 1)
					go func() {
						blocks := make([]protocol.SdkPromptContentBlock, 0, len(request.Prompt))
						for _, block := range request.Prompt {
							blocks = append(blocks, protocol.NewPromptContentBlock(block))
						}
						if _, err := clientOf.Prompt(childSessionID, blocks, ""); err != nil {
							done <- err
							return
						}
						_, err := clientOf.Request(context.Background(), "session/wait",
							map[string]any{"sessionId": childSessionID}, nil)
						done <- err
					}()
					select {
					case err := <-done:
						return err
					case <-signalCancel:
						return nil
					}
				}()
				if runErr != nil {
					setDiagnostic(sdkFailureDiagnostic(sdkFailure(runErr, stageSessionRun).Facts))
					return subagent.Result{}, runErr
				}
				if isCancelled() {
					return subagent.Result{Output: collectOutput(), StopReason: subagent.StopAborted}, nil
				}
				stateMu.Lock()
				reason := lastEnd
				stateMu.Unlock()
				stopReason, failure := SdkChildOutcome(reason)
				setDiagnostic(failure)
				return subagent.Result{Output: collectOutput(), Diagnostic: failure, StopReason: stopReason}, nil
			},
			CollectOutput:     collectOutput,
			CollectDiagnostic: func() string { return diagnosticOf(&diagnosticMu, &diagnostic) },
			Cancelled:         isCancelled,
			OnError:           spec.OnError,
			Signal:            request.Signal,
			OnAbort:           cleanupAbort,
		})
		future.Resolve(result)
	}()

	// There is no wire-level prompt cancel: dispose settles the result
	// locally, then the bounded shutdown request + dispose ladder tears the
	// child down.
	return subagent.SubprocessRunHandle(subagent.SubprocessRunHandleParts{
		ID:            id,
		Result:        future,
		Signal:        request.Signal,
		OnAbort:       cleanupAbort,
		RequestCancel: requestCancel,
		Teardown:      teardown,
	}), nil
}

// diagnosticOf reads the current diagnostic under its lock.
func diagnosticOf(mu *sync.Mutex, value *string) string {
	mu.Lock()
	defer mu.Unlock()
	return *value
}

// decodeSessionEventNotification reads one `session.event` payload.
func decodeSessionEventNotification(raw json.RawMessage) *protocol.SessionEventNotification {
	var notification protocol.SessionEventNotification
	if json.Unmarshal(raw, &notification) != nil {
		return nil
	}
	return &notification
}

// graceDurationOf converts a millisecond grace to a Go duration.
func graceDurationOf(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// isAborted reports caller cancellation.
func isAborted(signal context.Context) bool { return signal != nil && signal.Err() != nil }

// newError builds one DSH-shaped plain error.
func newError(message string) error { return errors.New(message) }
