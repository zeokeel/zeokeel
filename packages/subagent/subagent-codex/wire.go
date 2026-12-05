// Port of DSH packages/subagent/subagent-codex/src/wire.ts.
//
// Minimal Codex app-server protocol adapter (app-server 0.153.4). The shared
// JSON-RPC transport owns framing and request correlation; this file owns only
// the product methods, the current thread/turn association, unattended
// approval responses, and terminal-answer selection.

package subagentcodex

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"sync"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// CodexWireFailureFacts are the product facts owned by the Codex wire after
// publication.
type CodexWireFailureFacts struct {
	// Stage is `turn-start` or `turn`.
	Stage string
	// Category is one of limit, access-policy, service, transport,
	// product-error, invalid-result, unknown.
	Category string
	// HTTPStatus is the transport HTTP status when the peer reported one.
	HTTPStatus *int
}

// Wire failure stages.
const (
	WireStageTurnStart = "turn-start"
	WireStageTurn      = "turn"
)

// Wire failure categories.
const (
	WireCategoryLimit        = "limit"
	WireCategoryAccessPolicy = "access-policy"
	WireCategoryService      = "service"
	WireCategoryTransport    = "transport"
	WireCategoryProductError = "product-error"
	WireCategoryInvalid      = "invalid-result"
	WireCategoryUnknown      = "unknown"
)

// threadPermissionParams maps a permission mode to official `thread/start`
// fields.
var threadPermissionParams = map[PermissionMode]map[string]any{
	PermissionNever: {"approvalPolicy": "never"},
	PermissionApproveForMe: {
		"approvalPolicy":    "on-request",
		"approvalsReviewer": "auto_review",
		"sandbox":           "workspace-write",
	},
	PermissionDangerouslyBypass: {
		"approvalPolicy": "never",
		"sandbox":        "danger-full-access",
	},
}

// jsonObject asserts one JSON object value.
func jsonObject(value any, label string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, newError("subagent-codex: app-server returned invalid " + label)
	}
	return object, nil
}

// jsonString asserts one non-empty JSON string value.
func jsonString(value any, label string) (string, error) {
	text, ok := value.(string)
	if !ok || text == "" {
		return "", newError("subagent-codex: app-server returned invalid " + label)
	}
	return text, nil
}

// unattendedDecision selects the unattended approval answer.
func unattendedDecision(params map[string]any) (string, error) {
	available, present := params["availableDecisions"]
	if !present || available == nil {
		return "decline", nil
	}
	list, ok := available.([]any)
	if ok {
		cancel := false
		decline := false
		for _, entry := range list {
			if text, ok := entry.(string); ok {
				switch text {
				case "cancel":
					cancel = true
				case "decline":
					decline = true
				}
			}
		}
		if cancel {
			return "cancel", nil
		}
		if decline {
			return "decline", nil
		}
	}
	return "", newError("subagent-codex: app-server offered no unattended approval decision")
}

// numericHTTPStatus keeps only an integral HTTP status a peer can report.
func numericHTTPStatus(value any) *int {
	number, ok := value.(float64)
	if !ok || number != float64(int64(number)) || number < 0 || number > 65_535 {
		return nil
	}
	status := int(number)
	return &status
}

// parsedFailureInfo is one terminal-turn failure classification.
type parsedFailureInfo struct {
	category      string
	httpStatus    *int
	maxTokens     bool
	sandboxFailed bool
}

// objectFailureInfo classifies one object-shaped `codexErrorInfo`.
func objectFailureInfo(value map[string]any) parsedFailureInfo {
	if len(value) != 1 {
		return parsedFailureInfo{category: WireCategoryUnknown}
	}
	var category string
	var detailValue any
	for key, entry := range value {
		category, detailValue = key, entry
	}
	detail, ok := detailValue.(map[string]any)
	if !ok {
		return parsedFailureInfo{category: WireCategoryUnknown}
	}
	switch category {
	case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
		if status := numericHTTPStatus(detail["httpStatusCode"]); status != nil {
			return parsedFailureInfo{category: WireCategoryTransport, httpStatus: status}
		}
		return parsedFailureInfo{category: WireCategoryTransport}
	case "activeTurnNotSteerable":
		return parsedFailureInfo{category: WireCategoryProductError}
	default:
		return parsedFailureInfo{category: WireCategoryUnknown}
	}
}

