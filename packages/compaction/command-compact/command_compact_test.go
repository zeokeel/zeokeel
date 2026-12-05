// Port of DSH packages/compaction/command-compact/tests/command-compact.spec.ts
// and the registration case of tests/loader-composition.spec.ts.

package commandcompact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

var stubResult = compaction.CompactionResult{
	CompactionID:       "command-compact-test",
	StartSeq:           1,
	SummarySeq:         2,
	EndSeq:             3,
	Summary:            []llm.ContentBlock{llm.TextBlock("summary")},
	ShadowedRange:      compaction.ShadowedRange{Start: 1, End: 7},
	ShadowedSeqs:       []session.SessionSeq{1, 3, 7},
	ShadowedTokenCount: 42,
}

type compactCall struct {
	session *session.Session
	signal  context.Context
}

// stubEngine is the spec's StubCompactionEngine.
type stubEngine struct {
	mu        sync.Mutex
	result    *compaction.CompactionResult
	failure   error
	operation func() (*compaction.CompactionResult, error)
	calls     []compactCall
}

func (*stubEngine) CompactIfNeeded(compaction.CompactionAgentContext, compaction.CompactionTrigger, context.Context) (*compaction.CompactionResult, error) {
	return nil, nil
}

func (*stubEngine) CompactRegion(session.SessionSeq, session.SessionSeq, compaction.CompactionAgentContext, context.Context) (compaction.CompactionResult, error) {
	return stubResult, nil
}

func (e *stubEngine) CompactNow(agent compaction.ManualCompactAgentContext, signal context.Context, sourceCommandID commands.CommandId) (*compaction.CompactionResult, error) {
	e.mu.Lock()
	e.calls = append(e.calls, compactCall{agent.Session, signal})
	operation, failure, result := e.operation, e.failure, e.result
	e.mu.Unlock()
	if operation != nil {
		return operation()
	}
	if failure != nil {
		return nil, failure
	}
	if result == nil {
		return nil, nil
	}
	s := agent.Session
	ids := func(data map[string]any) map[string]any {
		data["compactionId"] = string(result.CompactionID)
		if sourceCommandID != "" {
			data["sourceCommandId"] = string(sourceCommandID)
		}
		return data
	}
	must(s.Append(compaction.EventStart, ids(map[string]any{"turn": nil}), nil))
	must(s.Append(compaction.EventSummary, compaction.SummaryData{
		CompactionID: result.CompactionID, SourceCommandID: sourceCommandID, Summary: result.Summary,
		ShadowedRange: result.ShadowedRange, ShadowedSeqs: result.ShadowedSeqs, ShadowedTokenCount: result.ShadowedTokenCount,
		Provider: "command-test", Model: "command-test",
	}, nil))
	must(s.Append(compaction.EventEnd, ids(map[string]any{"turn": nil}), nil))
	out := *result
	out.SourceCommandID = sourceCommandID
	return &out, nil
}

type harness struct {
	root    cordis.Context
	engine  *stubEngine
	agent   *agenttest.Stub
	session *session.Session
	fiber   *cordis.Fiber
	runtime *commands.CommandRuntime
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	result := stubResult
	h := &harness{root: root, engine: &stubEngine{result: &result}}
	must(root.Plugin(&commands.Plugin{}, nil))
	must(root.Plugin(sessionprojection.Plugin{}, nil))
	must(root.Plugin(&coreagent.Plugin{}, nil))
	must(root.Plugin(session.Plugin{}, nil))
	must(root.Provide(compaction.Key, compaction.CompactionEngine(h.engine)))
	h.fiber = must(root.Plugin(&Plugin{}, nil))
	if h.fiber.State() != cordis.Active {
		t.Fatal(h.fiber.Error())
	}
	sessions, _ := root.Get(session.Key)
	h.session = must(sessions.Create(root, "command-compact", nil))
	h.agent = agenttest.WithSession(root, h.session)
	h.runtime, _ = root.Get(commands.Key)
	return h
}

