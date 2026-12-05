// Port of DSH packages/subagent/tool-subagent/tests/scripted-provider.spec.ts
// and the scripted-provider fixture itself.
//
// The fixture is the package-local scripted child boundary the preset and tool
// suites use: it registers through the real `ctx.subagents` service and returns
// a scripted result that honours cancellation and disposal.

package toolsubagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// scriptedProvider defaults the capabilities DSH's fixture advertises.
var scriptedCapabilities = subagent.Capabilities{
	AgentOptions: true,
	AgentPreset:  false,
	OutputSchema: true,
	DepthLimit:   true,
}

// scriptedConfig is one scripted provider's identity and outcome.
type scriptedConfig struct {
	name       string
	reply      string
	stopReason subagent.StopReason
	diagnostic string
	// noOutputSchema advertises the fixture without structured support.
	noOutputSchema bool
	inherits       bool
	structured     any
	// onStart observes each start; the run's result waits for it to return.
	onStart func()
	// onStartRequest observes each resolved start request (the preset suite's
	// `onStart` spy: it reads the preset and route the tool resolved).
	onStartRequest func(subagent.ResolvedStartRequest)
	// agentPreset advertises the preset capability (DSH's fixture sets it for
	// the preset-selection suite).
	agentPreset bool
}

// scriptedProvider is the fixture backend. Its result aborts when its signal or
// disposer wins first.
type scriptedProvider struct {
	config  scriptedConfig
	mu      sync.Mutex
	started int
}

// Name implements subagent.Provider.
func (p *scriptedProvider) Name() string { return p.config.name }

// Capabilities implements subagent.Provider.
func (p *scriptedProvider) Capabilities() subagent.Capabilities {
	capabilities := scriptedCapabilities
	capabilities.OutputSchema = !p.config.noOutputSchema
	capabilities.AgentPreset = p.config.agentPreset
	return capabilities
}

// InheritsParentContext implements subagent.Provider.
func (p *scriptedProvider) InheritsParentContext() bool { return p.config.inherits }

// Start implements subagent.ProviderStarter.
func (p *scriptedProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	if request.Signal != nil && request.Signal.Err() != nil {
		return nil, errors.New("scripted subagent start aborted before publication")
	}
	if p.config.onStartRequest != nil {
		p.config.onStartRequest(request)
	}
	reply := p.config.reply
	if reply == "" {
		reply = "scripted subagent reply"
	}
	wantsStructured := request.OutputSchema != nil && p.capabilities().OutputSchema
	stopReason := p.config.stopReason
	if stopReason == "" {
		stopReason = subagent.StopCompleted
	}
	state := &scriptedState{}
	started := make(chan struct{})
	var once sync.Once
	cancel := func() {
		state.mu.Lock()
		state.cancelled = true
		state.mu.Unlock()
		once.Do(func() { close(started) })
	}
	if request.Signal != nil {
		go func() {
			<-request.Signal.Done()
			cancel()
		}()
	}
	// Publication yields once so an abort that arrives during it wins.
	select {
	case <-started:
		return nil, errors.New("scripted subagent start aborted before publication")
	case <-time.After(time.Millisecond):
	}

	p.mu.Lock()
	p.started++
	runID := session.SessionID("scripted-subagent:" + p.config.name + ":" + string(request.Parent.ID()) + ":" + strconv.Itoa(p.started))
	p.mu.Unlock()

	future := subagent.NewResultFuture()
	go func() {
		prepared := make(chan struct{})
		go func() {
			if p.config.onStart != nil {
				p.config.onStart()
			}
			close(prepared)
		}()
		select {
		case <-started:
		case <-prepared:
		}
		terminal := stopReason
		if state.isCancelled() {
			terminal = subagent.StopAborted
		}
		result := subagent.Result{
			Output:     []llm.ContentBlock{llm.TextBlock(reply)},
			StopReason: terminal,
		}
		if wantsStructured {
			if p.config.structured != nil {
				result.Structured = p.config.structured
			} else {
				result.Structured = map[string]any{"reply": reply}
			}
			result.HasStructured = true
		}
		if p.config.diagnostic != "" && terminal != subagent.StopCompleted {
			result.Diagnostic = p.config.diagnostic
		}
		future.Resolve(result)
	}()
	return &subagent.Run{
		ID:     runID,
		Result: future,
		Dispose: func() error {
			cancel()
			return nil
		},
	}, nil
}

