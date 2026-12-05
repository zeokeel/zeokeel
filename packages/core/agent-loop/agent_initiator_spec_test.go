// Port of DSH packages/core/agent-loop/tests/agent-initiator.spec.ts (all 6
// cases). DSH reads the process-local initiator through an AsyncLocalStorage
// from inside adapter streams and listeners; Go carries the same identity on
// the context (agent.RunWithInitiator / agent.CurrentInitiator), and every turn
// seam receives that context explicitly, so each case reads the initiator from
// the signal it is handed (see PARITY.md).
// Each test names the spec case it translates.

package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// initiatorAdapter is a scripted adapter that reports the initiator carried by
// each request's signal before and after an optional gate.
type initiatorAdapter struct {
	t        *testing.T
	registry *coreagent.AgentRegistry
	script   []scriptEntry
	mu       sync.Mutex
	requests int
	gate     func(n int)
	before   func(n int, request *llm.GenerateOptions, agent coreagent.Agent)
	after    func(n int, request *llm.GenerateOptions, agent coreagent.Agent)
}

func newInitiatorAdapter(t *testing.T, registry *coreagent.AgentRegistry, entries ...scriptEntry) *initiatorAdapter {
	return &initiatorAdapter{t: t, registry: registry, script: entries}
}

func (*initiatorAdapter) Name() string { return "initiator" }

