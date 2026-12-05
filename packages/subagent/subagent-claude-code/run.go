// Port of DSH packages/subagent/subagent-claude-code/src/run.ts.
//
// One-shot Claude Code lifecycle: invoke the Claude Code CLI, place its process
// under the shared subprocess owner, map only strict success to completion, and
// dispose to whole-range quiescence.
//
// Deviation (recorded in PARITY.md): DSH calls the official
// `@anthropic-ai/claude-agent-sdk` `query()`, which spawns the CLI and speaks
// its stream-json control protocol. A Go host has no Node SDK, so this file
// speaks that same protocol directly: one stream-json user message in, typed
// messages out, control requests answered with the SDK's unattended answers.

package subagentclaudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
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

// PermissionMode is a profile-selectable non-interactive Claude Code mode.
type PermissionMode string

// Claude Code permission modes that cannot wait for a human response.
const (
	// PermissionDontAsk declines every interactive prompt.
	PermissionDontAsk PermissionMode = "dontAsk"
	// PermissionAcceptEdits accepts edits.
	PermissionAcceptEdits PermissionMode = "acceptEdits"
	// PermissionAuto uses the native classifier.
	PermissionAuto PermissionMode = "auto"
	// PermissionPlan returns a plan without approving execution.
	PermissionPlan PermissionMode = "plan"
	// PermissionBypass skips permission checks.
	PermissionBypass PermissionMode = "bypassPermissions"
)

// ClaudeCodePermissionModes are the profile-selectable modes.
var ClaudeCodePermissionModes = []PermissionMode{
	PermissionDontAsk, PermissionAcceptEdits, PermissionAuto, PermissionPlan, PermissionBypass,
}

// DefaultPermissionMode is the safe default for unattended runs.
const DefaultPermissionMode = PermissionDontAsk

// supportedUnattendedDialogKinds is the one dialog kind the adapter accepts.
var supportedUnattendedDialogKinds = []string{"refusal_fallback_prompt"}

// Failure stages and categories.
const (
	stageQueryStart = "query-start"
	stageQueryRun   = "query-run"
	stageProcess    = "process"
	stageTeardown   = "teardown"
	catLimit        = "limit"
	catProductError = "product-error"
	catInvalid      = "invalid-result"
	catProcess      = "process"
	catUnknown      = "unknown"
)

// ClaudeCodeFailureFacts are the fixed safe facts of one run failure.
type ClaudeCodeFailureFacts struct {
	// Stage is the lifecycle stage that failed.
	Stage string
	// Category is the failure category.
	Category string
	// Outcome is the observed process outcome, when known.
	Outcome *subprocess.Outcome
}