// capabilities reads the advertised capability set.
func (p *scriptedProvider) capabilities() subagent.Capabilities { return p.Capabilities() }

// scriptedState records whether the fixture was cancelled.
type scriptedState struct {
	mu        sync.Mutex
	cancelled bool
}

// isCancelled reports whether cancellation won.
func (s *scriptedState) isCancelled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelled
}

// mountScriptedProviderFixture mounts one scripted provider through an
// effect-scoped local plugin and returns its fiber.
func mountScriptedProviderFixture(t *testing.T, ctx cordis.Context, config scriptedConfig) *cordis.Fiber {
	t.Helper()
	if config.name == "" {
		config.name = "mock"
	}
	provider := &scriptedProvider{config: config}
	plugin := &scriptedProviderPlugin{provider: provider}
	fiber, err := ctx.Plugin(plugin, nil)
	if err != nil {
		t.Fatalf("mount scripted provider: %v", err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("scripted provider row: %v (%v)", fiber.State(), fiber.Error())
	}
	return fiber
}

// scriptedProviderPlugin registers one provider for its own fiber's lifetime.
type scriptedProviderPlugin struct{ provider *scriptedProvider }

// Name implements cordis.Plugin.
func (*scriptedProviderPlugin) Name() string { return "scripted-subagent-provider" }

// Inject implements cordis.Plugin.
func (*scriptedProviderPlugin) Inject() []string { return []string{subagent.ServiceName} }

// Activate implements cordis.Plugin.
func (p *scriptedProviderPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, ok := cordis.Get(ctx, subagent.Key)
	if !ok || runtime == nil {
		return errors.New("scripted provider requires the subagents service")
	}
	unregister, err := runtime.RegisterProvider(p.provider)
	if err != nil {
		return err
	}
	_, err = ctx.Effect(func() cordis.Effect { return cordis.Effect{unregister} })
	return err
}

// baseStartRequest builds one start request for the fixture.
func baseStartRequest(parent agent.Agent) subagent.ResolvedStartRequest {
	return subagent.ResolvedStartRequest{
		Prompt: []llm.ContentBlock{llm.TextBlock("task")},
		Parent: parent,
		Signal: context.Background(),
	}
}

// waitCtx bounds one wait.
func waitCtx(t *testing.T, budget time.Duration) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), budget)
	t.Cleanup(cancel)
	return c
}

// TestScriptedProviderFixtureRegistersAndReplies proves the fixture registers
// through the real service and returns its scripted reply.
func TestScriptedProviderFixtureRegistersAndReplies(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "mock", reply: "hello from fixture"})
	provider, ok := h.runtime.GetProvider("mock")
	if !ok {
		t.Fatal("the fixture must register its provider")
	}
	starter, ok := provider.(subagent.ProviderStarter)
	if !ok {
		t.Fatal("the fixture must start runs")
	}
	run, err := starter.Start(baseStartRequest(h.createParent(t, "parent-1")))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result, err := run.Result.Wait(waitCtx(t, 5*time.Second))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result.StopReason != subagent.StopCompleted || len(result.Output) != 1 || result.Output[0].Text != "hello from fixture" {
		t.Fatalf("result = %+v", result)
	}
	if result.HasStructured {
		t.Fatalf("no schema was requested: %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestScriptedProviderFixtureConfigurableName proves the fixture registers under
// the configured name only.
func TestScriptedProviderFixtureConfigurableName(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "spawn-alias"})
	if _, ok := h.runtime.GetProvider("spawn-alias"); !ok {
		t.Fatal("the configured name must be registered")
	}
	if _, ok := h.runtime.GetProvider("mock"); ok {
		t.Fatal("the default name must not be registered")
	}
}