func (h *harness) run(suffix string, signal context.Context) (*commands.CommandExecution, error) {
	if signal == nil {
		signal = context.Background()
	}
	execution, err := h.runtime.Execute(signal, h.agent, "/compact"+suffix, nil)
	if err == nil && execution == nil {
		panic("compact command was not registered")
	}
	return execution, err
}

// expectLastLifecycle asserts the executor-owned lifecycle pair and absence
// from model history.
func (h *harness) expectLastLifecycle(t *testing.T, args string, outcome commands.CommandResult) commands.CommandId {
	t.Helper()
	var lifecycle []session.SessionEvent
	for _, event := range h.session.Events() {
		if event.Type == commands.EventCommandRun || event.Type == commands.EventCommandDone {
			lifecycle = append(lifecycle, event)
		}
	}
	if len(lifecycle) < 2 {
		t.Fatalf("expected command lifecycle pair, got %d", len(lifecycle))
	}
	lifecycle = lifecycle[len(lifecycle)-2:]
	var run commands.CommandRunData
	var done commands.CommandDoneData
	if lifecycle[0].Type != commands.EventCommandRun || lifecycle[1].Type != commands.EventCommandDone {
		t.Fatalf("expected command lifecycle pair, got %s,%s", lifecycle[0].Type, lifecycle[1].Type)
	}
	_ = lifecycle[0].DecodeData(&run)
	_ = lifecycle[1].DecodeData(&done)
	if run.Name != "compact" || run.Args == nil || *run.Args != args || run.Source.Kind != "user" {
		t.Fatalf("run %+v", run)
	}
	want := commands.CommandDoneData{CommandID: run.CommandID, Kind: outcome.Kind, Text: outcome.Text, SourceEventSeq: outcome.SourceEventSeq}
	if !reflect.DeepEqual(done, want) {
		t.Fatalf("done %s want %s", must(sf.MarshalJS(lifecycle[1].Data)), fmt.Sprint(want))
	}
	if nodes := h.session.Surface().Nodes(); len(nodes) != 0 {
		t.Fatal(nodes)
	}
	if messages := must(h.session.DeriveMessages()); len(messages) != 0 {
		t.Fatal(messages)
	}
	return run.CommandID
}

func text(value string) *string { return &value }

