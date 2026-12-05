// Port of DSH packages/subagent/subagent-acp/src/run.ts.
//
// Fresh-process ACP subagent client. Drives one child session and owns
// cancellation and quiescent disposal.

package subagentacp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	cryptoutil "github.com/zeokeel/zeokeel/packages/util/crypto"
)

// PermissionPolicy is the fixed response to child permission requests.
type PermissionPolicy string

// Permission policies.
const (
	// PermissionAllow approves via the first `allow_once`/`allow_always`
	// option.
	PermissionAllow PermissionPolicy = "allow"
	// PermissionReject declines every prompt.
	PermissionReject PermissionPolicy = "reject"
)

// DefaultDisposeEofGraceMs is the EOF grace for child flush and
// nested-process teardown.
const DefaultDisposeEofGraceMs = 6000

// DefaultDisposeGraceMs is the default POSIX grace between SIGTERM and
// SIGKILL on dispose.
const DefaultDisposeGraceMs = 3000

// ACP protocol version this client speaks (`PROTOCOL_VERSION`).
const ProtocolVersion = 1

// ACP method names.
const (
	methodInitialize     = "initialize"
	methodSessionNew     = "session/new"
	methodSessionPrompt  = "session/prompt"
	methodSessionCancel  = "session/cancel"
	methodSessionUpdate  = "session/update"
	methodRequestPermit  = "session/request_permission"
	stageInitialize      = "initialize"
	stageNewSession      = "new-session"
	stagePrompt          = "prompt"
	stageProcess         = "process"
	stageTeardown        = "teardown"
	categoryProtocol     = "protocol"
	categoryConfig       = "configuration"
	categoryTransport    = "transport"
	categoryProcessStart = "process-start"
	categoryProcessExit  = "process-exit"
	categoryRemoteLimit  = "remote-limit"
	categoryUnknown      = "unknown"
)

// acpToolKinds is the closed ACP tool-kind vocabulary.
var acpToolKinds = map[string]bool{
	"read": true, "edit": true, "delete": true, "move": true, "search": true,
	"execute": true, "think": true, "fetch": true, "switch_mode": true, "other": true,
}

// AcpFailureFacts are the fixed safe facts of one run failure.
type AcpFailureFacts struct {
	// Stage is the lifecycle stage that failed.
	Stage string
	// Category is the failure category.
	Category string
	// StopReason is the child's terminal reason, when it reported one.
	StopReason string
	// Outcome is the observed process outcome, when known.
	Outcome *subprocess.Outcome
}

// acpFailureDiagnostic renders DSH's fixed diagnostic line.
func acpFailureDiagnostic(facts AcpFailureFacts) string {
	fields := []string{"provider: ACP", "stage: " + facts.Stage, "category: " + facts.Category}
	if facts.StopReason != "" {
		fields = append(fields, "stop reason: "+facts.StopReason)
	}
	if facts.Outcome != nil {
		if facts.Outcome.ExitCode != nil {
			fields = append(fields, "exit code: "+strconv.Itoa(*facts.Outcome.ExitCode))
		}
		if facts.Outcome.Signal != "" {
			fields = append(fields, "signal: "+facts.Outcome.Signal)
		}
	}
	return "Subagent failure (" + strings.Join(fields, "; ") + ")"
}

// acpPermissionDecision is one recorded unattended permission answer.
type acpPermissionDecision struct {
	policy   PermissionPolicy
	request  string
	decision string
}

// acpPermissionDiagnostic renders one fixed permission fact.
func acpPermissionDiagnostic(permission acpPermissionDecision) string {
	return "ACP unattended decision (policy: " + string(permission.policy) +
		"; request: " + permission.request + "; decision: " + permission.decision + ")"
}

// acpDiagnosticText puts the operation failure first, followed by the latest
// permission decision.
func acpDiagnosticText(facts AcpFailureFacts, permission *acpPermissionDecision) string {
	failure := acpFailureDiagnostic(facts)
	if permission == nil {
		return failure
	}
	return failure + "\n" + acpPermissionDiagnostic(*permission)
}

