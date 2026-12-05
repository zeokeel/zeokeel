// Real-loop evidence for the tool-result inspector: the Agent, the tool
// pipeline and the Session log are production ones, so the `tools/result`
// dispatch carries the pipeline's scope carrier. DSH
// packages/client/ui-trajectory/tests/tool-results.host.spec.ts drives the
// same behaviour through a real Agent step.

package uitrajectory

import (
	"context"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	toolkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// realLoopFixture mounts the production loop with this inspector and one tool,
// runs one real tool-calling turn, and returns the inspector, the agent and the
// sequence its `tool/result` event was logged under.
func realLoopFixture(t *testing.T) (*SessionToolResults, agent.Agent, float64) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, map[string]any{})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Require(root, Key)
	definition, err := toolkit.DefineContentToolFixture[struct{}](toolkit.ContentToolFixtureOptions[struct{}]{
		Name:        "fixture_tool",
		Description: "Fixture tool.",
		Parameters:  tools.ParameterSchemaSpec{},
		Execute: func(struct{}, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("fixture value")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	toolsService, _ := cordis.Get(root, tools.Key)
	if _, err := toolsService.Register(root, definition); err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("fixture-call-1", "fixture_tool", map[string]any{}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	created, err := harness.Create(session.SessionID("trajectory"), &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Run it")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := created.WhenIdle(idle); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	seq := -1.0
	for _, event := range created.Session().Events() {
		if event.Type == session.EventToolResult {
			seq = float64(event.Seq)
		}
	}
	if seq < 0 {
		t.Fatal("the loop committed no tool/result event")
	}
	return service, created, seq
}

// TestRetainsResultsFromTheRealLoop keeps the committed value of a real tool
// call, keyed by the sequence its `tool/result` event was logged under.
func TestRetainsResultsFromTheRealLoop(t *testing.T) {
	service, created, seq := realLoopFixture(t)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	values := make(chan SessionToolResultValue, 4)
	go func() {
		_ = service.Watch(SessionToolResultRequest{SessionID: string(created.Session().ID()), Seq: seq}, signal, func(v SessionToolResultValue) error {
			values <- v
			return nil
		})
	}()
	select {
	case value := <-values:
		if !value.Available || value.Value == nil {
			t.Fatalf("the real loop's tool value is not retained: %+v", value)
		}
		content, ok := value.Value.([]any)
		if !ok || len(content) != 1 {
			t.Fatalf("retained value %v", value.Value)
		}
		block, _ := content[0].(map[string]any)
		if block["text"] != "fixture value" {
			t.Fatalf("retained content %v", block)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no value")
	}
}
