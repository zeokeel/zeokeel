// Port of DSH packages/session/session-checkpoint-policy/tests/session-checkpoint-policy.spec.ts.
//
// DSH's `{ session } as Agent` doubles become internal/agenttest stubs over
// live Sessions; `agentEvents(ctx, agent).waterfall('agent/pre-step', ...)`
// is coreagent.Waterfall over coreagent.AgentEvents.

package sessioncheckpointpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// testPersistence only satisfies the injected service: the policy flushes
// through the sessions store, so no handle is ever opened.
type testPersistence struct{}

func (testPersistence) Create(context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("not used")
}

func (testPersistence) Open(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	return nil, errors.New("not used")
}

func (testPersistence) Flush(context.Context) error { return nil }

func (testPersistence) Stat(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

func (testPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	return nil, nil
}

// recorder is a concurrency-safe ordered log.
type recorder struct {
	mu    sync.Mutex
	order []string
}

func (r *recorder) push(entry string) {
	r.mu.Lock()
	r.order = append(r.order, entry)
	r.mu.Unlock()
}

func (r *recorder) get() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.order)
}

// recordingAdapter records its dispatch and finishes immediately.
type recordingAdapter struct{ order *recorder }

func (a recordingAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.order.push("adapter")
		yield(llm.FinishChunk(llm.FinishReason{Kind: "stop"}, nil), nil)
	}
}

type world struct {
	root     cordis.Context
	sessions *session.SessionStore
	llm      *llm.LlmRuntime
	tools    *tools.ToolsService
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, nil)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
	}
	return fiber
}

// spine mounts every dependency but the policy.
func spine(t *testing.T) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{})
	runtime := llm.NewLlmRuntime(root)
	if _, err := root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	mount(t, root, sp.Plugin{})
	if fiber, err := root.Plugin(&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}); err != nil || fiber.State() != cordis.Active {
		t.Fatal(err)
	}
	mount(t, root, &tools.Plugin{})
	mount(t, root, toolregistrynative.Plugin{})
	if _, err := root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(testPersistence{})); err != nil {
		t.Fatal(err)
	}
	sessions, _ := cordis.Get(root, session.Key)
	svc, _ := cordis.Get(root, tools.Key)
	return &world{root: root, sessions: sessions, llm: runtime, tools: svc}
}

func setup(t *testing.T) *world {
	t.Helper()
	w := spine(t)
	mount(t, w.root, &Plugin{})
	return w
}

