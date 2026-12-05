// Port of DSH packages/core/tool-registry-ptc/tests/ptc.spec.ts:
// `per-program execution controls` (the approval-escalation flow, ordered
// fail-closed), the `TypeScript caller cancellation` reason matrix, and the
// durable-content presentation cases (spill preview and canonical failure
// text without a result presenter).

package toolregistryptc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// contentText joins the text blocks of a result content list.
func contentText(content []llm.ContentBlock) string {
	parts := make([]string, 0, len(content))
	for _, block := range content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// anyText renders a program value the way the test runtime prints it.
func anyText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// runRequests snapshots the run requests the fake runtime received.
func (r *fakeRuntime) runRequests() []ptcruntime.PtcRunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ptcruntime.PtcRunRequest(nil), r.requests...)
}

// controlledSetup mounts the confined-runtime services the escalation flow
// needs: a sandbox policy with a read-only default and (optionally) the
// approval service.
func controlledSetup(t *testing.T, withApproval bool) *harness {
	t.Helper()
	h := setup(t, setupOptions{runtime: &fakeRuntime{
		sandboxMode:  sandbox.ModeReadOnly,
		instructions: "Programs start with an empty environment.",
		timeout:      &ptcruntime.PtcTimeout{DefaultMs: 120_000, MaxMs: 600_000},
	}})
	mount(t, h.root, &sandboxpolicy.Plugin{}, map[string]any{"mode": "read-only", "workspaceRoot": h.dir})
	if withApproval {
		mount(t, h.root, &userapproval.Plugin{}, map[string]any{"policy": "ask"})
	}
	return h
}

// approvalLog records the approval requests a configured answerer saw.
type approvalLog struct {
	mu   sync.Mutex
	reqs []userapproval.ApprovalRequestEvent
}

func (l *approvalLog) calls() []userapproval.ApprovalRequestEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]userapproval.ApprovalRequestEvent(nil), l.reqs...)
}

