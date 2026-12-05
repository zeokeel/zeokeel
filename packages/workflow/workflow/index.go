// Port of DSH packages/workflow/workflow/src/index.ts.
//
// Service Definition for the workflow capability seam. Service Providers
// execute orchestration scripts; observe-only lifecycle events never expose
// run control.

package workflow

import (
	"errors"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the Cordis service name (`ctx.workflowEngine`).
const ServiceName = "workflowEngine"

// Key is the typed handle of the `workflowEngine` service.
var Key = cordis.NewServiceKey[WorkflowEngine](ServiceName)

// The full set of `workflow/*` event names EmitWorkflowEvent dispatches.
const (
	// EventStart: a run started — meta validated, the body about to execute.
	EventStart = "workflow/start"
	// EventPhase: the script entered a phase (`phase(title)`).
	EventPhase = "workflow/phase"
	// EventLog: the script emitted a narration line (`log(message)`).
	EventLog = "workflow/log"
	// EventAgentStart: one `agent()` call established a published child run.
	EventAgentStart = "workflow/agent-start"
	// EventAgentEnd: one `agent()` call settled; exactly once per started call.
	EventAgentEnd = "workflow/agent-end"
	// EventEnd: a run settled (any stop reason).
	EventEnd = "workflow/end"
)

// WorkflowEventName is one of the `workflow/*` event names.
type WorkflowEventName = string

// WorkflowErrorCode is a machine-routable workflow failure code.
type WorkflowErrorCode = string

// Workflow error codes (every one is fatal).
const (
	SCRIPT_PARSE          WorkflowErrorCode = "SCRIPT_PARSE"
	META_INVALID          WorkflowErrorCode = "META_INVALID"
	INVALID_ARGUMENT      WorkflowErrorCode = "INVALID_ARGUMENT"
	UNSUPPORTED_OPTION    WorkflowErrorCode = "UNSUPPORTED_OPTION"
	UNSUPPORTED_SCHEMA    WorkflowErrorCode = "UNSUPPORTED_SCHEMA"
	AGENT_CAP             WorkflowErrorCode = "AGENT_CAP"
	ITEM_CAP              WorkflowErrorCode = "ITEM_CAP"
	AGENT_START           WorkflowErrorCode = "AGENT_START"
	AGENT_RESULT          WorkflowErrorCode = "AGENT_RESULT"
	RESULT_UNSERIALIZABLE WorkflowErrorCode = "RESULT_UNSERIALIZABLE"
	CANCELLED             WorkflowErrorCode = "CANCELLED"
	RUN_FAILED            WorkflowErrorCode = "RUN_FAILED"
)

// WorkflowError is the typed error for workflow-seam failures. Fatal drives
// the combinator discipline: `parallel()`/`pipeline()` re-throw a fatal
// error and reserve the per-item `null` for child-run failures.
type WorkflowError struct {
	*dsherror.HarnessError
	// Fatal reports whether combinators must propagate this error.
	Fatal bool
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *WorkflowError) Unwrap() error { return e.HarnessError }

// NewWorkflowError builds a fatal WorkflowError (DSH default `fatal: true`);
// set Fatal false for an advisory one. cause may be nil.
func NewWorkflowError(message string, code WorkflowErrorCode, cause error) *WorkflowError {
	return &WorkflowError{HarnessError: dsherror.Named("WorkflowError", message, code, cause), Fatal: true}
}

// IsFatalWorkflowError reports whether combinators must re-throw err instead
// of mapping the item to null: true iff err is a WorkflowError whose Fatal
// flag is set.
func IsFatalWorkflowError(err error) bool {
	var workflowError *WorkflowError
	return errors.As(err, &workflowError) && workflowError.Fatal
}

// WorkflowEngine is the workflow Service Definition contract. Invalid
// requests fail before publication; a live run is holder-owned, its result
// never fails, and disposal waits for script and child cleanup. Lifecycle
// listener failures are contained, and `workflow/end` fires exactly once as
// the result settles.
type WorkflowEngine interface {
	// Start parses and executes a workflow script.
	Start(request WorkflowStartRequest) (WorkflowRun, error)
}

// Provide registers engine as `ctx.workflowEngine` on ctx (DSH: the abstract
// constructor's `super(ctx, 'workflowEngine')`).
func Provide(ctx cordis.Context, engine WorkflowEngine) (*cordis.Disposer, error) {
	return ctx.Provide(Key, engine)
}

// emitReport is the dispatcher-side containment of one emit.
type emitReport struct {
	warn func(verb string, failure any)
}

// EmitWorkflowEvent emits a lifecycle event from an engine's ctx while
// containing and logging each listener failure (DSH protected
// `emitWorkflowEvent`). A panicking listener logs "threw"; a returned error
// logs "rejected".
func EmitWorkflowEvent(ctx cordis.Context, name WorkflowEventName, args ...cordis.Value) {
	report := &emitReport{warn: func(verb string, failure any) {
		ctx.Logger().Warn(fmt.Sprintf("workflow: %s listener %s: %s", name, verb, renderListenerError(failure)), nil)
	}}
	ctx.Emit(name, append(append([]cordis.Value{}, args...), report)...)
}

// renderListenerError renders any thrown value without violating listener
// containment: `String(error)`, or a fixed label when even coercion panics.
func renderListenerError(failure any) (text string) {
	defer func() {
		if recover() != nil {
			text = "[unrenderable thrown value]"
		}
	}()
	if err, ok := failure.(error); ok {
		if named, ok := err.(interface{ ErrorName() string }); ok {
			return named.ErrorName() + ": " + err.Error()
		}
		return "Error: " + err.Error()
	}
	return fmt.Sprint(failure)
}

// on registers a contained listener for one `workflow/*` event with n
// payload arguments.
func on(ctx cordis.Context, name WorkflowEventName, n int, call func(args []cordis.Value) error) (*cordis.Disposer, error) {
	return ctx.On(name, func(args []cordis.Value) cordis.EventResult {
		if len(args) < n {
			return cordis.Continue()
		}
		warn := func(verb string, failure any) {
			ctx.Logger().Warn(fmt.Sprintf("workflow: %s listener %s: %s", name, verb, renderListenerError(failure)), nil)
		}
		if len(args) > n {
			if report, ok := args[n].(*emitReport); ok {
				warn = report.warn
			}
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					warn("threw", r)
				}
			}()
			if err := call(args[:n]); err != nil {
				warn("rejected", err)
			}
		}()
		return cordis.Continue()
	})
}