// AcpRunFailure is one fixed-fact ACP failure.
type AcpRunFailure struct {
	// Facts are the provider-owned structured facts.
	Facts AcpFailureFacts
	// Cause is the original failure.
	Cause error
}

// Error implements error.
func (e *AcpRunFailure) Error() string { return "subagent-acp: " + acpFailureDiagnostic(e.Facts) }

// Unwrap exposes the original failure.
func (e *AcpRunFailure) Unwrap() error { return e.Cause }

// AcpConfigurationFailure hides a pre-spawn workspace/configuration failure
// behind fixed safe facts.
func AcpConfigurationFailure(cause error) error {
	return &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageInitialize, Category: categoryConfig}, Cause: cause}
}

// AcpRunSpec is the resolved spawn spec for an ACP child process.
type AcpRunSpec struct {
	// Command is the executable to spawn.
	Command string
	// Args are passed to Command.
	Args []string
	// Cwd is the absolute working directory for the child and its session.
	Cwd string
	// Permission is how to auto-answer permission prompts.
	Permission PermissionPolicy
	// Env holds extra environment variables for the child.
	Env map[string]string
	// DisposeEofGraceMs is the child's EOF-driven quiesce window.
	DisposeEofGraceMs float64
	// DisposeGraceMs is the process-observation and termination grace.
	DisposeGraceMs float64
	// Spawn is the shared subprocess service spawn operation.
	Spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)
	// OnError is the host sink for startup, published-run, or teardown
	// failures.
	OnError func(error, subagent.StopReason)
}

// permissionRequestKind keeps only the closed ACP tool-kind vocabulary.
func permissionRequestKind(kind any) string {
	if text, ok := kind.(string); ok && acpToolKinds[text] {
		return text
	}
	return "unknown"
}

// rangeExitsWithin observes the managed range until it is empty or ms elapses.
func rangeExitsWithin(child subprocess.Handle, ms float64) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), graceDurationOf(ms))
	defer cancel()
	return child.WaitForExit(ctx)
}

// graceDurationOf converts a millisecond grace to a Go duration.
func graceDurationOf(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// DisposeAcpChild is the cooperative teardown ladder over the seam's public
// verbs: stdin EOF, then the terminate escalation and its whole-range exit
// proof.
func DisposeAcpChild(child subprocess.Handle, eofGraceMs float64) error {
	var failures []error
	if stdin := child.Stdin(); stdin != nil {
		_ = stdin.Close()
	}
	exited, err := rangeExitsWithin(child, eofGraceMs)
	if err != nil {
		failures = append(failures, err)
	}
	if exited {
		if len(failures) > 0 {
			return failures[0]
		}
		return nil
	}
	child.Terminate()
	if _, err := child.WaitForExit(nil); err != nil {
		failures = append(failures, err)
	}
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0]
	default:
		return &acpAggregateError{failures: failures, message: "ACP subprocess teardown failed"}
	}
}

// acpAggregateError is DSH's `AggregateError` shape.
type acpAggregateError struct {
	failures []error
	message  string
}

// Error implements error.
func (e *acpAggregateError) Error() string { return e.message }

// Unwrap exposes every aggregated failure.
func (e *acpAggregateError) Unwrap() []error { return e.failures }

// AcpStopReason maps an ACP terminal reason to a harness stop reason.
// `max_turn_requests` and any unknown variant map to `error`, so an unclean
// stop is never reported as `completed`.
func AcpStopReason(reason string) subagent.StopReason {
	switch reason {
	case "end_turn":
		return subagent.StopCompleted
	case "max_tokens":
		return subagent.StopMaxTokens
	case "refusal":
		return subagent.StopRefusal
	case "cancelled":
		return subagent.StopAborted
	default:
		return subagent.StopError
	}
}

// AcpContentText collects the text of an ACP content block.
func AcpContentText(content map[string]any) string {
	if kind, _ := content["type"].(string); kind == "text" {
		text, _ := content["text"].(string)
		return text
	}
	return ""
}