// failureInfo classifies one `turn/completed` payload.
func failureInfo(turn map[string]any) parsedFailureInfo {
	if status, _ := turn["status"].(string); status != "failed" {
		return parsedFailureInfo{category: WireCategoryUnknown}
	}
	errorValue, ok := turn["error"].(map[string]any)
	if !ok {
		return parsedFailureInfo{category: WireCategoryUnknown}
	}
	info := errorValue["codexErrorInfo"]
	if text, ok := info.(string); ok {
		switch text {
		case "contextWindowExceeded":
			return parsedFailureInfo{category: WireCategoryLimit, maxTokens: true}
		case "sessionBudgetExceeded", "usageLimitExceeded":
			return parsedFailureInfo{category: WireCategoryLimit}
		case "serverOverloaded", "internalServerError":
			return parsedFailureInfo{category: WireCategoryService}
		case "cyberPolicy", "misalignmentPolicyViolation", "unauthorized":
			return parsedFailureInfo{category: WireCategoryAccessPolicy}
		case "badRequest", "threadRollbackFailed", "other":
			return parsedFailureInfo{category: WireCategoryProductError}
		case "sandboxError":
			return parsedFailureInfo{category: WireCategoryAccessPolicy, sandboxFailed: true}
		default:
			return parsedFailureInfo{category: WireCategoryUnknown}
		}
	}
	if object, ok := info.(map[string]any); ok {
		return objectFailureInfo(object)
	}
	return parsedFailureInfo{category: WireCategoryUnknown}
}

// unattendedDiagnostic renders one fixed unattended-decision fact.
func unattendedDiagnostic(mode PermissionMode, request, decision, reason string) string {
	return "Codex unattended decision (mode: " + string(mode) + "; request: " + request +
		"; decision: " + decision + "): " + reason
}

// endTrackingReader records protocol input end so a wire failure can tell an
// early close from a terminal turn.
type endTrackingReader struct {
	reader io.Reader
	onEnd  func()
	once   sync.Once
}

// Read implements io.Reader.
func (r *endTrackingReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		r.once.Do(r.onEnd)
	}
	return n, err
}

// failureTrackingWriter reports output failures to the wire's fatal path.
type failureTrackingWriter struct {
	writer  io.Writer
	onError func(error)
}

// Write implements io.Writer.
func (w *failureTrackingWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if err != nil {
		w.onError(err)
	}
	return n, err
}

// pendingDiagnostic is one unattended decision deferred until the turn id is
// known.
type pendingDiagnostic struct {
	order    int
	request  string
	decision string
	reason   string
}

// earlyNotification is one turn-scoped notification queued before the turn id
// was committed.
type earlyNotification struct {
	method string
	params map[string]any
	order  int
}

// turnCompletion is one authoritative `turn/completed` payload.
type turnCompletion struct {
	params map[string]any
	order  int
}

// CodexAppServerWire is one app-server connection and its single ephemeral
// thread/turn. It deliberately exposes no generic request surface: supporting
// another product method must first become part of the provider contract.
type CodexAppServerWire struct {
	transport *protocol.LineTransport

	fatalOnce sync.Once
	fatalErr  error
	fatalCtx  context.Context
	fatalStop context.CancelCauseFunc

	mu                     sync.Mutex
	threadID               string
	hasThread              bool
	turnID                 string
	hasTurn                bool
	pendingTurnID          string
	hasPendingTurn         bool
	turnCompleted          chan turnCompletion
	hasTurnCompleted       bool
	earlyTurnNotifications []earlyNotification
	lastFinalAnswer        string
	hasFinalAnswer         bool
	lastPartialAnswer      string
	hasPartialAnswer       bool
	lastUnphasedAnswer     string
	hasUnphasedAnswer      bool
	diagnostic             string
	hasDiagnostic          bool
	failure                CodexWireFailureFacts
	hasFailure             bool
	diagnosticOrder        int
	observationOrder       int
	pendingDiagnostic      *pendingDiagnostic
	inputEnded             bool
	terminalObserved       bool
	closed                 bool

	permissionMode PermissionMode
	model          string
	hasModel       bool
}