// claudeCodeFailureDiagnostic renders DSH's fixed diagnostic line.
func claudeCodeFailureDiagnostic(facts ClaudeCodeFailureFacts) string {
	fields := []string{"product: Claude Code", "stage: " + facts.Stage, "category: " + facts.Category}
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

// ClaudeCodeFailure is one fixed-fact run failure.
type ClaudeCodeFailure struct {
	// Facts are the provider-owned structured facts.
	Facts ClaudeCodeFailureFacts
	// Cause is the original failure.
	Cause error
}

// Error implements error.
func (e *ClaudeCodeFailure) Error() string {
	return "subagent-claude-code: " + claudeCodeFailureDiagnostic(e.Facts)
}

// Unwrap exposes the original failure.
func (e *ClaudeCodeFailure) Unwrap() error { return e.Cause }

// ClaudeCodeStartupFailure hides an unpublished product startup failure behind
// fixed safe facts.
func ClaudeCodeStartupFailure(cause error) error {
	return &ClaudeCodeFailure{Facts: ClaudeCodeFailureFacts{Stage: stageQueryStart, Category: catUnknown}, Cause: cause}
}

// schedulerFailureCategory maps an SDK result subtype to its category.
func schedulerFailureCategory(subtype string) string {
	switch subtype {
	case "error_max_turns", "error_max_budget_usd", "error_max_structured_output_retries":
		return catLimit
	case "error_during_execution":
		return catProductError
	default:
		return catUnknown
	}
}

// unattendedDiagnostic renders one fixed unattended-decision fact.
func unattendedDiagnostic(mode PermissionMode, request, decision, reason string) string {
	return "Claude Code unattended decision (mode: " + string(mode) + "; request: " + request +
		"; decision: " + decision + "): " + reason
}

// ClaudeCodeRunSpec is the fully resolved input for one CLI run.
type ClaudeCodeRunSpec struct {
	// Cwd is the selected child working directory.
	Cwd string
	// Model is the profile-selected native model (used when HasModel).
	Model string
	// HasModel reports whether Model was configured.
	HasModel bool
	// PermissionMode is the profile-selected native mode.
	PermissionMode PermissionMode
	// Env holds explicit deployment/test environment entries.
	Env map[string]string
	// DisposeGraceMs is the subprocess termination grace.
	DisposeGraceMs float64
	// Spawn is the shared subprocess service spawn operation.
	Spawn func(subprocess.SpawnSpec) (subprocess.Handle, error)
	// OnError is the host diagnostic sink for a product failure kept outside
	// model-visible text.
	OnError func(error, subagent.StopReason)
}

// ClaudeCodeArgv resolves the fixed CLI command for one run.
//
// DSH lets the SDK resolve its packaged CLI executable; the Go host resolves
// the user's own `claude` CLI from PATH (the same rule DSH applies to every
// other external product CLI) and never downloads or ships one. Tests replace
// this variable with a fake CLI.
var ClaudeCodeArgv = func(spec ClaudeCodeRunSpec) ([]string, error) {
	path, err := exec.LookPath("claude")
	if err != nil {
		return nil, newError("subagent-claude-code: the Claude Code CLI is not available on PATH")
	}
	args := []string{
		"--print",
		"--verbose",
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--permission-mode", string(spec.PermissionMode),
	}
	if spec.HasModel {
		args = append(args, "--model", spec.Model)
	}
	disallowed := []string{"AskUserQuestion"}
	if spec.PermissionMode == PermissionPlan {
		disallowed = append(disallowed, "ExitPlanMode")
	}
	args = append(args, "--disallowed-tools", strings.Join(disallowed, ","))
	if spec.PermissionMode == PermissionBypass {
		args = append(args, "--dangerously-skip-permissions")
	}
	return append([]string{path}, args...), nil
}

// TextTask validates and preserves the one-shot task before crossing the CLI
// boundary.
func TextTask(prompt []llm.ContentBlock) (string, error) {
	if len(prompt) == 0 {
		return "", newError("subagent-claude-code: the one-shot task must contain only text blocks")
	}
	var builder strings.Builder
	for _, block := range prompt {
		if block.Type != llm.BlockText {
			return "", newError("subagent-claude-code: the one-shot task must contain only text blocks")
		}
		builder.WriteString(block.Text)
	}
	text := builder.String()
	if len(strings.TrimFunc(text, isTrimRune)) == 0 {
		return "", newError("subagent-claude-code: the one-shot task must not be empty")
	}
	return text, nil
}

// isTrimRune reports ECMAScript whitespace and line terminators.
func isTrimRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// ClaudeResultMessage is one `type: "result"` stream message.
type ClaudeResultMessage struct {
	// Subtype is the SDK result subtype (`success` or an error subtype).
	Subtype string `json:"subtype"`
	// IsError reports a failed run.
	IsError bool `json:"is_error"`
	// Result is the final answer text.
	Result string `json:"result"`
	// Errors is the human-readable detail of an error result.
	Errors []string `json:"errors"`
}

// SuccessfulResult derives the only result that can complete a shared run.
func SuccessfulResult(message ClaudeResultMessage) (string, error) {
	if message.Subtype != "success" {
		category := schedulerFailureCategory(message.Subtype)
		var cause error
		if category != catUnknown {
			detail := strings.Join(message.Errors, "; ")
			if detail != "" {
				cause = newError(detail)
			}
		}
		return "", &ClaudeCodeFailure{Facts: ClaudeCodeFailureFacts{Stage: stageQueryRun, Category: category}, Cause: cause}
	}
	if message.IsError || len(strings.TrimFunc(message.Result, isTrimRune)) == 0 {
		return "", &ClaudeCodeFailure{Facts: ClaudeCodeFailureFacts{Stage: stageQueryRun, Category: catInvalid}}
	}
	return message.Result, nil
}

// ClaudeStream is one CLI stream-json connection.
type ClaudeStream struct {
	reader io.Reader
	writer io.WriteCloser
	mode   PermissionMode

	writeMu sync.Mutex
	mu      sync.Mutex
	closed  bool
	// diagnostic is the latest safe unattended permission fact.
	diagnostic    string
	hasDiagnostic bool
	// nextControlID mints control request ids.
	nextControlID int
}

// NewClaudeStream builds the protocol connection over the child's streams.
func NewClaudeStream(reader io.Reader, writer io.WriteCloser, mode PermissionMode) *ClaudeStream {
	return &ClaudeStream{reader: reader, writer: writer, mode: mode}
}

// SendUserMessage writes the one-shot task as one stream-json user message.
func (s *ClaudeStream) SendUserMessage(text string) error {
	frame := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
	return s.writeFrame(frame)
}

// initialize sends the control handshake the SDK performs before prompting.
// The response is advisory: a CLI that answers is accepted, and one that does
// not is still driven (the prompt itself remains the authoritative operation).
func (s *ClaudeStream) initialize() {
	s.writeControlRequest("initialize", map[string]any{"hooks": map[string]any{}})
}

// Interrupt asks the CLI to stop the current turn (best effort).
func (s *ClaudeStream) Interrupt() {
	s.writeControlRequest("interrupt", map[string]any{})
}

// Diagnostic returns the latest safe unattended permission fact.
func (s *ClaudeStream) Diagnostic() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.diagnostic, s.hasDiagnostic
}