func (w *world) session(t *testing.T, id string) *session.Session {
	t.Helper()
	s, err := w.sessions.Create(w.root, session.SessionID(id), nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (w *world) adapter(t *testing.T, order *recorder) {
	t.Helper()
	if _, err := w.llm.RegisterAdapter(w.root, []string{"mock"}, recordingAdapter{order}); err != nil {
		t.Fatal(err)
	}
}

func (w *world) onFlush(t *testing.T, listener func(s *session.Session) error) {
	t.Helper()
	if _, err := session.OnFlush(w.root, func(_ context.Context, s *session.Session) error { return listener(s) }); err != nil {
		t.Fatal(err)
	}
}

func drain(stream llm.ChunkStream) error {
	for _, err := range stream {
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *world) stream(sessionID string) error {
	return drain(w.llm.Stream(&llm.GenerateOptions{Provider: "mock", Model: "mock", Messages: []llm.Message{}, SessionID: sessionID}))
}

// writeTool is the `write` side-effect tool (output schema null).
func (w *world) writeTool(t *testing.T, name string, execute func()) {
	t.Helper()
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, any]{
		Name: name, Description: "side effect", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, any]{
			Schema: tools.ValueSchemaSpec{Type: "null"},
			Render: func(map[string]any, any) []llm.ContentBlock { return []llm.ContentBlock{} },
		},
		Execute: func(map[string]any, *tools.ToolExecution) (any, error) { execute(); return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.tools.Register(w.root, tool); err != nil {
		t.Fatal(err)
	}
}

// execute is DSH executeToolFixture: one call through the real pipeline.
func (w *world) execute(input tools.ToolExecutionInput) tools.ToolExecutionResult {
	pipeline, err := tools.NewToolExecutionPipeline(w.root, tools.ToolExecutionSource{
		Get: func(name string, viewing any, _ *tools.ToolStep) (*tools.ToolDefinition, error) {
			return w.tools.Get(name, viewing)
		},
	})
	if err != nil {
		panic(err)
	}
	if input.Signal == nil {
		input.Signal = context.Background()
	}
	if input.Arguments == nil {
		input.Arguments = json.RawMessage(`{}`)
	}
	prepared := pipeline.Prepare(input)
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// gatedFlush installs a flush listener that records start/end around a
// gate and reports entry.
func (w *world) gatedFlush(t *testing.T, order *recorder) (entered chan struct{}, release func()) {
	t.Helper()
	entered = make(chan struct{}, 1)
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	w.onFlush(t, func(*session.Session) error {
		order.push("flush:start")
		entered <- struct{}{}
		<-gate
		order.push("flush:end")
		return nil
	})
	return entered, release
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
}

func TestAwaitsTheLiveSessionCheckpointBeforeConstructingTheDownstreamStream(t *testing.T) {
	w := setup(t)
	s := w.session(t, "request-checkpoint")
	if _, err := s.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	order := &recorder{}
	entered, release := w.gatedFlush(t, order)
	w.adapter(t, order)
	done := make(chan error, 1)
	go func() { done <- w.stream(string(s.ID())) }()
	await(t, entered)
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start"}) {
		t.Fatal(got)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start", "flush:end", "adapter"}) {
		t.Fatal(got)
	}
}

func TestDelegatesARequestWithoutALiveSessionWithoutCheckpointing(t *testing.T) {
	w := setup(t)
	order := &recorder{}
	w.onFlush(t, func(*session.Session) error { order.push("flush"); return nil })
	w.adapter(t, order)
	if err := w.stream(""); err != nil {
		t.Fatal(err)
	}
	if got := order.get(); !reflect.DeepEqual(got, []string{"adapter"}) {
		t.Fatal(got)
	}
}

func TestDelegatesAnAlreadyDetachedSessionIDWithoutCheckpointing(t *testing.T) {
	w := setup(t)
	order := &recorder{}
	w.onFlush(t, func(*session.Session) error { order.push("flush"); return nil })
	w.adapter(t, order)
	if err := w.stream("detached"); err != nil {
		t.Fatal(err)
	}
	if got := order.get(); !reflect.DeepEqual(got, []string{"adapter"}) {
		t.Fatal(got)
	}
}

func TestDoesNotDispatchTheAdapterWhenTheCheckpointRejects(t *testing.T) {
	w := setup(t)
	s := w.session(t, "request-failure")
	order := &recorder{}
	w.onFlush(t, func(*session.Session) error { return errors.New("disk unavailable") })
	w.adapter(t, order)
	if err := w.stream(string(s.ID())); err == nil || err.Error() != "disk unavailable" {
		t.Fatal(err)
	}
	if got := order.get(); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestAwaitsTheCheckpointBeforeATopLevelToolBody(t *testing.T) {
	w := setup(t)
	agent := agenttest.WithSession(w.root, w.session(t, "tool-checkpoint"))
	order := &recorder{}
	entered, release := w.gatedFlush(t, order)
	w.writeTool(t, "write", func() { order.push("tool") })
	done := make(chan tools.ToolExecutionResult, 1)
	go func() { done <- w.execute(tools.ToolExecutionInput{CallID: "write-1", Name: "write", Agent: agent}) }()
	await(t, entered)
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start"}) {
		t.Fatal(got)
	}
	release()
	if result := <-done; result.IsError {
		t.Fatalf("%+v", result)
	}
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start", "flush:end", "tool"}) {
		t.Fatal(got)
	}
}

func TestDoesNotDispatchWhenCancellationLandsDuringTheToolCheckpoint(t *testing.T) {
	w := setup(t)
	agent := agenttest.WithSession(w.root, w.session(t, "tool-checkpoint-cancel"))
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	order := &recorder{}
	entered, release := w.gatedFlush(t, order)
	w.writeTool(t, "write", func() { order.push("tool") })
	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		done <- w.execute(tools.ToolExecutionInput{CallID: "write-cancelled", Name: "write", Agent: agent, Signal: signal})
	}()
	await(t, entered)
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start"}) {
		t.Fatal(got)
	}
	cancel()
	release()
	result := <-done
	want := &tools.ToolFailure{Message: "tool call aborted before dispatch", Info: &tools.ToolErrorInfo{Name: "AbortError", Code: tools.ToolAbortedBeforeDispatch}}
	if !result.IsError || !reflect.DeepEqual(result.Error, want) || result.Value != nil || len(result.AdditionalContexts) != 0 ||
		!reflect.DeepEqual(result.Content, []llm.ContentBlock{llm.TextBlock("Error: tool call aborted before dispatch")}) {
		t.Fatalf("%+v", result)
	}
	if got := order.get(); !reflect.DeepEqual(got, []string{"flush:start", "flush:end"}) {
		t.Fatal(got)
	}
}