// answerApprovals registers an `approval/request` answerer that records each
// request and decides with fn.
func answerApprovals(t *testing.T, ctx cordis.Context, fn func(userapproval.ApprovalRequestEvent) userapproval.ApprovalOutcome) *approvalLog {
	t.Helper()
	log := &approvalLog{}
	disposer, err := userapproval.OnRequest(ctx, func(_ context.Context, req userapproval.ApprovalRequestEvent, _ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		log.mu.Lock()
		log.reqs = append(log.reqs, req)
		log.mu.Unlock()
		return fn(req), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	return log
}

func approvalOutcomeOf(t *testing.T, a agent.Agent, eventType string) []string {
	t.Helper()
	var outcomes []string
	for _, data := range ptcEvents(t, a, eventType) {
		value, _ := data["outcome"].(string)
		outcomes = append(outcomes, value)
	}
	return outcomes
}

func strPtr(value string) *string { return &value }

// escalationArgs is the paired escalation a model sends after a denial.
func escalationArgs(mode, justification string) map[string]any {
	return map[string]any{"sandbox_permissions": mode, "justification": justification}
}

func TestEscalationRepeatsTheCurrentModeWithoutApproval(t *testing.T) {
	h := controlledSetup(t, true)
	stub := h.agent(t)
	log := answerApprovals(t, h.root, func(userapproval.ApprovalRequestEvent) userapproval.ApprovalOutcome {
		return userapproval.OutcomeAllowedOnce
	})
	// The Session already runs workspace-write, so asking for it is a no-op.
	if err := sandboxpolicy.SetSandboxMode(stub.Session(), sandbox.ModeWorkspaceWrite); err != nil {
		t.Fatal(err)
	}
	result := h.runCode(t, "program", runExtras{agent: stub, args: escalationArgs("workspace-write", "Use current file permissions")})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	if got := len(log.calls()); got != 0 {
		t.Fatalf("approval asked %d times, want 0", got)
	}
	requests := h.runtime.runRequests()
	if len(requests) != 1 {
		t.Fatalf("run requests = %d, want 1", len(requests))
	}
	// A same-mode request reuses the standing owner, so retained state works.
	if requests[0].StateOwner != agent.Agent(stub) {
		t.Fatalf("state owner = %v, want the calling agent", requests[0].StateOwner)
	}
	if requests[0].SandboxPolicy == nil || requests[0].SandboxPolicy.Mode != sandbox.ModeWorkspaceWrite {
		t.Fatalf("policy = %+v, want workspace-write", requests[0].SandboxPolicy)
	}
}

func TestEscalationFailsClosedWithoutAnApprovalService(t *testing.T) {
	h := controlledSetup(t, false)
	stub := h.agent(t)
	result := h.runCode(t, "program", runExtras{agent: stub, args: escalationArgs("workspace-write", "Write generated source")})
	if !result.IsError {
		t.Fatal("an escalation without an approval service must fail")
	}
	if got := len(h.runtime.runRequests()); got != 0 {
		t.Fatalf("the program ran %d times, want 0", got)
	}
	if !strings.Contains(result.Error.Message, "no approval service is composed") {
		t.Fatalf("message = %q", result.Error.Message)
	}
}

func TestEscalationDoesNotStartAProgramUnlessAllowedOnce(t *testing.T) {
	for _, outcome := range []userapproval.ApprovalOutcome{
		userapproval.OutcomeRejected, userapproval.OutcomeCancelled, userapproval.OutcomeUnavailable,
	} {
		t.Run(string(outcome), func(t *testing.T) {
			h := controlledSetup(t, true)
			stub := h.agent(t)
			answerApprovals(t, h.root, func(userapproval.ApprovalRequestEvent) userapproval.ApprovalOutcome {
				return outcome
			})
			result := h.runCode(t, "program", runExtras{agent: stub, args: escalationArgs("workspace-write", "Write generated source")})
			if !result.IsError {
				t.Fatalf("outcome %q must not start the program", outcome)
			}
			if got := len(h.runtime.runRequests()); got != 0 {
				t.Fatalf("the program ran %d times, want 0", got)
			}
			// The audit pair is turn-enclosed and records the decision verbatim.
			decided := approvalOutcomeOf(t, stub, userapproval.EventDecided)
			if len(decided) != 1 || decided[0] != string(outcome) {
				t.Fatalf("approval/decided = %v, want [%s]", decided, outcome)
			}
		})
	}
}

func TestEscalationRejectsInvalidPairingOrMode(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
	}{
		{"permissions without justification", map[string]any{"sandbox_permissions": "workspace-write"}},
		{"justification without permissions", map[string]any{"justification": "Need writes"}},
		{"blank justification", escalationArgs("workspace-write", " ")},
		{"narrower mode", escalationArgs("read-only", "No widening")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := controlledSetup(t, true)
			stub := h.agent(t)
			log := answerApprovals(t, h.root, func(userapproval.ApprovalRequestEvent) userapproval.ApprovalOutcome {
				return userapproval.OutcomeAllowedOnce
			})
			result := h.runCode(t, "program", runExtras{agent: stub, args: tc.args})
			if !result.IsError {
				t.Fatal("an invalid escalation must fail")
			}
			if got := len(log.calls()); got != 0 {
				t.Fatalf("approval asked %d times, want 0", got)
			}
			if got := len(h.runtime.runRequests()); got != 0 {
				t.Fatalf("the program ran %d times, want 0", got)
			}
		})
	}
}