// ToAcpPrompt translates harness prompt blocks into ACP prompt blocks (text
// only).
func ToAcpPrompt(prompt []llm.ContentBlock) []map[string]any {
	blocks := make([]map[string]any, 0, len(prompt))
	for _, block := range prompt {
		if block.Type == llm.BlockText {
			blocks = append(blocks, map[string]any{"type": "text", "text": block.Text})
		}
	}
	return blocks
}

// reportFailure reports an original host failure without letting the
// observation sink replace it.
func reportFailure(spec AcpRunSpec, err error) {
	if spec.OnError == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		spec.OnError(err, subagent.StopError)
	}()
}

// startupFailure classifies an unpublished failure from the active protocol
// operation and observed process facts.
func startupFailure(err error, stage string, outcome *subprocess.Outcome) *AcpRunFailure {
	facts := AcpFailureFacts{Stage: stage, Category: categoryTransport}
	if outcome != nil {
		facts = AcpFailureFacts{Stage: stage, Category: categoryProcessExit, Outcome: outcome}
	}
	return &AcpRunFailure{Facts: facts, Cause: err}
}

// terminalFailure maps one remote terminal reason to the safe failure line it
// needs.
func terminalFailure(reason string, permission *acpPermissionDecision) string {
	switch reason {
	case "end_turn":
		return ""
	case "max_turn_requests":
		return acpDiagnosticText(AcpFailureFacts{Stage: stagePrompt, Category: categoryRemoteLimit, StopReason: "max_turn_requests"}, permission)
	case "max_tokens", "refusal", "cancelled":
		if permission == nil {
			return ""
		}
		return acpPermissionDiagnostic(*permission)
	default:
		return acpDiagnosticText(AcpFailureFacts{Stage: stagePrompt, Category: categoryUnknown, StopReason: "unknown"}, permission)
	}
}