func TestRegistersOneArgumentFreeCommandAndDisposesIt(t *testing.T) {
	h := newHarness(t)
	if (&Plugin{}).Name() != "command-compact" || !reflect.DeepEqual((&Plugin{}).Inject(), []string{"commands", "compaction"}) {
		t.Fatal("exports")
	}
	found := false
	for _, descriptor := range h.runtime.List(h.agent) {
		if reflect.DeepEqual(descriptor, commands.CommandDescriptor{
			DefinitionID: "@deepseek-ai/dsh-command-compact", Name: "compact", Description: "Compact older conversation history",
		}) {
			found = true
		}
	}
	if !found {
		t.Fatal(h.runtime.List(h.agent))
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.runtime.Find(h.agent, "compact"); ok {
		t.Fatal("compact survived disposal")
	}
}

func TestReportsSuccessAndForwardsTargetAndSignal(t *testing.T) {
	h := newHarness(t)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	execution := must(h.run("", signal))
	seq := stubResult.SummarySeq
	want := commands.CommandResult{Kind: commands.KindSuccess, Text: text("Compacted 3 history items (~42 tokens)."), SourceEventSeq: &seq}
	if !reflect.DeepEqual(execution.Result, want) {
		t.Fatalf("%+v", execution.Result)
	}
	if execution.CommandID != h.expectLastLifecycle(t, "", execution.Result) {
		t.Fatal("command id")
	}
	if len(h.engine.calls) != 1 || h.engine.calls[0].session != h.session || h.engine.calls[0].signal != signal {
		t.Fatalf("%+v", h.engine.calls)
	}
}

func TestReturnsNoHistoryAndArgumentRejection(t *testing.T) {
	h := newHarness(t)
	h.engine.result = nil
	empty := must(h.run("", nil))
	if !reflect.DeepEqual(empty.Result, commands.Success("No compactable history yet.")) {
		t.Fatalf("%+v", empty.Result)
	}
	if empty.CommandID != h.expectLastLifecycle(t, "", empty.Result) {
		t.Fatal("id")
	}
	rejected := must(h.run(" now", nil))
	if !reflect.DeepEqual(rejected.Result, commands.Failure("Usage: /compact (no arguments)")) {
		t.Fatalf("%+v", rejected.Result)
	}
	if rejected.CommandID != h.expectLastLifecycle(t, " now", rejected.Result) {
		t.Fatal("id")
	}
	if len(h.engine.calls) != 1 {
		t.Fatal(len(h.engine.calls))
	}
}

func TestMapsExpectedFailuresToDirectErrors(t *testing.T) {
	for _, row := range []struct {
		code compaction.ManualCompactionErrorCode
		text string
	}{
		{compaction.ErrBusy, "Compaction is unavailable because this process has an active compaction, or the agent is not idle."},
		{compaction.ErrCancelled, "Compaction cancelled."},
		{compaction.ErrChanged, "The history selected for compaction changed before it could be replaced. The attempt is recorded in the session log."},
		{compaction.ErrSummary, "Compaction could not produce a useful summary. The attempt is recorded in the session log."},
		{compaction.ErrCommit, "Compaction did not finish cleanly; some session history may have changed. Inspect the current session state before retrying."},
		{compaction.ErrPersistence, "Compaction finished, but the session could not be saved."},
	} {
		t.Run(string(row.code), func(t *testing.T) {
			h := newHarness(t)
			h.engine.failure = compaction.NewManualCompactionError(row.code, "backend detail", nil)
			execution := must(h.run("", nil))
			if !reflect.DeepEqual(execution.Result, commands.Failure(row.text)) {
				t.Fatalf("%+v", execution.Result)
			}
			if execution.CommandID != h.expectLastLifecycle(t, "", execution.Result) {
				t.Fatal("id")
			}
		})
	}
}

func TestPreservesCancellationAndUnexpectedFailures(t *testing.T) {
	cancelled := newHarness(t)
	signal, cancel := context.WithCancelCause(context.Background())
	abort := errors.New("operator cancelled")
	cancelled.engine.operation = func() (*compaction.CompactionResult, error) {
		cancel(abort)
		return nil, compaction.NewManualCompactionError(compaction.ErrSummary, "late failure", nil)
	}
	if _, err := cancelled.run("", signal); err != abort {
		t.Fatal(err)
	}
	cancelled.expectLastLifecycle(t, "", commands.Failure(abort.Error()))

	unexpected := newHarness(t)
	bug := errors.New("unexpected backend bug")
	unexpected.engine.failure = bug
	if _, err := unexpected.run("", nil); err != bug {
		t.Fatal(err)
	}
	unexpected.expectLastLifecycle(t, "", commands.Failure(bug.Error()))
}

func TestDrainsAnAbortedHandlerBeforePluginDisposalSettles(t *testing.T) {
	h := newHarness(t)
	signal, cancel := context.WithCancelCause(context.Background())
	abort := errors.New("operator cancelled")
	started, allowClose, closed, allowFlush, flushed := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	h.engine.operation = func() (*compaction.CompactionResult, error) {
		close(started)
		<-allowClose
		close(closed)
		<-allowFlush
		close(flushed)
		return nil, abort
	}
	executed := make(chan error, 1)
	go func() { _, err := h.run("", signal); executed <- err }()
	<-started
	cancel(abort)
	if err := <-executed; err != abort {
		t.Fatal(err)
	}
	disposed := make(chan struct{})
	go func() { _ = h.fiber.Dispose(); close(disposed) }()
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := h.runtime.Find(h.agent, "compact"); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command was not unregistered")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-disposed:
		t.Fatal("disposal settled before the handler drained")
	case <-time.After(20 * time.Millisecond):
	}
	close(allowClose)
	<-closed
	select {
	case <-disposed:
		t.Fatal("disposal settled before the handler drained")
	case <-time.After(20 * time.Millisecond):
	}
	close(allowFlush)
	<-flushed
	select {
	case <-disposed:
	case <-time.After(5 * time.Second):
		t.Fatal("disposal never settled")
	}
}