// TestEscalationCancelsAnOutstandingApproval covers both cancellation
// sources DSH checks: the caller's signal and a Session sandbox-mode change.
func TestEscalationCancelsAnOutstandingApproval(t *testing.T) {
	for _, source := range []string{"caller", "policy"} {
		t.Run(source, func(t *testing.T) {
			h := controlledSetup(t, true)
			stub := h.agent(t)
			asked := make(chan struct{})
			var once sync.Once
			next := make(chan userapproval.ApprovalOutcome, 1)
			disposer, err := userapproval.OnRequest(h.root, func(c context.Context, _ userapproval.ApprovalRequestEvent, _ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
				once.Do(func() { close(asked) })
				select {
				case outcome := <-next:
					return outcome, nil
				case <-c.Done():
					return userapproval.OutcomeCancelled, nil
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(disposer.Dispose)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			done := make(chan tools.ToolExecutionResult, 1)
			go func() {
				done <- h.runCode(t, "program", runExtras{agent: stub, signal: ctx, args: escalationArgs("workspace-write", "Write generated source")})
			}()
			select {
			case <-asked:
			case <-time.After(10 * time.Second):
				t.Fatal("the approval request never arrived")
			}
			if source == "caller" {
				cancel()
			} else if err := sandboxpolicy.SetSandboxMode(stub.Session(), sandbox.ModeWorkspaceWrite); err != nil {
				t.Fatal(err)
			}
			var result tools.ToolExecutionResult
			select {
			case result = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the cancelled call never settled")
			}
			next <- userapproval.OutcomeCancelled
			if !result.IsError {
				t.Fatal("a cancelled approval must not start the program")
			}
			if got := len(h.runtime.runRequests()); got != 0 {
				t.Fatalf("the program ran %d times, want 0", got)
			}
		})
	}
}

func TestEscalationWaitsForApprovalBeforeResolving(t *testing.T) {
	h := controlledSetup(t, true)
	stub := h.agent(t)
	calls := h.registerEcho(t, "echo")
	asked := make(chan struct{})
	var once sync.Once
	answer := make(chan userapproval.ApprovalOutcome, 1)
	var mu sync.Mutex
	var names []string
	disposer, err := userapproval.OnRequest(h.root, func(_ context.Context, req userapproval.ApprovalRequestEvent, _ func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
		mu.Lock()
		names = append(names, req.ToolName)
		mu.Unlock()
		if req.ToolName != tools.RunCodeName {
			return userapproval.OutcomeRejected, nil
		}
		once.Do(func() { close(asked) })
		return <-answer, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)

	// The nested tool keeps its own approval: a pre-execute ask routes the
	// echo call through the approval service independently of the program.
	preExec, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.Name == "echo" {
			return tools.AskDecision("Nested tool has its own approval", nil), nil
		}
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(preExec.Dispose)

	var sawConfinedPolicy bool
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		sawConfinedPolicy = spec.SandboxPolicy != nil && spec.SandboxPolicy.Mode == sandbox.ModeWorkspaceWrite
		// The nested tool keeps its own (read-only) policy: its approval is
		// rejected and the program observes the rejection rather than a grant.
		_, err := call(spec, "echo", map[string]any{"value": "nested"})
		outcome := "unexpected nested grant"
		if err != nil {
			outcome = "nested approval rejected"
		}
		return printed(outcome), nil
	})
	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		args := escalationArgs("workspace-write", "Write generated source")
		args["timeoutMs"] = 1234.0
		done <- h.runCode(t, "program", runExtras{agent: stub, args: args})
	}()
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the outer approval request never arrived")
	}
	if got := len(h.runtime.runRequests()); got != 0 {
		t.Fatalf("the runtime resolved %d runs before approval", got)
	}
	answer <- userapproval.OutcomeAllowedOnce
	var result tools.ToolExecutionResult
	select {
	case result = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the approved call never settled")
	}
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	mu.Lock()
	gotNames := append([]string(nil), names...)
	mu.Unlock()
	if strings.Join(gotNames, ",") != tools.RunCodeName+",echo" {
		t.Fatalf("approval order = %v", gotNames)
	}
	requests := h.runtime.runRequests()
	if len(requests) != 1 {
		t.Fatalf("run requests = %d, want 1", len(requests))
	}
	if requests[0].TimeoutMs == nil || *requests[0].TimeoutMs != 1234 {
		t.Fatalf("timeoutMs = %v, want 1234", requests[0].TimeoutMs)
	}
	// The escalated policy is per-program: the standing authority is untouched.
	if !sawConfinedPolicy {
		t.Fatal("the escalated policy did not reach the runtime")
	}
	mode, err := h.policyMode(stub.Session())
	if err != nil {
		t.Fatal(err)
	}
	if mode != sandbox.ModeReadOnly {
		t.Fatalf("standing mode = %q, want read-only", mode)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("nested echo ran %v, want no execution under a rejected approval", got)
	}
}