// Close detaches the connection. Idempotent.
func (s *ClaudeStream) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// writeControlRequest sends one control request frame.
func (s *ClaudeStream) writeControlRequest(subtype string, request map[string]any) {
	s.mu.Lock()
	s.nextControlID++
	id := "dsh-control-" + strconv.Itoa(s.nextControlID)
	s.mu.Unlock()
	payload := map[string]any{"subtype": subtype}
	for key, value := range request {
		payload[key] = value
	}
	_ = s.writeFrame(map[string]any{
		"type":       "control_request",
		"request_id": id,
		"request":    payload,
	})
}

// writeFrame writes one newline-delimited JSON frame.
func (s *ClaudeStream) writeFrame(frame map[string]any) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return newError("subagent-claude-code: the Claude Code protocol stream is closed")
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writer.Write(append(payload, '\n')); err != nil {
		return err
	}
	return nil
}

// ConsumeClaudeQuery consumes the complete CLI stream and requires one strict
// success plus normal stream completion.
func (s *ClaudeStream) ConsumeClaudeQuery(onPermissionDenied func(), onResult func()) (subagent.Result, error) {
	scanner := bufio.NewScanner(s.reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var answer string
	haveAnswer := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			return subagent.Result{}, newError("subagent-claude-code: the Claude Code CLI emitted an invalid frame")
		}
		kind, _ := frame["type"].(string)
		switch kind {
		case "control_request":
			s.answerControlRequest(frame)
		case "control_response", "control_cancel_request":
			// Advisory answers to our own control requests.
		case "system":
			if subtype, _ := frame["subtype"].(string); subtype == "permission_denied" {
				if onPermissionDenied != nil {
					onPermissionDenied()
				}
			}
		case "result":
			if onResult != nil {
				onResult()
			}
			message := ClaudeResultMessage{}
			raw, err := json.Marshal(frame)
			if err != nil {
				return subagent.Result{}, err
			}
			if err := json.Unmarshal(raw, &message); err != nil {
				return subagent.Result{}, newError("subagent-claude-code: the Claude Code CLI emitted an invalid result")
			}
			text, err := SuccessfulResult(message)
			if err != nil {
				return subagent.Result{}, err
			}
			answer, haveAnswer = text, true
			// The terminal result ends the turn: the CLI keeps running until
			// disposal, so the stream must not wait for its exit.
			return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock(answer)}, StopReason: subagent.StopCompleted}, nil
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		// A closed pipe is the normal end of the stream.
		if !strings.Contains(err.Error(), "file already closed") && !strings.Contains(err.Error(), "closed pipe") {
			return subagent.Result{}, err
		}
	}
	if !haveAnswer {
		return subagent.Result{}, &ClaudeCodeFailure{Facts: ClaudeCodeFailureFacts{Stage: stageQueryRun, Category: catInvalid}}
	}
	return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock(answer)}, StopReason: subagent.StopCompleted}, nil
}

