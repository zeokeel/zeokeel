// Real-loop evidence for the readiness listeners: the Agent is a production
// AgentLoop Agent, the recorded model selection is committed by the real
// Session store, and the disposal is the registry's own announcement. A
// hand-emitted `session/event` cannot show that the listener reads the live
// Session.

package toolweb

import (
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	agentapi "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	toolkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// readinessFixture declares the one tool the readiness registry tracks.
func readinessFixture(t *testing.T) *tools.ToolDefinition {
	t.Helper()
	definition, err := toolkit.DefineContentToolFixture[struct{}](toolkit.ContentToolFixtureOptions[struct{}]{
		Name:        "web_fixture",
		Description: "Readiness fixture.",
		Parameters:  tools.ParameterSchemaSpec{},
		Execute: func(struct{}, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

// TestReadinessFollowsTheRealSessionFeed is DSH's "a recorded model selection
// re-checks the route": the selection is appended by the production Agent.
func TestReadinessFollowsTheRealSessionFeed(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	checked := make(chan string, 8)
	registry, err := addWhenRouteReady(root, readinessFixture(t), func(provider string) (bool, error) {
		checked <- provider
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create(session.SessionID("readiness"), &agentapi.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := nextProvider(t, checked); got != "mock" {
		t.Fatalf("the created Agent announced %q", got)
	}
	if err := agent.Model().Select(agentapi.ModelSelection{Provider: "other", Model: "other-model"}); err != nil {
		t.Fatal(err)
	}
	if got := nextProvider(t, checked); got != "other" {
		t.Fatalf("the recorded selection announced %q", got)
	}
	// The tool follows the newest answer: it is visible for the selected route.
	definitions, err := registry.GetAll(agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 1 || definitions[0].Name != "web_fixture" {
		t.Fatalf("visible tools: %v", definitions)
	}
}

// TestDisposalForgetsTheCheckedAgent is the real-loop form of the
// `agent/disposed` listener: the Agent is torn down by the production loop.
func TestDisposalForgetsTheCheckedAgent(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	checked := make(chan string, 8)
	r := &routeReadiness{
		ctx:      root,
		registry: tools.NewAgentToolRegistry(),
		toolName: "web_fixture",
		ready:    func(string) (bool, error) { checked <- "check"; return true, nil },
		checks:   map[agentapi.Agent]*checkEntry{},
		failing:  map[providerKey]bool{},
	}
	if err := r.listen(); err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(root, agentapi.Key)
	handle, err := agents.Create(root, agentapi.CreateAgentOptions{
		SessionID: session.SessionID("readiness-disposed"), AgentOptions: &agentapi.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := nextProvider(t, checked); got != "check" {
		t.Fatalf("the created Agent announced %q", got)
	}
	r.mu.Lock()
	_, tracked := r.checks[handle.Agent]
	r.mu.Unlock()
	if !tracked {
		t.Fatal("the created Agent was not tracked")
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		_, tracked = r.checks[handle.Agent]
		r.mu.Unlock()
		if !tracked {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the disposed Agent stayed tracked")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func nextProvider(t *testing.T, checked <-chan string) string {
	t.Helper()
	select {
	case provider := <-checked:
		return provider
	case <-time.After(5 * time.Second):
		t.Fatal("no readiness check")
	}
	return ""
}