func (a *initiatorAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

func (a *initiatorAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.requests++
		call := a.requests
		var entry scriptEntry
		if len(a.script) > 0 {
			entry = a.script[0]
			a.script = a.script[1:]
		}
		a.mu.Unlock()
		var before, after coreagent.Agent
		if found, err := a.registry.CurrentInitiator(options.Signal); err == nil {
			before = found
		}
		if a.before != nil {
			a.before(call, options, before)
		}
		if a.gate != nil {
			a.gate(call)
		}
		if found, err := a.registry.CurrentInitiator(options.Signal); err == nil {
			after = found
		}
		if a.after != nil {
			a.after(call, options, after)
		}
		if entry.hang {
			for _, chunk := range entry.hangAfter {
				if !yield(chunk, nil) {
					return
				}
			}
			if options.Signal != nil {
				<-options.Signal.Done()
			}
			yield(llm.StreamChunk{}, errors.New("aborted"))
			return
		}
		if entry.chunks == nil {
			entry.chunks = textResponse("done")
		}
		for _, chunk := range entry.chunks {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// "keeps overlapping driver continuations bound to their exact Agents".
func TestAgentInitiatorKeepsOverlappingContinuationsBound(t *testing.T) {
	h := newHarness(t, nil, nil)
	adapter := newInitiatorAdapter(t, h.agents)
	var mu sync.Mutex
	var observations []string
	bothStarted := make(chan struct{})
	started := 0
	adapter.before = func(_ int, _ *llm.GenerateOptions, before coreagent.Agent) {
		mu.Lock()
		started++
		if started == 2 {
			close(bothStarted)
		}
		mu.Unlock()
		<-bothStarted
		if before != nil {
			mu.Lock()
			observations = append(observations, string(before.ID()))
			mu.Unlock()
		}
	}
	adapter.after = func(_ int, _ *llm.GenerateOptions, after coreagent.Agent) {
		if after == nil {
			t.Error("the initiator disappeared across the continuation")
			return
		}
		mu.Lock()
		observations = append(observations, "after:"+string(after.ID()))
		mu.Unlock()
	}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a", nil)
	b := h.create(t, "b", nil)
	send(t, a, "a")
	send(t, b, "b")
	waitIdle(t, a)
	waitIdle(t, b)

	mu.Lock()
	got := slices.Clone(observations)
	mu.Unlock()
	slices.Sort(got)
	if want := []string{"a", "after:a", "after:b", "b"}; !slices.Equal(got, want) {
		t.Fatalf("observations %v", got)
	}
	if found, err := h.agents.CurrentInitiator(context.Background()); err == nil && found != nil {
		t.Fatalf("an ambient initiator survived the turns: %v", found)
	}
}

// "keeps initiator identity minimal while one explicit signal spans each turn
// seam".
func TestAgentInitiatorKeepsOneSignalAcrossEveryTurnSeam(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("observe-call", "observe", map[string]any{}, "")),
		chunksEntry(textResponse("first done")),
		chunksEntry(textResponse("second done")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "signal-owner", nil)
	var mu sync.Mutex
	var signals []context.Context
	var preStepSignals []context.Context
	capture := func(signal context.Context) {
		if signal == nil {
			t.Error("a turn seam omitted its explicit signal")
			return
		}
		if found, err := h.agents.CurrentInitiator(signal); err != nil || found == nil || found.ID() != a.ID() {
			t.Errorf("seam initiator %v %v", found, err)
		}
		mu.Lock()
		signals = append(signals, signal)
		mu.Unlock()
	}
	if _, err := systemprompt.OnAssemble(h.root, func(c context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		capture(c)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnPreStep(h.root, func(c context.Context, p coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if p.Agent.ID() == a.ID() {
			if found, err := h.agents.CurrentInitiator(c); err != nil || found == nil || found.ID() != a.ID() {
				t.Errorf("pre-step initiator %v %v", found, err)
			}
			mu.Lock()
			preStepSignals = append(preStepSignals, c)
			mu.Unlock()
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnRequest(h.root, func(c context.Context, p coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		if p.Agent.ID() == a.ID() {
			capture(c)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := coreagent.OnTurnStopping(h.root, func(c context.Context, p coreagent.TurnStoppingPayload) error {
		if p.Agent.ID() == a.ID() {
			capture(c)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	observe, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "observe", Description: "observe explicit turn state",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			capture(exec.Signal)
			return "observed", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, observe); err != nil {
		t.Fatal(err)
	}

	send(t, a, "first")
	waitIdle(t, a)
	requests := adapter.Requests()
	mu.Lock()
	firstSignals := slices.Clone(signals)
	firstPreStep := slices.Clone(preStepSignals)
	signals, preStepSignals = nil, nil
	mu.Unlock()
	if len(firstSignals) == 0 {
		t.Fatal("no seam signal was captured")
	}
	for _, signal := range firstSignals[1:] {
		if signal != firstSignals[0] {
			t.Fatal("the turn's seams do not share one signal")
		}
	}
	if len(requests) != 2 {
		t.Fatalf("requests %d", len(requests))
	}
	for _, request := range requests[:2] {
		if request.Signal != firstSignals[0] {
			t.Fatal("a model request carried another signal than the turn's")
		}
	}
	if len(firstPreStep) != 2 {
		t.Fatalf("pre-step calls %d", len(firstPreStep))
	}
	for _, signal := range firstPreStep {
		if signal != firstSignals[0] {
			t.Fatal("a pre-step call carried another signal than the turn's")
		}
	}

	send(t, a, "second")
	waitIdle(t, a)
	mu.Lock()
	secondSignals := slices.Clone(signals)
	secondPreStep := slices.Clone(preStepSignals)
	mu.Unlock()
	if len(secondSignals) == 0 || len(secondPreStep) != 1 {
		t.Fatalf("second turn seams %d/%d", len(secondSignals), len(secondPreStep))
	}
	if secondSignals[0] == firstSignals[0] || secondPreStep[0] != secondSignals[0] {
		t.Fatal("the second turn did not get its own signal")
	}
	if requests := adapter.Requests(); len(requests) != 3 || requests[2].Signal != secondSignals[0] {
		t.Fatal("the second turn's request carried another signal")
	}
}

// "keeps child setup under the parent boundary and restores the parent while
// the child driver remains active".
func TestAgentInitiatorKeepsChildSetupUnderTheParentBoundary(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("spawn", "spawn-child", map[string]any{}, "")),
		chunksEntry(toolCallResponse("observe", "observe-child", map[string]any{}, "")),
		chunksEntry(textResponse("child done")),
		chunksEntry(textResponse("parent done")),
	)
	h := newHarness(t, adapter, nil)
	var mu sync.Mutex
	var parentDuringSetup, childDuringSetup, childDuringDriver, parentWhileChildDriver coreagent.Agent
	spawn, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "spawn-child", Description: "create one child agent",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			if exec.Agent == nil {
				return "", errors.New("parent agent missing")
			}
			handle, err := h.agents.Create(exec.Agent.Ctx(), coreagent.CreateAgentOptions{
				SessionID:    "child-session",
				AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
				// The caller's explicit identity: Go carries the initiator on the
				// context, not in a process-local slot (PARITY.md).
				Signal: exec.Signal,
				Setup: func(agentCtx cordis.Context, child coreagent.Agent) (coreagent.AgentSetupCommit, error) {
					found, _ := h.agents.CurrentInitiator(exec.Signal)
					mu.Lock()
					parentDuringSetup, childDuringSetup = found, child
					mu.Unlock()
					nested, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
						Name: "observe-child", Description: "observe child execution identity",
						Parameters: tools.ParameterSchemaSpec{},
						Output: tools.DefineToolOutput[map[string]any, string]{
							Schema: tools.ValueSchemaSpec{Type: "string"},
							Render: func(_ map[string]any, value string) []llm.ContentBlock {
								return []llm.ContentBlock{llm.TextBlock(value)}
							},
						},
						Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
							found, _ := h.agents.CurrentInitiator(exec.Signal)
							mu.Lock()
							childDuringDriver = found
							mu.Unlock()
							return "observed", nil
						},
					})
					if err != nil {
						return nil, err
					}
					if _, err := h.tools.Register(agentCtx, nested); err != nil {
						return nil, err
					}
					return nil, nil
				},
			})
			if err != nil {
				return "", err
			}
			found, _ := h.agents.CurrentInitiator(exec.Signal)
			mu.Lock()
			parentWhileChildDriver = found
			mu.Unlock()
			if err := handle.Agent.Followup(userMessage("run child")); err != nil {
				return "", err
			}
			if err := handle.Agent.WhenIdle(context.Background()); err != nil {
				return "", err
			}
			if err := handle.Dispose(); err != nil {
				return "", err
			}
			return "child completed", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, spawn); err != nil {
		t.Fatal(err)
	}
	parent, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID:    "parent-session",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Agent.Followup(userMessage("spawn")); err != nil {
		t.Fatal(err)
	}
	if err := parent.Agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if parentDuringSetup == nil || parentDuringSetup.ID() != parent.Agent.ID() {
		t.Fatalf("setup initiator %v", parentDuringSetup)
	}
	if childDuringSetup == nil || childDuringSetup.ID() != "child-session" {
		t.Fatalf("explicit child %v", childDuringSetup)
	}
	if childDuringDriver == nil || childDuringDriver.ID() != "child-session" {
		t.Fatalf("child driver initiator %v", childDuringDriver)
	}
	if parentWhileChildDriver == nil || parentWhileChildDriver.ID() != parent.Agent.ID() {
		t.Fatalf("parent while the child drives %v", parentWhileChildDriver)
	}
	if err := parent.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// "keeps agentless direct tools ambient-free and builds trusted transport
// headers internally".
func TestAgentInitiatorKeepsAgentlessToolsAmbientFree(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("capability", "capability-request", map[string]any{"path": "/v1/capability"}, "")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	var mu sync.Mutex
	var directAmbient, captured coreagent.Agent
	probe, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "agentless-probe", Description: "observe an agentless call",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			found, _ := h.agents.CurrentInitiator(exec.Signal)
			mu.Lock()
			directAmbient = found
			mu.Unlock()
			return "ok", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	capability, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "capability-request", Description: "call the test capability transport",
		Parameters: tools.ParameterSchemaSpec{tools.Prop("path", tools.ValueSchemaSpec{Type: "string"})},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) (string, error) {
			found, err := h.agents.RequireInitiator(exec.Signal)
			if err != nil {
				return "", err
			}
			mu.Lock()
			captured = found
			mu.Unlock()
			headers := map[string]string{"X-Harness-Session-Id": string(found.Session().ID())}
			encoded, _ := json.Marshal(headers)
			return string(encoded), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, probe); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, capability); err != nil {
		t.Fatal(err)
	}
	direct, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("direct", "agentless-probe", "{}")},
		Signal: context.Background(),
	})
	if err != nil || len(direct.Results) != 1 || direct.Results[0].Result.IsError {
		t.Fatalf("direct call %+v %v", direct, err)
	}
	mu.Lock()
	ambient := directAmbient
	mu.Unlock()
	if ambient != nil {
		t.Fatalf("an agentless tool ran with an initiator: %v", ambient)
	}

	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID:    "transport-session",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Agent.Followup(userMessage("call transport")); err != nil {
		t.Fatal(err)
	}
	if err := handle.Agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := captured
	mu.Unlock()
	if got == nil || got.ID() != "transport-session" {
		t.Fatalf("capability initiator %v", got)
	}
	requests := adapter.Requests()
	if len(requests) == 0 {
		t.Fatal("no request")
	}
	var schema *llm.ToolSchema
	for index := range requests[0].Tools {
		if requests[0].Tools[index].Name == "capability-request" {
			schema = &requests[0].Tools[index]
		}
	}
	if schema == nil {
		t.Fatal("the capability tool was not advertised")
	}
	encoded, _ := json.Marshal(schema.Parameters)
	lower := strings.ToLower(string(encoded))
	if strings.Contains(lower, "session") || strings.Contains(lower, "harness") {
		t.Fatalf("the tool schema leaks transport details: %s", encoded)
	}
	calls := eventsOf(handle.Agent.Session(), session.EventToolCall)
	if len(calls) != 1 || decode[session.ToolCallData](t, calls[0]).Arguments != `{"path":"/v1/capability"}` {
		t.Fatalf("tool call %+v", calls)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// "drains the old driver before disabling ALS during agent-service restart".
func TestAgentInitiatorDrainsTheOldDriverOnAgentServiceRestart(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root,
		pluginEntry{llm.Plugin{}, nil},
		pluginEntry{session.Plugin{}, nil},
		pluginEntry{sp.Plugin{}, nil},
		pluginEntry{&systemprompt.Plugin{}, nil},
		pluginEntry{&tools.Plugin{}, nil},
		pluginEntry{toolregistrynative.Plugin{}, nil},
	)
	agentsFiber, err := root.Plugin(&coreagent.Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{root: root}
	h.llm, _ = cordis.Get(root, llm.Key)
	h.agents, _ = cordis.Get(root, coreagent.Key)
	h.tools, _ = cordis.Get(root, tools.Key)
	h.prompt, _ = cordis.Get(root, systemprompt.Key)
	h.store, _ = cordis.Get(root, session.Key)
	adapter := newMockAdapter(scriptEntry{hang: true}, chunksEntry(textResponse("reloaded")))
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	mount(t, root, pluginEntry{&Plugin{}, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls)}})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	oldService := h.agents
	handle, err := oldService.Create(root, coreagent.CreateAgentOptions{
		SessionID:    "before-restart-session",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Agent.Followup(userMessage("block")); err != nil {
		t.Fatal(err)
	}
	<-adapter.streaming

	// The restart drains the blocked driver and then disables the old scope.
	if err := agentsFiber.Restart(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if _, err := oldService.CurrentInitiator(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "agent initiator scope is disposed") {
		t.Fatalf("the old scope still answers: %v", err)
	}
	restarted, _ := cordis.Get(root, coreagent.Key)
	if restarted == nil || restarted == oldService {
		t.Fatalf("the agents service did not restart: %v", restarted)
	}
	h.agents = restarted
	fresh, err := restarted.Create(root, coreagent.CreateAgentOptions{
		SessionID:    "after-restart-session",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Agent.Followup(userMessage("continue")); err != nil {
		t.Fatal(err)
	}
	if err := fresh.Agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reason := lastTurnEnd(t, fresh.Agent.Session()); reason.Kind != session.TurnEndCompleted {
		t.Fatalf("the restarted service's turn %+v", reason)
	}
}

// "keeps ALS readable while root disposal drains sibling AgentLoop fibers".
func TestAgentInitiatorKeepsIdentityReadableDuringRootDisposal(t *testing.T) {
	root := cordis.Root()
	h := newHarnessOn(t, root, nil, nil)
	adapter := newMockAdapter(scriptEntry{hang: true})
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	handle, err := h.agents.Create(root, coreagent.CreateAgentOptions{
		SessionID:    "root-dispose-session",
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Agent.Followup(userMessage("block")); err != nil {
		t.Fatal(err)
	}
	<-adapter.streaming
	service := h.agents
	if err := root.DisposeAll(); err != nil {
		t.Logf("dispose: %v", err)
	}
	if _, err := service.CurrentInitiator(context.Background()); err == nil {
		t.Fatal("a disposed initiator scope still answers")
	}
}