// answerControlRequest answers one CLI control request with the adapter's
// unattended decision.
func (s *ClaudeStream) answerControlRequest(frame map[string]any) {
	requestID, _ := frame["request_id"].(string)
	request, _ := frame["request"].(map[string]any)
	subtype, _ := request["subtype"].(string)
	var response map[string]any
	switch subtype {
	case "can_use_tool":
		s.setDiagnostic(unattendedDiagnostic(s.mode, "tool permission", "denied",
			"the provider does not request human approval"))
		response = map[string]any{"behavior": "deny", "message": "This unattended Claude Code subagent cannot request human approval."}
	case "mcp_elicitation", "elicitation":
		s.setDiagnostic(unattendedDiagnostic(s.mode, "MCP elicitation", "declined",
			"the provider does not collect interactive MCP input"))
		response = map[string]any{"action": "decline"}
	case "user_dialog", "dialog":
		s.setDiagnostic(unattendedDiagnostic(s.mode, "user dialog", "cancelled",
			"the provider does not render blocking dialogs"))
		response = map[string]any{"behavior": "cancelled"}
	default:
		// An unknown control request is answered with an error so the CLI
		// continues instead of blocking on it.
		s.writeFrame(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype": "error", "request_id": requestID,
				"error": "unsupported control request " + subtype,
			},
		})
		return
	}
	s.writeFrame(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype": "success", "request_id": requestID, "response": response,
		},
	})
}

// setDiagnostic records one unattended decision fact.
func (s *ClaudeStream) setDiagnostic(value string) {
	s.mu.Lock()
	s.diagnostic = value
	s.hasDiagnostic = true
	s.mu.Unlock()
}

// DisposeClaudeCodeChild closes the protocol, terminates the managed range,
// and waits for the subprocess owner to prove it is quiescent.
func DisposeClaudeCodeChild(stream *ClaudeStream, child subprocess.Handle, outcome func() *subprocess.Outcome) error {
	var failures []error
	if stream != nil {
		stream.Close()
	}
	if stdin := child.Stdin(); stdin != nil {
		_ = stdin.Close()
	}
	child.Terminate()
	if _, err := child.WaitForExit(nil); err != nil {
		failures = append(failures, err)
	}
	if len(failures) > 0 {
		return &ClaudeCodeFailure{
			Facts: ClaudeCodeFailureFacts{Stage: stageTeardown, Category: catUnknown, Outcome: outcomeOfT(outcome)},
			Cause: failures[0],
		}
	}
	_, _ = child.Done()
	return nil
}

// outcomeOfT reads the observed process outcome.
func outcomeOfT(outcome func() *subprocess.Outcome) *subprocess.Outcome {
	if outcome == nil {
		return nil
	}
	return outcome()
}

// claudeAggregate is DSH's `AggregateError` shape.
type claudeAggregate struct {
	failures []error
	message  string
}

// Error implements error.
func (e *claudeAggregate) Error() string { return e.message }

// Unwrap exposes every aggregated failure.
func (e *claudeAggregate) Unwrap() []error { return e.failures }

// reportClaudeFailure reports an original host failure without letting the
// sink replace it.
func reportClaudeFailure(spec ClaudeCodeRunSpec, err error) {
	if spec.OnError == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		spec.OnError(err, subagent.StopError)
	}()
}