// OnStart registers a `workflow/start` listener.
func OnStart(ctx cordis.Context, listener func(info WorkflowRunInfo) error) (*cordis.Disposer, error) {
	return on(ctx, EventStart, 1, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		return listener(info)
	})
}

// OnPhase registers a `workflow/phase` listener.
func OnPhase(ctx cordis.Context, listener func(info WorkflowRunInfo, title string) error) (*cordis.Disposer, error) {
	return on(ctx, EventPhase, 2, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		title, _ := args[1].(string)
		return listener(info, title)
	})
}

// OnLog registers a `workflow/log` listener.
func OnLog(ctx cordis.Context, listener func(info WorkflowRunInfo, message string) error) (*cordis.Disposer, error) {
	return on(ctx, EventLog, 2, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		message, _ := args[1].(string)
		return listener(info, message)
	})
}

// OnAgentStart registers a `workflow/agent-start` listener.
func OnAgentStart(ctx cordis.Context, listener func(info WorkflowRunInfo, agent WorkflowAgentInfo) error) (*cordis.Disposer, error) {
	return on(ctx, EventAgentStart, 2, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		agent, _ := args[1].(WorkflowAgentInfo)
		return listener(info, agent)
	})
}

// OnAgentEnd registers a `workflow/agent-end` listener.
func OnAgentEnd(ctx cordis.Context, listener func(info WorkflowRunInfo, agent WorkflowAgentEndInfo) error) (*cordis.Disposer, error) {
	return on(ctx, EventAgentEnd, 2, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		agent, _ := args[1].(WorkflowAgentEndInfo)
		return listener(info, agent)
	})
}

// OnEnd registers a `workflow/end` listener.
func OnEnd(ctx cordis.Context, listener func(info WorkflowRunInfo, result WorkflowResultInfo) error) (*cordis.Disposer, error) {
	return on(ctx, EventEnd, 2, func(args []cordis.Value) error {
		info, _ := args[0].(WorkflowRunInfo)
		result, _ := args[1].(WorkflowResultInfo)
		return listener(info, result)
	})
}