// TestScriptedProviderFixtureStructuredResults proves configured and default
// structured values are returned when a schema is requested.
func TestScriptedProviderFixtureStructuredResults(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	schema, err := schemaOf(`{"type":"object","properties":{"answer":{"type":"number"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	parent := h.createParent(t, "parent-structured")
	start := func(config scriptedConfig, withSchema bool) subagent.Result {
		t.Helper()
		mountScriptedProviderFixture(t, h.ctx, config)
		provider, ok := h.runtime.GetProvider(config.name)
		if !ok {
			t.Fatalf("provider %q is unavailable", config.name)
		}
		request := baseStartRequest(parent)
		if withSchema {
			request.OutputSchema = schema
		}
		run, err := provider.(subagent.ProviderStarter).Start(request)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		result, err := run.Result.Wait(waitCtx(t, 5*time.Second))
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		return result
	}
	configured := start(scriptedConfig{name: "mock-configured", reply: "r", structured: map[string]any{"answer": float64(42)}}, true)
	if !configured.HasStructured || configured.Structured == nil {
		t.Fatalf("configured structured = %+v", configured)
	}
	fallback := start(scriptedConfig{name: "mock-fallback", reply: "fallback reply"}, true)
	encoded, _ := jsonEncoder(fallback.Structured)
	if !strings.Contains(encoded, "fallback reply") {
		t.Fatalf("fallback structured = %v", fallback.Structured)
	}
	plain := start(scriptedConfig{name: "mock-plain"}, false)
	if plain.HasStructured {
		t.Fatalf("no schema was requested: %+v", plain)
	}
}

// TestScriptedProviderFixtureStopReasons proves configured stop reasons and
// cancellation are honoured.
func TestScriptedProviderFixtureStopReasons(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "refusing", stopReason: subagent.StopRefusal})
	provider, _ := h.runtime.GetProvider("refusing")
	run, err := provider.(subagent.ProviderStarter).Start(baseStartRequest(h.createParent(t, "parent-refusal")))
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Result.Wait(waitCtx(t, 5*time.Second))
	if err != nil || result.StopReason != subagent.StopRefusal {
		t.Fatalf("refusal = %+v (%v)", result, err)
	}

	hanging := make(chan struct{})
	defer close(hanging)
	mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "hanging", onStart: func() { <-hanging }})
	provider, _ = h.runtime.GetProvider("hanging")
	signal, cancel := context.WithCancel(context.Background())
	request := baseStartRequest(h.createParent(t, "parent-cancel"))
	request.Signal = signal
	cancelledRun, err := provider.(subagent.ProviderStarter).Start(request)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	result, err = cancelledRun.Result.Wait(waitCtx(t, 5*time.Second))
	if err != nil || result.StopReason != subagent.StopAborted {
		t.Fatalf("cancelled = %+v (%v)", result, err)
	}
}

// TestScriptedProviderFixtureRejectsEarlyCancellation proves a start refuses an
// already aborted signal and an abort during publication.
func TestScriptedProviderFixtureRejectsEarlyCancellation(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "cancellable"})
	provider, _ := h.runtime.GetProvider("cancellable")
	starter := provider.(subagent.ProviderStarter)

	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	request := baseStartRequest(h.createParent(t, "parent-early"))
	request.Signal = aborted
	if _, err := starter.Start(request); err == nil || !strings.Contains(err.Error(), "aborted before publication") {
		t.Fatalf("start error = %v", err)
	}

	handoff, release := context.WithCancel(context.Background())
	request = baseStartRequest(h.createParent(t, "parent-handoff"))
	request.Signal = handoff
	type started struct {
		run *subagent.Run
		err error
	}
	done := make(chan started, 1)
	go func() {
		run, err := starter.Start(request)
		done <- started{run: run, err: err}
	}()
	release()
	outcome := <-done
	if outcome.err == nil {
		_ = outcome.run.Dispose()
		// A start that lost the race may have published; its result must abort.
		if outcome.run != nil {
			result, _ := outcome.run.Result.Wait(waitCtx(t, 5*time.Second))
			if result.StopReason != subagent.StopAborted {
				t.Fatalf("result = %+v", result)
			}
			return
		}
	}
	if !strings.Contains(outcome.err.Error(), "aborted before publication") {
		t.Fatalf("handoff error = %v", outcome.err)
	}
}

// TestScriptedProviderFixtureUnregistersWithItsFiber proves the provider's row
// owns its registration.
func TestScriptedProviderFixtureUnregistersWithItsFiber(t *testing.T) {
	h := compose(t, map[string]any{"provider": "spawn"})
	fiber := mountScriptedProviderFixture(t, h.ctx, scriptedConfig{name: "mock"})
	if _, ok := h.runtime.GetProvider("mock"); !ok {
		t.Fatal("the fixture must register its provider")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if _, ok := h.runtime.GetProvider("mock"); ok {
		t.Fatal("the provider survived its row")
	}
}

// schemaOf parses one object-rooted JSON schema.
func schemaOf(body string) (*tools.ObjectJsonSchema, error) {
	return tools.AssertObjectJsonSchema(json.RawMessage(body))
}

// jsonEncoder renders a structured value as JSON for assertions.
func jsonEncoder(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}