// StartClaudeCodeRun starts one Claude Code CLI run and publishes its one-shot
// handle.
func StartClaudeCodeRun(request subagent.StartRequest, spec ClaudeCodeRunSpec) (*subagent.Run, error) {
	prompt, err := TextTask(request.Prompt)
	if err != nil {
		return nil, err
	}
	if isAborted(request.Signal) {
		return nil, newError("subagent-claude-code: request was aborted before SDK startup")
	}
	argv, err := ClaudeCodeArgv(spec)
	if err != nil {
		return nil, ClaudeCodeStartupFailure(err)
	}
	if spec.Spawn == nil {
		return nil, ClaudeCodeStartupFailure(newError("subagent-claude-code: the subprocess service is unavailable"))
	}
	spawnSpec, err := ClaudeSpawnSpec(argv[0], argv[1:], spec.Cwd, spec.Env, spec.DisposeGraceMs, request.Signal)
	if err != nil {
		return nil, ClaudeCodeStartupFailure(err)
	}
	child, err := spec.Spawn(spawnSpec)
	if err != nil {
		return nil, ClaudeCodeStartupFailure(err)
	}
	stdin, stdout := child.Stdin(), child.Stdout()
	if stdin == nil || stdout == nil {
		return nil, newError("subagent-claude-code: subprocess implementation dropped a piped protocol stream")
	}
	stream := NewClaudeStream(stdout, stdin, spec.PermissionMode)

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
		err := DisposeClaudeCodeChild(stream, child, observedOutcome)
		disposeMu.Lock()
		disposal = err
		disposeMu.Unlock()
		return err
	}

	runCtx, runCancel := context.WithCancelCause(context.Background())
	signalCancel := make(chan struct{})
	var cancelOnce sync.Once
	requestCancel := func() {
		cancelOnce.Do(func() {
			runCancel(newError("subagent-claude-code: run cancelled locally"))
			stream.Interrupt()
			close(signalCancel)
		})
	}
	isCancelled := func() bool { return runCtx.Err() != nil }
	onAbort := func() { requestCancel() }
	stopAbort := context.AfterFunc(request.Signal, onAbort)
	cleanupAbort := func() { stopAbort() }

	// Startup: send the control handshake and the one-shot task, then wait for
	// the CLI's first frame so a CLI that dies immediately rejects here.
	stream.initialize()
	if err := stream.SendUserMessage(prompt); err != nil {
		cleanupAbort()
		_ = disposeProcess()
		if isCancelled() || isAborted(request.Signal) {
			return nil, newError("subagent-claude-code: request was aborted before SDK startup")
		}
		return nil, ClaudeCodeStartupFailure(err)
	}

	var diagnosticMu sync.Mutex
	var diagnostic string
	collectDiagnostic := func() string {
		if value, ok := stream.Diagnostic(); ok {
			return value
		}
		diagnosticMu.Lock()
		defer diagnosticMu.Unlock()
		return diagnostic
	}
	prependFailureDiagnostic := func(facts ClaudeCodeFailureFacts) {
		failure := claudeCodeFailureDiagnostic(facts)
		permission := collectDiagnostic()
		value := failure
		if permission != "" {
			value = failure + "\n" + permission
		}
		diagnosticMu.Lock()
		diagnostic = value
		diagnosticMu.Unlock()
	}

	receivedResult := false
	future := subagent.NewResultFuture()
	go func() {
		result := subagent.SettleRunResult(subagent.RunResultSettlement{
			Attempt: func() (subagent.Result, error) {
				type consumed struct {
					result subagent.Result
					err    error
				}
				done := make(chan consumed, 1)
				go func() {
					value, consumeErr := stream.ConsumeClaudeQuery(
						func() {
							stream.setDiagnostic(unattendedDiagnostic(spec.PermissionMode, "tool permission", "denied",
								"Claude Code denied the request before an interactive prompt"))
						},
						func() { receivedResult = true },
					)
					done <- consumed{result: value, err: consumeErr}
				}()
				var settled consumed
				select {
				case settled = <-done:
				case <-signalCancel:
					settled = consumed{err: newError("subagent-claude-code: run cancelled locally")}
				}
				if settled.err != nil {
					outcome := observedOutcome()
					var failure *ClaudeCodeFailure
					facts := ClaudeCodeFailureFacts{Stage: stageQueryRun, Category: catUnknown, Outcome: outcome}
					if errors.As(settled.err, &failure) {
						facts = failure.Facts
						facts.Outcome = outcome
					} else if outcome != nil && !receivedResult {
						facts = ClaudeCodeFailureFacts{Stage: stageProcess, Category: catProcess, Outcome: outcome}
					}
					prependFailureDiagnostic(facts)
					if errors.As(settled.err, &failure) {
						return subagent.Result{}, settled.err
					}
					return subagent.Result{}, &ClaudeCodeFailure{Facts: facts, Cause: settled.err}
				}
				return settled.result, nil
			},
			CollectOutput:     func() []llm.ContentBlock { return nil },
			CollectDiagnostic: collectDiagnostic,
			Cancelled:         isCancelled,
			OnError:           spec.OnError,
			Signal:            request.Signal,
			OnAbort:           cleanupAbort,
		})
		future.Resolve(result)
	}()

	return subagent.SubprocessRunHandle(subagent.SubprocessRunHandleParts{
		ID:            session.SessionID(cryptoutil.RandomUUID()),
		Result:        future,
		Signal:        request.Signal,
		OnAbort:       cleanupAbort,
		RequestCancel: requestCancel,
		Teardown: func() error {
			if err := disposeProcess(); err != nil {
				reportClaudeFailure(spec, err)
				return err
			}
			return nil
		},
	}), nil
}

// isAborted reports caller cancellation.
func isAborted(signal context.Context) bool { return signal != nil && signal.Err() != nil }

// newError builds one DSH-shaped plain error.
func newError(message string) error { return errors.New(message) }

// unusedTimeout keeps the time import meaningful for future bounds.
var _ = time.Second