// StartAcpRun starts and publishes one ACP child after initialization and
// session creation.
func StartAcpRun(request subagent.StartRequest, spec AcpRunSpec) (*subagent.Run, error) {
	if isAborted(request.Signal) {
		return nil, newError("subagent request was aborted before the ACP child started")
	}
	// ACP session ids are unique only within the child server; the lifecycle
	// id is minted in the parent namespace.
	id := session.SessionID(cryptoutil.RandomUUID())

	if spec.Spawn == nil {
		return nil, &AcpRunFailure{
			Facts: AcpFailureFacts{Stage: stageProcess, Category: categoryProcessStart},
			Cause: newError("subagent-acp: the subprocess service is unavailable"),
		}
	}
	child, err := spec.Spawn(subprocess.SpawnSpec{
		Argv: append([]string{spec.Command}, spec.Args...),
		Cwd:  spec.Cwd,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Inherit(),
		},
		GraceMs: spec.DisposeGraceMs,
		Env:     envOverlayOf(spec.Env),
	})
	if err != nil {
		reportFailure(spec, err)
		return nil, &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageProcess, Category: categoryProcessStart}, Cause: err}
	}
	stdin, stdout := child.Stdin(), child.Stdout()
	if stdin == nil || stdout == nil {
		return nil, newError("subagent-acp: subprocess implementation dropped a piped protocol stream")
	}

	var processMu sync.Mutex
	var processOutcome *subprocess.Outcome
	var processFailure error
	processWatcherDone := make(chan struct{})
	go func() {
		outcome, doneErr := child.Done()
		processMu.Lock()
		if doneErr == nil {
			recorded := outcome
			processOutcome = &recorded
		} else {
			processFailure = doneErr
		}
		processMu.Unlock()
		close(processWatcherDone)
	}()
	// A rejected direct result surfaces into the startup race; a clean exit
	// never wins it.
	processFailureOf := func() error {
		processMu.Lock()
		defer processMu.Unlock()
		return processFailure
	}
	observedOutcome := func() *subprocess.Outcome {
		processMu.Lock()
		defer processMu.Unlock()
		return processOutcome
	}

	// Never wait longer than the configured grace for structured exit facts.
	observeProcessOutcome := func(ctx context.Context) *subprocess.Outcome {
		if outcome := observedOutcome(); outcome != nil {
			return outcome
		}
		select {
		case <-processWatcherDone:
		case <-time.After(graceDurationOf(spec.DisposeGraceMs)):
		case <-doneChannel(ctx):
		}
		return observedOutcome()
	}

	var disposeMu sync.Mutex
	var processDisposal error
	var disposed bool
	disposeProcess := func() error {
		disposeMu.Lock()
		if disposed {
			defer disposeMu.Unlock()
			return processDisposal
		}
		disposed = true
		disposeMu.Unlock()
		err := DisposeAcpChild(child, spec.DisposeEofGraceMs)
		disposeMu.Lock()
		processDisposal = err
		disposeMu.Unlock()
		return err
	}

	transport := protocol.NewLineTransport(stdout, stdin)
	fold := &subagent.AssistantOutputFold{}
	var flagsMu sync.Mutex
	flags := struct {
		cancelled bool
	}{}
	var latestPermission *acpPermissionDecision
	var sessionID string
	isCancelled := func() bool {
		flagsMu.Lock()
		defer flagsMu.Unlock()
		return flags.cancelled
	}

	transport.OnNotification(func(method string, raw json.RawMessage) {
		if method != methodSessionUpdate {
			return
		}
		params := decodeParams(raw)
		update, ok := params["update"].(map[string]any)
		if !ok {
			return
		}
		if kind, _ := update["sessionUpdate"].(string); kind == "agent_message_chunk" {
			if content, ok := update["content"].(map[string]any); ok {
				fold.PushText(AcpContentText(content))
			}
		}
	})
	transport.OnRequest(func(method string, raw json.RawMessage) (any, error) {
		if method != methodRequestPermit {
			return nil, newError("subagent-acp: unsupported ACP client request " + strconv.Quote(method))
		}
		params := decodeParams(raw)
		if spec.Permission == PermissionAllow {
			options, _ := params["options"].([]any)
			for _, option := range options {
				entry, ok := option.(map[string]any)
				if !ok {
					continue
				}
				kind, _ := entry["kind"].(string)
				if kind == "allow_once" || kind == "allow_always" {
					optionID, _ := entry["optionId"].(string)
					decision := acpPermissionDecision{policy: PermissionAllow, request: permissionRequestKind(toolCallKind(params)), decision: "allowed"}
					flagsMu.Lock()
					latestPermission = &decision
					flagsMu.Unlock()
					return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}, nil
				}
			}
		}
		decision := acpPermissionDecision{policy: spec.Permission, request: permissionRequestKind(toolCallKind(params)), decision: "denied"}
		flagsMu.Lock()
		latestPermission = &decision
		flagsMu.Unlock()
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	})
	transport.Start()

	runCtx, runCancel := context.WithCancelCause(context.Background())
	signalCancel := make(chan struct{})
	var cancelOnce sync.Once
	requestCancel := func() {
		cancelOnce.Do(func() {
			flagsMu.Lock()
			flags.cancelled = true
			session := sessionID
			flagsMu.Unlock()
			close(signalCancel)
			runCancel(newError("subagent cancelled while the ACP prompt was running"))
			if session != "" {
				// Best-effort ACP cancel; process teardown remains
				// authoritative.
				transport.Notify(methodSessionCancel, map[string]any{"sessionId": session})
			}
		})
	}
	onAbort := func() { requestCancel() }
	stopAbort := context.AfterFunc(request.Signal, onAbort)
	cleanupAbort := func() { stopAbort() }

	collectOutput := func() []llm.ContentBlock { return fold.Collect() }

	// Establish the remote session before publishing a handle.
	startupStage := stageInitialize
	startupErr := func() error {
		select {
		case <-signalCancel:
			return newError("subagent cancelled before the ACP session started")
		default:
		}
		initializeRaw, err := transport.Request(runCtx, methodInitialize, map[string]any{
			"protocolVersion":    ProtocolVersion,
			"clientCapabilities": map[string]any{},
		})
		if err != nil {
			return err
		}
		if invalid := validateInitializeResponse(initializeRaw); invalid != nil {
			return invalid
		}
		startupStage = stageNewSession
		raw, err := transport.Request(runCtx, methodSessionNew, map[string]any{
			"cwd": spec.Cwd, "mcpServers": []any{},
		})
		if err != nil {
			return err
		}
		var response map[string]any
		if json.Unmarshal(raw, &response) != nil {
			return &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageNewSession, Category: categoryProtocol},
				Cause: newError("subagent-acp: ACP child returned an invalid session/new response")}
		}
		returned, ok := response["sessionId"].(string)
		if !ok || returned == "" {
			return &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageNewSession, Category: categoryProtocol},
				Cause: newError("ACP child published without a session id")}
		}
		flagsMu.Lock()
		sessionID = returned
		cancelled := flags.cancelled
		flagsMu.Unlock()
		if cancelled {
			return newError("subagent cancelled before the ACP session started")
		}
		return nil
	}()
	if startupErr != nil {
		cleanupAbort()
		cancelledBeforeCleanup := isCancelled()
		observed := (*subprocess.Outcome)(nil)
		var failure *AcpRunFailure
		isRunFailure := errors.As(startupErr, &failure)
		if !cancelledBeforeCleanup && !isRunFailure {
			observed = observeProcessOutcome(request.Signal)
		}
		var startup *AcpRunFailure
		if !cancelledBeforeCleanup {
			if isRunFailure {
				startup = failure
			} else {
				startup = startupFailure(startupErr, startupStage, observed)
			}
			if cause := causeOf(startupErr); cause != nil {
				reportFailure(spec, cause)
			} else {
				reportFailure(spec, startupErr)
			}
		}
		if cleanupErr := disposeProcess(); cleanupErr != nil {
			reportFailure(spec, cleanupErr)
			cleanupFailure := &AcpRunFailure{Facts: AcpFailureFacts{
				Stage: stageTeardown, Category: categoryUnknown,
				Outcome: observed,
			}, Cause: cleanupErr}
			if canceledBefore := cancelledBeforeCleanup; canceledBefore {
				return nil, &acpAggregateError{failures: []error{cleanupFailure}, message: cleanupFailure.Error()}
			}
			return nil, &acpAggregateError{
				failures: []error{startup, cleanupFailure},
				message:  startup.Error() + "; " + cleanupFailure.Error(),
			}
		}
		if cancelledBeforeCleanup {
			return nil, newError("subagent request was aborted before the ACP child started")
		}
		return nil, startup
	}
	flagsMu.Lock()
	remoteSessionID := sessionID
	flagsMu.Unlock()

	var diagnosticMu sync.Mutex
	var diagnostic string
	setDiagnostic := func(value string) {
		diagnosticMu.Lock()
		diagnostic = value
		diagnosticMu.Unlock()
	}
	collectDiagnostic := func() string {
		diagnosticMu.Lock()
		defer diagnosticMu.Unlock()
		return diagnostic
	}

	future := subagent.NewResultFuture()
	go func() {
		result := subagent.SettleRunResult(subagent.RunResultSettlement{
			Attempt: func() (subagent.Result, error) {
				raw, promptErr := transport.Request(runCtx, methodSessionPrompt, map[string]any{
					"sessionId": remoteSessionID,
					"prompt":    toAcpPromptOf(request.Prompt),
				})
				if promptErr != nil {
					if !isCancelled() {
						outcome := observeProcessOutcome(request.Signal)
						facts := AcpFailureFacts{Stage: stagePrompt, Category: categoryTransport}
						if outcome != nil {
							facts = AcpFailureFacts{Stage: stageProcess, Category: categoryProcessExit, Outcome: outcome}
						}
						flagsMu.Lock()
						permission := latestPermission
						flagsMu.Unlock()
						setDiagnostic(acpDiagnosticText(facts, permission))
					}
					if failure := processFailureOf(); failure != nil {
						return subagent.Result{}, failure
					}
					return subagent.Result{}, promptErr
				}
				var response map[string]any
				if json.Unmarshal(raw, &response) != nil {
					setDiagnostic(acpDiagnosticText(AcpFailureFacts{Stage: stagePrompt, Category: categoryProtocol}, nil))
					return subagent.Result{}, &AcpRunFailure{
						Facts: AcpFailureFacts{Stage: stagePrompt, Category: categoryProtocol},
						Cause: newError("subagent-acp: ACP child returned an invalid session/prompt response"),
					}
				}
				reason, _ := response["stopReason"].(string)
				stopReason := AcpStopReason(reason)
				flagsMu.Lock()
				permission := latestPermission
				flagsMu.Unlock()
				diagnostic := terminalFailure(reason, permission)
				setDiagnostic(diagnostic)
				return subagent.Result{Output: collectOutput(), Diagnostic: diagnostic, StopReason: stopReason}, nil
			},
			CollectOutput:     collectOutput,
			CollectDiagnostic: collectDiagnostic,
			Cancelled:         isCancelled,
			OnError:           spec.OnError,
			Signal:            request.Signal,
			OnAbort:           cleanupAbort,
		})
		future.Resolve(result)
	}()

	return subagent.SubprocessRunHandle(subagent.SubprocessRunHandleParts{
		ID:            id,
		Result:        future,
		Signal:        request.Signal,
		OnAbort:       cleanupAbort,
		RequestCancel: requestCancel,
		Teardown: func() error {
			// ACP normally quiesces from stdin EOF, including the final flush.
			if err := disposeProcess(); err != nil {
				reportFailure(spec, err)
				return &AcpRunFailure{Facts: AcpFailureFacts{
					Stage: stageTeardown, Category: categoryUnknown, Outcome: observedOutcome(),
				}, Cause: err}
			}
			return nil
		},
	}), nil
}