// NewCodexAppServerWire builds the wire over the child's protocol streams.
func NewCodexAppServerWire(input io.Reader, output io.Writer, permissionMode PermissionMode, model string, hasModel bool) *CodexAppServerWire {
	wire := &CodexAppServerWire{permissionMode: permissionMode, model: model, hasModel: hasModel}
	wire.fatalCtx, wire.fatalStop = context.WithCancelCause(context.Background())
	tracked := &endTrackingReader{reader: input, onEnd: func() {
		wire.mu.Lock()
		wire.inputEnded = true
		wire.mu.Unlock()
		wire.fail(newError("subagent-codex: app-server protocol stream closed"))
	}}
	out := &failureTrackingWriter{writer: output, onError: wire.fail}
	wire.transport = protocol.NewLineTransport(tracked, out)
	wire.transport.OnRequest(wire.handleServerRequest)
	wire.transport.OnNotification(wire.handleNotification)
	return wire
}

// Start begins reading app-server frames.
func (w *CodexAppServerWire) Start() { w.transport.Start() }

// EndedBeforeTerminal reports whether protocol output ended before a terminal
// turn notification.
func (w *CodexAppServerWire) EndedBeforeTerminal() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inputEnded && !w.terminalObserved
}

// derived binds one operation's cancellation to the caller signal and the
// wire's fatal state.
func (w *CodexAppServerWire) derived(signal context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(w.fatalCtx)
	if signal == nil {
		return ctx, func() { cancel(nil) }
	}
	stop := context.AfterFunc(signal, func() { cancel(context.Cause(signal)) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

// guarded runs one transport operation under the wire's fatal state and the
// caller's cancellation.
func (w *CodexAppServerWire) guarded(signal context.Context, operation func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	w.mu.Lock()
	failure := w.fatalErr
	w.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if signal != nil && signal.Err() != nil {
		return nil, abortError(signal)
	}
	ctx, release := w.derived(signal)
	defer release()
	return operation(ctx)
}

// doneChannel is a nil-safe cancellation channel.
func doneChannel(signal context.Context) <-chan struct{} {
	if signal == nil {
		return nil
	}
	return signal.Done()
}

// abortError preserves a caller's cancellation cause.
func abortError(signal context.Context) error {
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	if err := signal.Err(); err != nil {
		return err
	}
	return context.Canceled
}

// Initialize performs the required app-server initialize/initialized
// handshake.
func (w *CodexAppServerWire) Initialize(signal context.Context) error {
	response, err := w.guarded(signal, func(ctx context.Context) (json.RawMessage, error) {
		return w.transport.Request(ctx, "initialize", map[string]any{
			"clientInfo": map[string]any{
				"name":    "deepseek-harness",
				"title":   "DeepSeek Harness",
				"version": "0.0.1",
			},
			"capabilities": map[string]any{
				"experimentalApi":    false,
				"requestAttestation": false,
			},
		})
	})
	if err != nil {
		return err
	}
	if err := w.assertObject(response, "initialize response"); err != nil {
		return err
	}
	w.transport.Notify("initialized", nil)
	_, err = w.guarded(signal, func(context.Context) (json.RawMessage, error) {
		return nil, w.transport.Flush()
	})
	return err
}

// assertObject validates one response payload is a JSON object.
func (w *CodexAppServerWire) assertObject(raw json.RawMessage, label string) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return newError("subagent-codex: app-server returned invalid " + label)
	}
	_, err := jsonObject(value, label)
	return err
}

// decodeObject decodes one response payload as a JSON object.
func decodeObject(raw json.RawMessage, label string) (map[string]any, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, newError("subagent-codex: app-server returned invalid " + label)
	}
	return jsonObject(value, label)
}