// policyMode resolves the Session's standing mode through the policy service.
func (h *harness) policyMode(s *session.Session) (sandbox.SandboxMode, error) {
	policy, ok := cordis.Get(h.root, sandboxpolicy.Key)
	if !ok || policy == nil {
		return "", nil
	}
	resolved, err := policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: s})
	if err != nil {
		return "", err
	}
	return resolved.Mode, nil
}

// TestDeniedSandboxOutcomeReportsPriorEffectsWithoutAsking ports the
// "reports prior effects after a denial" case: the denial text carries the
// captured output and the escalation hint, the program runs exactly once,
// and no approval is requested implicitly.
func TestDeniedSandboxOutcomeReportsPriorEffectsWithoutAsking(t *testing.T) {
	h := controlledSetup(t, true)
	stub := h.agent(t)
	log := answerApprovals(t, h.root, func(userapproval.ApprovalRequestEvent) userapproval.ApprovalOutcome {
		return userapproval.OutcomeAllowedOnce
	})
	var effects atomic.Int32
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		effects.Add(1)
		return ptcruntime.PtcRunResult{
			Output: []ptcruntime.PtcOutput{{Type: "text", Text: "first effect completed"}},
			Error:  &ptcruntime.PtcRunFailure{Kind: "exception", Message: "access denied"},
			Sandbox: &ptcruntime.PtcRunSandbox{
				Mode: sandbox.ModeReadOnly, Denied: true, Enforcement: "full",
			},
		}, nil
	})
	result := h.runCode(t, "program", runExtras{agent: stub})
	if !result.IsError {
		t.Fatal("a denied program is an error")
	}
	text := contentText(result.Content)
	mustContain(t, text, "first effect completed", "Earlier effects may already have completed")
	if effects.Load() != 1 {
		t.Fatalf("the program ran %d times, want 1", effects.Load())
	}
	if got := len(log.calls()); got != 0 {
		t.Fatalf("approval asked %d times, want 0", got)
	}
}

// TestCallerCancellationMapsEveryReasonToTheToolAbortResult ports the
// TypeScript caller-cancellation matrix: every cancel cause (including none)
// reaches the runtime signal unchanged and yields the native abort result.
func TestCallerCancellationMapsEveryReasonToTheToolAbortResult(t *testing.T) {
	causes := map[string]error{
		"user":     errors.New("user"),
		"hook":     errors.New("policy stopped the turn"),
		"disposed": errors.New("disposed"),
		"none":     nil,
	}
	for name, cause := range causes {
		t.Run(name, func(t *testing.T) {
			h := setup(t, setupOptions{})
			ctx, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(nil) })
			sawCause := make(chan error, 1)
			h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
				cancel(cause)
				sawCause <- context.Cause(spec.Signal)
				return ptcruntime.PtcRunResult{Error: &ptcruntime.PtcRunFailure{Kind: "abort", Message: reasonString(cause)}}, nil
			})
			result := h.runCode(t, "program", runExtras{signal: ctx})
			if !result.IsError {
				t.Fatal("a cancelled run is an error")
			}
			if code := errorCode(result); code != tools.ToolAborted {
				t.Fatalf("code = %q, want %q", code, tools.ToolAborted)
			}
			if got := contentText(result.Content); got != "Error: tool call aborted" {
				t.Fatalf("content = %q", got)
			}
			if result.Error.Info == nil || result.Error.Info.Name != "AbortError" {
				t.Fatalf("info = %+v", result.Error.Info)
			}
			if !contextsMatch(<-sawCause, cause) {
				t.Fatal("the runtime signal reason is not the caller's reason (or a wrapped equivalent)")
			}
		})
	}
}

// contextsMatch compares an observed signal cause with the expected one;
// a nil expectation matches any cancellation (plain abort()).
func contextsMatch(observed, want error) bool {
	if want == nil {
		return observed != nil
	}
	return observed != nil && observed.Error() == want.Error()
}