// validateInitializeResponse validates the initialize result shape.
func validateInitializeResponse(raw json.RawMessage) error {
	var response map[string]any
	if json.Unmarshal(raw, &response) != nil {
		return &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageInitialize, Category: categoryProtocol},
			Cause: newError("subagent-acp: ACP child returned an invalid initialize response")}
	}
	if _, ok := response["protocolVersion"]; !ok {
		return &AcpRunFailure{Facts: AcpFailureFacts{Stage: stageInitialize, Category: categoryProtocol},
			Cause: newError("subagent-acp: ACP child returned an invalid initialize response")}
	}
	return nil
}

// decodeParams normalizes JSON-RPC params to an object.
func decodeParams(raw json.RawMessage) map[string]any {
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return map[string]any{}
	}
	return value
}

// toolCallKind reads `params.toolCall.kind`.
func toolCallKind(params map[string]any) any {
	toolCall, ok := params["toolCall"].(map[string]any)
	if !ok {
		return nil
	}
	return toolCall["kind"]
}

// toAcpPromptOf is ToAcpPrompt over one harness prompt.
func toAcpPromptOf(prompt []llm.ContentBlock) []map[string]any { return ToAcpPrompt(prompt) }

// causeOf unwraps one ACP failure's original cause.
func causeOf(err error) error {
	var failure *AcpRunFailure
	if errors.As(err, &failure) && failure.Cause != nil {
		return failure.Cause
	}
	return err
}

// isAborted reports caller cancellation.
func isAborted(signal context.Context) bool { return signal != nil && signal.Err() != nil }

// doneChannel is a nil-safe cancellation channel.
func doneChannel(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

// envOverlayOf renders explicit environment entries as the seam's overlay.
func envOverlayOf(entries map[string]string) map[string]*string {
	if len(entries) == 0 {
		return nil
	}
	overlay := make(map[string]*string, len(entries))
	for name, value := range entries {
		overlay[name] = subprocess.Str(value)
	}
	return overlay
}

// newError builds one DSH-shaped plain error.
func newError(message string) error { return errors.New(message) }