// StartThread creates the run's private ephemeral thread and retains its
// identity.
func (w *CodexAppServerWire) StartThread(signal context.Context, cwd string) error {
	params := map[string]any{"cwd": cwd, "ephemeral": true}
	if w.hasModel {
		params["model"] = w.model
	}
	for key, value := range threadPermissionParams[w.permissionMode] {
		params[key] = value
	}
	raw, err := w.guarded(signal, func(ctx context.Context) (json.RawMessage, error) {
		return w.transport.Request(ctx, "thread/start", params)
	})
	if err != nil {
		return err
	}
	response, err := decodeObject(raw, "thread/start response")
	if err != nil {
		return err
	}
	thread, err := jsonObject(response["thread"], "thread/start thread")
	if err != nil {
		return err
	}
	id, err := jsonString(thread["id"], "thread/start thread id")
	if err != nil {
		return err
	}
	if ephemeral, _ := thread["ephemeral"].(bool); !ephemeral {
		return newError("subagent-codex: app-server did not create an ephemeral thread")
	}
	w.mu.Lock()
	w.threadID = id
	w.hasThread = true
	w.mu.Unlock()
	return nil
}

// RunTurn submits the one text-only task and waits for this thread/turn's
// authoritative terminal notification.
func (w *CodexAppServerWire) RunTurn(signal context.Context, texts []string) (subagent.Result, error) {
	completion := make(chan turnCompletion, 1)
	w.mu.Lock()
	w.turnCompleted = completion
	w.hasTurnCompleted = true
	threadID := w.threadID
	w.mu.Unlock()

	input := make([]any, 0, len(texts))
	for _, text := range texts {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	raw, err := w.guarded(signal, func(ctx context.Context) (json.RawMessage, error) {
		return w.transport.Request(ctx, "turn/start", map[string]any{"threadId": threadID, "input": input})
	})
	if err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurnStart, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}
	response, err := decodeObject(raw, "turn/start response")
	if err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurnStart, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}
	turn, err := jsonObject(response["turn"], "turn/start turn")
	if err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurnStart, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}
	turnID, err := jsonString(turn["id"], "turn/start turn id")
	if err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurnStart, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}
	if err := w.commitTurnID(turnID); err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurnStart, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}

	var completed turnCompletion
	select {
	case completed = <-completion:
	case <-w.fatalCtx.Done():
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: WireCategoryUnknown})
		return subagent.Result{}, context.Cause(w.fatalCtx)
	case <-doneChannel(signal):
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: WireCategoryUnknown})
		return subagent.Result{}, abortError(signal)
	}
	// A fatal protocol failure observed in the same read as an early terminal is
	// authoritative: DSH rejects the turn and the already-observed terminal never
	// becomes the outcome. Without this check a same-chunk unsupported request
	// loses to the queued terminal about half the time (select picks whichever
	// case is ready first).
	if cause := w.fatalCause(); cause != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: WireCategoryUnknown})
		return subagent.Result{}, cause
	}
	terminal, err := jsonObject(completed.params["turn"], "turn/completed turn")
	if err != nil {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: WireCategoryUnknown})
		return subagent.Result{}, err
	}
	status, _ := terminal["status"].(string)
	if status != "completed" {
		parsed := failureInfo(terminal)
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: parsed.category, HTTPStatus: parsed.httpStatus})
		if parsed.sandboxFailed {
			w.recordDiagnostic("sandbox execution", "failed", "Codex reported a sandbox failure", completed.order)
		}
		if parsed.maxTokens {
			return subagent.Result{Output: w.CollectOutput(), StopReason: subagent.StopMaxTokens}, nil
		}
		detail := ""
		if status == "failed" {
			detail = ": " + parsed.category
		}
		return subagent.Result{}, newError("subagent-codex: Codex turn ended with status " + status + detail)
	}
	output := w.CollectOutput()
	if len(output) == 0 {
		w.recordFailure(CodexWireFailureFacts{Stage: WireStageTurn, Category: WireCategoryInvalid})
		return subagent.Result{}, newError("subagent-codex: Codex completed without an answer")
	}
	return subagent.Result{Output: output, StopReason: subagent.StopCompleted}, nil
}

