// Port of DSH packages/workflow/workflow/tests/workflow.spec.ts.

package workflow

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type stubEngine struct{ ctx cordis.Context }

func (stubEngine) Start(WorkflowStartRequest) (WorkflowRun, error) {
	return nil, errors.New("not under test")
}

func (e stubEngine) emit(name WorkflowEventName, args ...cordis.Value) {
	EmitWorkflowEvent(e.ctx, name, args...)
}

type stubPlugin struct{}

func (stubPlugin) Name() string { return "stub-workflow-engine" }
func (stubPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := Provide(ctx, stubEngine{ctx})
	return err
}

type logs struct {
	mu    sync.Mutex
	warns []string
}

func (l *logs) Export(record cordis.LogRecord) {
	if record.Level == cordis.LogWarn {
		l.mu.Lock()
		l.warns = append(l.warns, record.Message)
		l.mu.Unlock()
	}
}

func harness(t *testing.T) (cordis.Context, *cordis.Fiber, stubEngine, *logs) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	sink := &logs{}
	if _, err := ctx.LogExporter(sink); err != nil {
		t.Fatal(err)
	}
	fiber, err := ctx.Plugin(stubPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine, ok := ctx.Get(Key)
	if !ok {
		t.Fatal("workflowEngine missing")
	}
	return ctx, fiber, engine.(stubEngine), sink
}

var info = WorkflowRunInfo{ID: "run-1", Meta: WorkflowMeta{Name: "w", Description: "d"}}

func TestWorkflowError(t *testing.T) {
	err := NewWorkflowError("cap hit", AGENT_CAP, nil)
	if err.Code != AGENT_CAP || !err.Fatal || err.Name != "WorkflowError" {
		t.Fatal(err)
	}
	soft := NewWorkflowError("advisory", ITEM_CAP, nil)
	soft.Fatal = false
	if IsFatalWorkflowError(soft) || !IsFatalWorkflowError(NewWorkflowError("x", CANCELLED, nil)) || IsFatalWorkflowError(errors.New("plain")) || IsFatalWorkflowError(nil) {
		t.Fatal("fatality")
	}
}

func TestRegistersAndUnregisters(t *testing.T) {
	ctx, fiber, _, _ := harness(t)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.Get(Key); ok {
		t.Fatal("still registered")
	}
}

func TestEmitDispatchesPayloadTuple(t *testing.T) {
	ctx, _, engine, _ := harness(t)
	var seen []any
	OnLog(ctx, func(i WorkflowRunInfo, message string) error { seen = append(seen, []any{i, message}); return nil })
	OnAgentStart(ctx, func(i WorkflowRunInfo, agent WorkflowAgentInfo) error {
		seen = append(seen, []any{i, agent})
		return nil
	})
	engine.emit(EventStart, info)
	engine.emit(EventLog, info, "hello")
	engine.emit(EventAgentStart, info, WorkflowAgentInfo{Seq: 1, Label: "l", ChildID: "c"})
	engine.emit(EventAgentEnd, info, WorkflowAgentEndInfo{WorkflowAgentInfo{Seq: 1, Label: "l", ChildID: "c"}, AgentCompleted})
	engine.emit(EventEnd, info, WorkflowResultInfo{StopReason: StopCompleted, AgentsStarted: 1})
	want := []any{[]any{info, "hello"}, []any{info, WorkflowAgentInfo{Seq: 1, Label: "l", ChildID: "c"}}}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("%+v", seen)
	}
}

func TestContainsRejectedListener(t *testing.T) {
	ctx, _, engine, sink := harness(t)
	var seen []string
	OnAgentStart(ctx, func(WorkflowRunInfo, WorkflowAgentInfo) error { return errors.New("async observer failed") })
	OnAgentStart(ctx, func(_ WorkflowRunInfo, agent WorkflowAgentInfo) error { seen = append(seen, agent.Label); return nil })
	engine.emit(EventAgentStart, info, WorkflowAgentInfo{Seq: 1, Label: "original", ChildID: "c"})
	if !reflect.DeepEqual(seen, []string{"original"}) || len(sink.warns) != 1 || !strings.Contains(sink.warns[0], "listener rejected") {
		t.Fatalf("%v %v", seen, sink.warns)
	}
}

func TestContainsThrowingListenerPerListener(t *testing.T) {
	ctx, _, engine, sink := harness(t)
	var reached []string
	OnPhase(ctx, func(WorkflowRunInfo, string) error { panic(errors.New("bad listener")) })
	OnPhase(ctx, func(_ WorkflowRunInfo, title string) error { reached = append(reached, title); return nil })
	engine.emit(EventPhase, info, "Scan")
	if !reflect.DeepEqual(reached, []string{"Scan"}) || len(sink.warns) != 1 || !strings.Contains(sink.warns[0], "workflow/phase listener threw") {
		t.Fatalf("%v %v", reached, sink.warns)
	}
}

type trap struct{}

func (trap) Error() string { panic("coercion trap") }

func TestContainmentIsTotal(t *testing.T) {
	ctx, _, engine, sink := harness(t)
	var reached []string
	OnPhase(ctx, func(WorkflowRunInfo, string) error { panic(trap{}) })
	OnPhase(ctx, func(_ WorkflowRunInfo, title string) error { reached = append(reached, title); return nil })
	engine.emit(EventPhase, info, "Scan")
	if !reflect.DeepEqual(reached, []string{"Scan"}) || len(sink.warns) != 1 || !strings.Contains(sink.warns[0], "[unrenderable thrown value]") {
		t.Fatalf("%v %v", reached, sink.warns)
	}
}