// TestPostPolicySpillPreviewStaysDurableWithoutAResultPresenter ports the
// spill case: a post-execute accept replaces the durable content with a
// preview, and the definition has no result presenter that could re-expand it.
func TestPostPolicySpillPreviewStaysDurableWithoutAResultPresenter(t *testing.T) {
	h := setup(t, setupOptions{})
	preview := "HEAD\n\n(Omitted 100 bytes. Full formatted result stored at: /tmp/run-code.txt.)\n\nTAIL"
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{
			Output: []ptcruntime.PtcOutput{{Type: "text", Text: "printed"}},
			Value:  json.RawMessage(`"returned"`),
		}, nil
	})
	disposer, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != tools.RunCodeName {
			return next()
		}
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock(preview)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	result := h.runCode(t, "return 1", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	if got := contentText(result.Content); got != preview {
		t.Fatalf("content = %q", got)
	}
	if h.registry.Entry().PresentResult != nil {
		t.Fatal("run_code must not present a result; the durable content is the model-visible one")
	}
}

// TestCanonicalFailureContentStaysDurableWithoutAResultPresenter ports the
// canonical-failure counterpart of the spill case.
func TestCanonicalFailureContentStaysDurableWithoutAResultPresenter(t *testing.T) {
	h := setup(t, setupOptions{})
	h.runtime.setBehavior(func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{
			Output: []ptcruntime.PtcOutput{{Type: "text", Text: "captured before failure"}},
			Error:  &ptcruntime.PtcRunFailure{Kind: "output-limit", Message: "outer output exceeded 8 bytes"},
		}, nil
	})
	result := h.runCode(t, "return 1", runExtras{})
	if !result.IsError {
		t.Fatal("expected a failure")
	}
	want := "Error: code run failed (output-limit): outer output exceeded 8 bytes\nCaptured output:\ncaptured before failure"
	if got := contentText(result.Content); got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	if h.registry.Entry().PresentResult != nil {
		t.Fatal("run_code must not present a result")
	}
}

// TestLogsTheCompleteSubResultContentVerbatim ports the durable log case:
// non-text blocks and long text reach `tool/ptc-dispatch` unchanged.
func TestLogsTheCompleteSubResultContentVerbatim(t *testing.T) {
	h := setup(t, setupOptions{})
	stub := h.agent(t)
	long := strings.Repeat("x", 300)
	definition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, string]{
		Name: "mixed", Description: "Returns mixed content.",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[struct{}, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(struct{}, string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(long), llm.ReasoningBlock("hidden")}
			},
		},
		Execute: func(struct{}, *tools.ToolExecution) (string, error) { return "mixed-value", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "mixed", map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	result := h.runCode(t, "program", runExtras{agent: stub})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	if got := contentText(result.Content); got != "mixed-value" {
		t.Fatalf("content = %q", got)
	}
	var dispatch []map[string]any
	for _, data := range ptcEvents(t, stub, EventPtcDispatch) {
		dispatch = append(dispatch, data)
	}
	if len(dispatch) != 1 {
		t.Fatalf("dispatch events = %d, want 1", len(dispatch))
	}
	blocks, _ := dispatch[0]["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("durable content = %v", dispatch[0]["content"])
	}
	first, _ := blocks[0].(map[string]any)
	second, _ := blocks[1].(map[string]any)
	if first["text"] != long || second["type"] != "reasoning" || second["text"] != "hidden" {
		t.Fatalf("durable content = %v", dispatch[0]["content"])
	}
}

// TestOrderedPreExecuteNeverOverlaps ports "ordered pre-execute never
// overlaps: a slow policy on one call delays the next start": every ordered
// stage (dispatch-start append, prepare, complete) runs in one lane, so a
// slow `tools/pre-execute` policy serializes the starts.
func TestOrderedPreExecuteNeverOverlaps(t *testing.T) {
	h := setup(t, setupOptions{})
	h.registerEcho(t, "safe_read")
	var mu sync.Mutex
	active, peak := 0, 0
	disposer, err := tools.OnPreExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if exec.Name != "safe_read" {
			return next()
		}
		mu.Lock()
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		done := parallel(spec, "safe_read", "a", "b", "c")
		return printed(strings.Join(done(), ",")), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	mu.Lock()
	gotPeak := peak
	mu.Unlock()
	if gotPeak != 1 {
		t.Fatalf("pre-execute overlapped %d policies, want 1 at a time", gotPeak)
	}
}