// Interrupt performs best-effort remote cancellation. Local settlement and
// process teardown remain authoritative when the child no longer accepts
// protocol requests.
func (w *CodexAppServerWire) Interrupt() {
	w.mu.Lock()
	threadID, turnID := w.threadID, w.turnID
	hasThread, hasTurn, closed := w.hasThread, w.hasTurn, w.closed
	w.mu.Unlock()
	if !hasThread || !hasTurn || closed {
		return
	}
	go func() {
		_, _ = w.transport.Request(context.Background(), "turn/interrupt", map[string]any{
			"threadId": threadID,
			"turnId":   turnID,
		})
	}()
}

// CollectOutput selects the best non-commentary answer observed so far,
// preserving exact bytes: the latest `final_answer`, else the latest
// `partial_answer`, else the latest nullable-phase message.
func (w *CodexAppServerWire) CollectOutput() []llm.ContentBlock {
	w.mu.Lock()
	defer w.mu.Unlock()
	var selected string
	ok := false
	switch {
	case w.hasFinalAnswer:
		selected, ok = w.lastFinalAnswer, true
	case w.hasPartialAnswer:
		selected, ok = w.lastPartialAnswer, true
	case w.hasUnphasedAnswer:
		selected, ok = w.lastUnphasedAnswer, true
	}
	if !ok || len(trimmed(selected)) == 0 {
		return nil
	}
	return []llm.ContentBlock{llm.TextBlock(selected)}
}

// CollectDiagnostic returns the latest safe unattended permission fact.
func (w *CodexAppServerWire) CollectDiagnostic() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.diagnostic, w.hasDiagnostic
}

// CollectFailure returns the structured failure fact observed for this
// published turn.
func (w *CodexAppServerWire) CollectFailure() CodexWireFailureFacts {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failure
}

// Close detaches JSON-RPC listeners and rejects outstanding requests.
// Idempotent.
func (w *CodexAppServerWire) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.mu.Unlock()
	w.transport.Close()
}

// fatalCause reads the recorded fatal protocol failure (nil before one).
func (w *CodexAppServerWire) fatalCause() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fatalErr
}

// fail records the first fatal protocol failure.
func (w *CodexAppServerWire) fail(err error) {
	if err == nil {
		return
	}
	w.fatalOnce.Do(func() {
		w.mu.Lock()
		w.fatalErr = err
		w.mu.Unlock()
		w.fatalStop(err)
	})
}

// observePendingTurnID records a turn identity referenced before our own
// `turn/start` response.
func (w *CodexAppServerWire) observePendingTurnIDLocked(id string) error {
	if !w.hasTurnCompleted {
		return newError("subagent-codex: app-server referenced a turn before turn/start")
	}
	if w.hasPendingTurn && w.pendingTurnID != id {
		return newError("subagent-codex: app-server referenced conflicting turns")
	}
	w.pendingTurnID = id
	w.hasPendingTurn = true
	return nil
}

// commitTurnID adopts the turn/start response's identity and replays any
// notification that arrived before it.
func (w *CodexAppServerWire) commitTurnID(id string) error {
	w.mu.Lock()
	if w.hasPendingTurn && w.pendingTurnID != id {
		w.mu.Unlock()
		return newError("subagent-codex: turn/start response did not match the active turn")
	}
	w.turnID = id
	w.hasTurn = true
	pending := w.pendingDiagnostic
	w.pendingDiagnostic = nil
	notifications := w.earlyTurnNotifications
	w.earlyTurnNotifications = nil
	w.mu.Unlock()

	if pending != nil {
		w.recordDiagnostic(pending.request, pending.decision, pending.reason, pending.order)
	}
	for _, notification := range notifications {
		if err := w.handleNotificationLocked(notification.method, notification.params, intPtr(notification.order)); err != nil {
			w.fail(err)
			return err
		}
	}
	return nil
}