func TestTurnsARejectedCheckpointIntoAnErrorResultWithoutRunningTheToolBody(t *testing.T) {
	w := setup(t)
	agent := agenttest.WithSession(w.root, w.session(t, "tool-failure"))
	ran := false
	w.onFlush(t, func(*session.Session) error { return errors.New("disk unavailable") })
	w.writeTool(t, "write", func() { ran = true })
	result := w.execute(tools.ToolExecutionInput{CallID: "write-2", Name: "write", Agent: agent})
	if !result.IsError || !reflect.DeepEqual(result.Content, []llm.ContentBlock{llm.TextBlock("Error: disk unavailable")}) {
		t.Fatalf("%+v", result)
	}
	if ran {
		t.Fatal("the tool body ran")
	}
}

func TestReusesTheOuterCheckpointForANestedToolDispatch(t *testing.T) {
	w := setup(t)
	agent := agenttest.WithSession(w.root, w.session(t, "nested-tool"))
	var flushes int
	var mu sync.Mutex
	w.onFlush(t, func(*session.Session) error { mu.Lock(); flushes++; mu.Unlock(); return nil })
	w.writeTool(t, "nested", func() {})
	// DSH passes a foreign `parent` symbol; Go tokens are minted by the
	// pipeline, so the nested call runs inside an agent-less outer call.
	var nested tools.ToolExecutionResult
	outer, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, any]{
		Name: "outer", Description: "outer", Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, any]{
			Schema: tools.ValueSchemaSpec{Type: "null"},
			Render: func(map[string]any, any) []llm.ContentBlock { return []llm.ContentBlock{} },
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (any, error) {
			nested = w.execute(tools.ToolExecutionInput{CallID: "nested-1", Name: "nested", Agent: agent, Parent: exec.Token, Signal: exec.Signal})
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.tools.Register(w.root, outer); err != nil {
		t.Fatal(err)
	}
	if result := w.execute(tools.ToolExecutionInput{CallID: "outer-1", Name: "outer"}); result.IsError || nested.IsError {
		t.Fatalf("%+v %+v", result, nested)
	}
	mu.Lock()
	defer mu.Unlock()
	if flushes != 0 {
		t.Fatal(flushes)
	}
}

func TestCheckpointsDuringPreStepProcessing(t *testing.T) {
	w := setup(t)
	s := w.session(t, "post-step")
	agent := agenttest.WithSession(w.root, s)
	flushed := &recorder{}
	w.onFlush(t, func(current *session.Session) error { flushed.push(string(current.ID())); return nil })
	_, err := coreagent.Waterfall(coreagent.AgentEvents(w.root, agent, nil), context.Background(), coreagent.EventPreStep,
		coreagent.PreStepPayload{ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}, Messages: []llm.Message{}, Turn: 1, Step: 1},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if got := flushed.get(); !reflect.DeepEqual(got, []string{string(s.ID())}) {
		t.Fatal(got)
	}
}

func TestRemovesItsWrappersWhenTheOwningFiberIsDisposed(t *testing.T) {
	w := spine(t)
	s := w.session(t, "disposed-policy")
	flushes := &recorder{}
	w.onFlush(t, func(*session.Session) error { flushes.push("flush"); return nil })
	w.adapter(t, &recorder{})
	fiber := mount(t, w.root, &Plugin{})
	if err := w.stream(string(s.ID())); err != nil {
		t.Fatal(err)
	}
	if got := len(flushes.get()); got != 1 {
		t.Fatal(got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := w.stream(string(s.ID())); err != nil {
		t.Fatal(err)
	}
	if got := len(flushes.get()); got != 1 {
		t.Fatal(got)
	}
}

func TestKeepsTheLoaderPluginShape(t *testing.T) {
	plugin := &Plugin{}
	if plugin.Name() != "session-checkpoint-policy" || !reflect.DeepEqual(plugin.Inject(), []string{"llm", "sessionPersistence", "sessions", "tools"}) {
		t.Fatal(plugin.Name(), plugin.Inject())
	}
}
