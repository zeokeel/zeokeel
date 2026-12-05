// Real-loop evidence for the live compaction collector: the model is the only
// scripted part; the AgentLoop, the Session store, compaction-basic and its
// `compaction/start` append are the production ones. DSH
// packages/client/product-analytics/tests/collection.host.spec.ts' compaction
// case is expressed through the real loop here, because a hand-emitted
// `session/event` cannot show that the listener reads the committed event.

package productanalytics

import (
	"context"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	compactionbasic "github.com/zeokeel/zeokeel/packages/compaction/compaction-basic"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// windowAdapter is the scripted adapter plus a declared context window, so the
// token meter measures pressure against a known capacity.
type windowAdapter struct {
	*agentlooptestkit.MockAdapter
	window int
}

// ResolveModel echoes the model metadata with the declared window.
func (a *windowAdapter) ResolveModel(c context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info, err := a.MockAdapter.ResolveModel(c, provider, model)
	if err != nil {
		return info, err
	}
	info.Context = &llm.LlmModelContext{ContextWindow: a.window}
	return info, nil
}

// PrepareCall applies the wrapper's route metadata (the embedded hook would
// resolve without a window).
func (a *windowAdapter) PrepareCall(c context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	info, err := a.ResolveModel(c, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// compactionLoop mounts the real loop with compaction-basic over the analytics
// service's root, drives one turn so history is compactable, then compacts.
type compactionLoop struct {
	bench  *bench
	agent  coreagent.Agent
	engine *compactionbasic.BasicCompactionEngine
}

func mountCompactionLoop(t *testing.T, b *bench) *compactionLoop {
	t.Helper()
	if err := agentlooptestkit.MountDependencies(b.root, nil); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, b.root, tokenmeter.Plugin{}, nil)
	mountPlugin(t, b.root, &compactionbasic.Plugin{}, map[string]any{"headroomTokens": 0, "maxTokens": 8192})
	harness, err := agentlooptestkit.MountHarness(b.root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &windowAdapter{MockAdapter: agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("answer")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("checkpoint")),
	), window: 100000}
	runtime, _ := cordis.Get(b.root, llm.Key)
	if _, err := runtime.RegisterAdapter(b.root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	engineService, ok := b.root.Get(compaction.Key)
	if !ok {
		t.Fatal("compaction is not provided")
	}
	engine, ok := engineService.(*compactionbasic.BasicCompactionEngine)
	if !ok {
		t.Fatalf("ctx.compaction is %T", engineService)
	}
	agent, err := harness.Create(session.SessionID("analytics-compaction"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{
		llm.TextBlock(strings.Repeat("older conversation history ", 60)),
	}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)
	return &compactionLoop{bench: b, agent: agent, engine: engine}
}

func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v (%v)", plugin.Name(), fiber.State(), fiber.Error())
	}
}

func waitIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(c); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// manualAgent is compaction's view of this live agent.
func manualAgent(agent coreagent.Agent) compaction.ManualCompactAgentContext {
	options := compaction.CompactionAgentOptions{}
	if live := agent.Options(); live != nil {
		options.Provider, options.Model = live.Provider, live.Model
	}
	return compaction.ManualCompactAgentContext{
		CompactionAgentContext: compaction.CompactionAgentContext{Session: agent.Session(), Options: options},
		RunMaintenance:         agent.RunMaintenance,
	}
}

// TestCollectsARealManualCompaction is the real-loop replacement for the
// hand-emitted `session/event` case: compaction-basic's own append feed is what
// the analytics listener must observe, with its session id and null turn.
func TestCollectsARealManualCompaction(t *testing.T) {
	b := setup(t, true)
	loop := mountCompactionLoop(t, b)
	result, err := loop.engine.CompactNow(manualAgent(loop.agent), context.Background(), commands.CommandId("analytics-compact"))
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		t.Fatal("no manual compaction result")
	}
	waitFor(t, func() bool { return len(b.telemetry.list()) == 1 })
	record := b.telemetry.list()[0]
	if record["eventName"] != "context_compression" {
		t.Fatalf("record %v", record)
	}
	attributes, _ := record["attributes"].(map[string]any)
	if attributes["session_id"] != "analytics-compaction" || attributes["trigger_type"] != "manual" {
		t.Fatalf("attributes %v", attributes)
	}
}