// intPtr boxes an explicit observation order.
func intPtr(value int) *int { return &value }

// validateRunIDsLocked checks the request's thread and turn association and
// reports whether the matching turn is still provisional.
func (w *CodexAppServerWire) validateRunIDsLocked(params map[string]any, nullableTurn bool) (bool, error) {
	if threadID, _ := params["threadId"].(string); threadID != w.threadID {
		return false, newError("subagent-codex: app-server request referenced another thread")
	}
	if nullableTurn {
		if turn, present := params["turnId"]; present && turn == nil {
			return false, nil
		}
	}
	id, err := jsonString(params["turnId"], "server request turn id")
	if err != nil {
		return false, err
	}
	if !w.hasTurn {
		if err := w.observePendingTurnIDLocked(id); err != nil {
			return false, err
		}
		return true, nil
	}
	if id != w.turnID {
		return false, newError("subagent-codex: app-server request referenced another turn")
	}
	return false, nil
}

// recordRequestDiagnostic records one unattended decision, deferring it while
// the turn is provisional.
//
// `provisional` is computed by the association check, which runs in a different
// lock acquisition from this one: DSH's synchronous handler makes the two
// adjacent and atomic, but in Go the turn id can commit in between. Re-checking
// hasTurn here is the equivalent single-thread guarantee — a stale provisional
// flag would otherwise stash the fact after the commit's replay and lose it.
func (w *CodexAppServerWire) recordRequestDiagnostic(provisional bool, request, decision, reason string) {
	w.mu.Lock()
	order := w.nextObservationOrderLocked()
	if provisional && !w.hasTurn {
		w.pendingDiagnostic = &pendingDiagnostic{order: order, request: request, decision: decision, reason: reason}
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	w.recordDiagnostic(request, decision, reason, order)
}

// recordDiagnostic keeps the newest unattended decision fact.
func (w *CodexAppServerWire) recordDiagnostic(request, decision, reason string, order int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if order < w.diagnosticOrder {
		return
	}
	w.diagnosticOrder = order
	w.diagnostic = unattendedDiagnostic(w.permissionMode, request, decision, reason)
	w.hasDiagnostic = true
}

// recordFailure keeps the structured failure fact.
func (w *CodexAppServerWire) recordFailure(facts CodexWireFailureFacts) {
	w.mu.Lock()
	w.failure = facts
	w.hasFailure = true
	w.mu.Unlock()
}

// nextObservationOrderLocked advances the observation sequence.
func (w *CodexAppServerWire) nextObservationOrderLocked() int {
	w.observationOrder++
	return w.observationOrder
}

// nextObservationOrder advances the observation sequence.
func (w *CodexAppServerWire) nextObservationOrder() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.nextObservationOrderLocked()
}

// orderValue resolves an explicit order or mints the next one. Callers hold
// the wire mutex.
func orderValue(order *int, w *CodexAppServerWire) int {
	if order != nil {
		return *order
	}
	return w.nextObservationOrderLocked()
}

// handleServerRequest answers one app-server request without granting any
// authority.
func (w *CodexAppServerWire) handleServerRequest(method string, raw json.RawMessage) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = newError("subagent-codex: app-server request failed")
			w.fail(err)
			result = nil
		}
	}()
	var value any
	if unmarshalErr := json.Unmarshal(raw, &value); unmarshalErr != nil {
		w.fail(unmarshalErr)
		return nil, unmarshalErr
	}
	params, ok := value.(map[string]any)
	if !ok {
		params = map[string]any{}
	}
	answer, requestErr := w.answerServerRequest(method, params)
	if requestErr != nil {
		w.fail(requestErr)
		return nil, requestErr
	}
	return answer, nil
}

