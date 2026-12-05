// Go-only test: DSH's host-side body pre-check (`assertBodyParses`).
//
// DSH compiles the wrapped body in the host process before publishing a run;
// this port hands the same compilation to the user's Node through the PTC
// runtime's optional parse capability (ptc-runtime `ScriptSyntaxChecker`, see
// PARITY.md). The cases mirror DSH's
// `tests/workflow-ptc.spec.ts › lifecycle: parse errors … › start() throws
// synchronously for … an unparseable body (host-side pre-checks)`.

package workflowptc_test

import (
	"errors"
	"sync/atomic"
	"testing"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// syntaxRuntime adds the optional host-side parse capability to a fakeRuntime,
// so Start's synchronous pre-check runs without a Node process.
type syntaxRuntime struct {
	*fakeRuntime
	check func(program, filename string) (*ptcruntime.ScriptParseError, error)
}

// CheckScriptSyntax implements ptcruntime.ScriptSyntaxChecker.
func (s *syntaxRuntime) CheckScriptSyntax(program, filename string) (*ptcruntime.ScriptParseError, error) {
	if s.check == nil {
		return nil, errors.New("no scripted verdict")
	}
	return s.check(program, filename)
}

// unparseable is the verdict a real engine gives DSH's wrapper for `return (((`.
var unparseable = &ptcruntime.ScriptParseError{
	Text: "SyntaxError: Unexpected token '}'", Name: "SyntaxError", Message: "Unexpected token '}'",
}

func TestStartRejectsAnUnparseableBodyBeforeTheRuntimeStarts(t *testing.T) {
	var ran atomic.Bool
	base := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	base.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		ran.Store(true)
		return ptcruntime.PtcRunResult{}, nil
	}
	var program, filename string
	runtimeStub := &syntaxRuntime{fakeRuntime: base}
	runtimeStub.check = func(got, name string) (*ptcruntime.ScriptParseError, error) {
		program, filename = got, name
		return unparseable, nil
	}
	h := mount(t, runtimeStub, &stubProvider{})
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return (((",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "d"},
		Parent: h.parent,
	})
	if err == nil || run != nil {
		t.Fatalf("start = %v, %v", run, err)
	}
	// The compiled program is DSH's wrapper under DSH's filename.
	if program != "(async () => {\nreturn (((\n})()" || filename != "workflow:review" {
		t.Fatalf("check = %q, %q", program, filename)
	}
	// The error DSH throws: a fatal WorkflowError whose code is SCRIPT_PARSE,
	// whose message interpolates `String(error)`, and whose cause is the
	// engine's SyntaxError.
	workflowError, ok := err.(*workflow.WorkflowError)
	if !ok || workflowError.Name != "WorkflowError" || workflowError.Code != workflow.SCRIPT_PARSE || !workflowError.Fatal {
		t.Fatalf("error = %#v", err)
	}
	if want := "workflow script does not parse: SyntaxError: Unexpected token '}'"; err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	named, ok := workflowError.Cause.(interface{ ErrorName() string })
	if !ok || named.ErrorName() != "SyntaxError" || workflowError.Cause.Error() != "Unexpected token '}'" {
		t.Fatalf("cause = %v", workflowError.Cause)
	}
	// Nothing ran and no run was published.
	if ran.Load() {
		t.Fatal("the runtime must not start for a body that does not parse")
	}
	h.eventsMu.Lock()
	started := h.starts
	h.eventsMu.Unlock()
	if started != 0 {
		t.Fatalf("workflow/start fired %d times", started)
	}
}

func TestStartPublishesARunWhenTheBodyParses(t *testing.T) {
	base := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	base.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{Value: map[string]any{
			"value": map[string]any{"ok": true}, "stopReason": "completed", "agentsStarted": 0.0,
		}}, nil
	}
	var checks atomic.Int32
	runtimeStub := &syntaxRuntime{fakeRuntime: base}
	runtimeStub.check = func(string, string) (*ptcruntime.ScriptParseError, error) {
		checks.Add(1)
		return nil, nil
	}
	h := mount(t, runtimeStub, &stubProvider{})
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return { ok: true }",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "d"},
		Parent: h.parent,
	})
	if err != nil || run == nil {
		t.Fatalf("start = %v, %v", run, err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if value, _ := result.Value.(map[string]any); value["ok"] != true {
		t.Fatalf("value = %v", result.Value)
	}
	if checks.Load() != 1 {
		t.Fatalf("the body was checked %d times", checks.Load())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

func TestStartDefersToTheRuntimeUnavailablePathWhenTheCheckCannotRun(t *testing.T) {
	// Without a usable Node the check has no verdict (D9): the run is still
	// published and reports the runtime-unavailable path, exactly as before.
	base := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	base.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{}, ptcruntime.NewPtcRuntimeError(
			"ptc-runtime-node: the Node.js runtime is unavailable: node was not found on PATH",
			ptcruntime.PTC_RUNTIME_UNAVAILABLE, nil)
	}
	runtimeStub := &syntaxRuntime{fakeRuntime: base}
	runtimeStub.check = func(string, string) (*ptcruntime.ScriptParseError, error) {
		return nil, errors.New("ptc-runtime-node: the Node.js runtime is unavailable")
	}
	h := mount(t, runtimeStub, &stubProvider{})
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return (((",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "d"},
		Parent: h.parent,
	})
	if err != nil || run == nil {
		t.Fatalf("a check that cannot run must not reject the start: %v, %v", run, err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopError {
		t.Fatalf("result = %+v", result)
	}
	if want := "ptc-runtime-node: the Node.js runtime is unavailable: node was not found on PATH"; result.Error != want {
		t.Fatalf("error = %q, want %q", result.Error, want)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

func TestStartKeepsTheGuestReportWithoutTheParseCapability(t *testing.T) {
	// A runtime that cannot compile host-side leaves the verdict to the guest,
	// which compiles the same wrapper and reports SCRIPT_PARSE as its result.
	base := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	base.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{Value: map[string]any{
			"value":         nil,
			"stopReason":    "error",
			"error":         "workflow script does not parse: SyntaxError: Unexpected token '}'",
			"errorCode":     "SCRIPT_PARSE",
			"agentsStarted": 0.0,
		}}, nil
	}
	h := mount(t, base, &stubProvider{})
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return (((",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "d"},
		Parent: h.parent,
	})
	if err != nil || run == nil {
		t.Fatalf("start = %v, %v", run, err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopError || result.ErrorCode != workflow.SCRIPT_PARSE {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}