// answerServerRequest is the request table. It runs on the transport's read
// goroutine and never grants authority.
func (w *CodexAppServerWire) answerServerRequest(method string, params map[string]any) (any, error) {
	switch method {
	case "item/commandExecution/requestApproval":
		provisional, err := w.validateRunIDs(params, false)
		if err != nil {
			return nil, err
		}
		decision, err := unattendedDecision(params)
		if err != nil {
			return nil, err
		}
		outcome := "declined"
		if decision == "cancel" {
			outcome = "cancelled"
		}
		w.recordRequestDiagnostic(provisional, "command approval", outcome, "the provider does not grant interactive approval")
		return map[string]any{"decision": decision}, nil
	case "item/fileChange/requestApproval":
		provisional, err := w.validateRunIDs(params, false)
		if err != nil {
			return nil, err
		}
		decision, err := unattendedDecision(params)
		if err != nil {
			return nil, err
		}
		outcome := "declined"
		if decision == "cancel" {
			outcome = "cancelled"
		}
		w.recordRequestDiagnostic(provisional, "file approval", outcome, "the provider does not grant interactive approval")
		return map[string]any{"decision": decision}, nil
	case "item/permissions/requestApproval":
		provisional, err := w.validateRunIDs(params, false)
		if err != nil {
			return nil, err
		}
		w.recordRequestDiagnostic(provisional, "permission grant", "denied", "the provider grants no additional turn permissions")
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}, nil
	case "item/tool/requestUserInput":
		provisional, err := w.validateRunIDs(params, false)
		if err != nil {
			return nil, err
		}
		w.recordRequestDiagnostic(provisional, "user input", "empty response", "the provider does not collect interactive answers")
		return map[string]any{"answers": map[string]any{}}, nil
	case "mcpServer/elicitation/request":
		provisional, err := w.validateRunIDs(params, true)
		if err != nil {
			return nil, err
		}
		w.recordRequestDiagnostic(provisional, "MCP elicitation", "declined", "the provider does not collect interactive MCP input")
		return map[string]any{"action": "decline", "content": nil, "_meta": nil}, nil
	default:
		return nil, newError("subagent-codex: unsupported app-server request " + quoteJSON(method))
	}
}

// validateRunIDs locks the wire for one association check.
func (w *CodexAppServerWire) validateRunIDs(params map[string]any, nullableTurn bool) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.validateRunIDsLocked(params, nullableTurn)
}

// quoteJSON renders one value as JSON text.
func quoteJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return strconv.Quote("")
	}
	return string(encoded)
}

// handleNotification is the transport notification handler.
func (w *CodexAppServerWire) handleNotification(method string, raw json.RawMessage) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		w.fail(err)
		return
	}
	params, ok := value.(map[string]any)
	if !ok {
		params = map[string]any{}
	}
	if err := w.handleNotificationLocked(method, params, nil); err != nil {
		w.fail(err)
	}
}

// handleNotificationLocked processes one turn-scoped notification.
func (w *CodexAppServerWire) handleNotificationLocked(method string, params map[string]any, order *int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch method {
	case "turn/started":
		threadID, err := jsonString(params["threadId"], "turn/started thread id")
		if err != nil {
			return err
		}
		if threadID != w.threadID {
			return nil
		}
		turn, err := jsonObject(params["turn"], "turn/started turn")
		if err != nil {
			return err
		}
		if w.hasTurnCompleted && !w.hasTurn {
			id, err := jsonString(turn["id"], "turn/started turn id")
			if err != nil {
				return err
			}
			return w.observePendingTurnIDLocked(id)
		}
		return nil
	case "item/completed":
		threadID, err := jsonString(params["threadId"], "item/completed thread id")
		if err != nil {
			return err
		}
		if threadID != w.threadID {
			return nil
		}
		id, err := jsonString(params["turnId"], "item/completed turn id")
		if err != nil {
			return err
		}
		if !w.hasTurn {
			if w.hasTurnCompleted {
				if err := w.observePendingTurnIDLocked(id); err != nil {
					return err
				}
				w.earlyTurnNotifications = append(w.earlyTurnNotifications, earlyNotification{
					method: method, params: params, order: w.nextObservationOrderLocked(),
				})
			}
			return nil
		}
		if id != w.turnID {
			return nil
		}
		item, err := jsonObject(params["item"], "item/completed item")
		if err != nil {
			return err
		}
		if recordDeclinedItemLocked(w, item, order) {
			return nil
		}
		if kind, _ := item["type"].(string); kind != "agentMessage" {
			return nil
		}
		text, ok := item["text"].(string)
		if !ok {
			return newError("subagent-codex: app-server returned an invalid agent message")
		}
		phase, hasPhase := item["phase"]
		if !hasPhase || phase == nil {
			w.lastUnphasedAnswer, w.hasUnphasedAnswer = text, true
			return nil
		}
		phaseText, ok := phase.(string)
		if !ok {
			return newError("subagent-codex: app-server returned an unknown agent message phase " + quoteJSON(phase))
		}
		switch phaseText {
		case "final_answer":
			w.lastFinalAnswer, w.hasFinalAnswer = text, true
		case "partial_answer":
			w.lastPartialAnswer, w.hasPartialAnswer = text, true
		case "commentary":
			// Commentary is consumed but never selected as the answer.
		default:
			return newError("subagent-codex: app-server returned an unknown agent message phase " + quoteJSON(phaseText))
		}
		return nil
	case "turn/completed":
		threadID, err := jsonString(params["threadId"], "turn/completed thread id")
		if err != nil {
			return err
		}
		if threadID != w.threadID {
			return nil
		}
		turn, err := jsonObject(params["turn"], "turn/completed turn")
		if err != nil {
			return err
		}
		id, err := jsonString(turn["id"], "turn/completed turn id")
		if err != nil {
			return err
		}
		completion := w.turnCompleted
		if completion == nil {
			return nil
		}
		if !w.hasTurn {
			if err := w.observePendingTurnIDLocked(id); err != nil {
				return err
			}
			w.earlyTurnNotifications = append(w.earlyTurnNotifications, earlyNotification{
				method: method, params: params, order: w.nextObservationOrderLocked(),
			})
			return nil
		}
		if id != w.turnID {
			return nil
		}
		w.terminalObserved = true
		status, _ := turn["status"].(string)
		if status != "completed" && status != "interrupted" && status != "failed" {
			return newError("subagent-codex: app-server returned invalid terminal turn status " + status)
		}
		resolved := orderValue(order, w)
		// A buffered channel of one is enough: DSH resolves a once-only
		// deferred.
		select {
		case completion <- turnCompletion{params: params, order: resolved}:
		default:
		}
		return nil
	}
	return nil
}

// recordDeclinedItemLocked records a declined item while holding the wire
// mutex.
func recordDeclinedItemLocked(w *CodexAppServerWire, item map[string]any, order *int) bool {
	kind, _ := item["type"].(string)
	status, _ := item["status"].(string)
	switch {
	case kind == "commandExecution" && status == "declined":
		resolved := orderValue(order, w)
		if resolved < w.diagnosticOrder {
			return true
		}
		w.diagnosticOrder = resolved
		w.diagnostic = unattendedDiagnostic(w.permissionMode, "command execution", "declined",
			"Codex declined the command under the selected permission mode")
		w.hasDiagnostic = true
		return true
	case kind == "fileChange" && status == "declined":
		resolved := orderValue(order, w)
		if resolved < w.diagnosticOrder {
			return true
		}
		w.diagnosticOrder = resolved
		w.diagnostic = unattendedDiagnostic(w.permissionMode, "file change", "declined",
			"Codex declined the file change under the selected permission mode")
		w.hasDiagnostic = true
		return true
	}
	return false
}

// trimmed is DSH `text.trim()`.
func trimmed(text string) string {
	runes := []rune(text)
	start, end := 0, len(runes)
	for start < end && isTrimmedRune(runes[start]) {
		start++
	}
	for end > start && isTrimmedRune(runes[end-1]) {
		end--
	}
	return string(runes[start:end])
}

// isTrimmedRune reports the ECMAScript whitespace + line terminator set.
func isTrimmedRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}
