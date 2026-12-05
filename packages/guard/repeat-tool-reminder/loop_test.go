// Port of DSH packages/guard/repeat-tool-reminder/tests/repeat-tool-reminder.spec.ts
// — the loop-driven half of `nested composite calls neither count nor reset the
// model-direct chain`.
//
// DSH asserts on the per-request message lists the loop sends to the adapter
// (`adapter.requests.map(request => request.messages.filter(...))`): the guard's
// reminder is only visible to the model from the next request on, and a second
// reminder joins it. That is pure agent-loop behaviour, so this case runs the
// real loop through packages/test-support/agent-loop-testkit instead of the
// seam-level driver in repeat_tool_reminder_test.go.

package repeattoolreminder

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// loopHarness boots the shared test dependencies plus the guard, exactly as
// DSH's `harness()` does, and leaves the loop to the caller (the adapter must
// exist before the loop starts driving). The context owns everything mounted.
func loopHarness(t *testing.T, config map[string]any) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	if config == nil {
		config = map[string]any{}
	}
	if _, err := mount(t, root, &Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	return root
}

// loopContentTool is DSH's `defineContentToolFixture`.
func loopContentTool(t *testing.T, ctx cordis.Context, name string, execute func(exec *tools.ToolExecution) ([]llm.ContentBlock, error)) {
	t.Helper()
	if execute == nil {
		execute = func(*tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		}
	}
	tool, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: name, Description: name, Parameters: tools.ParameterSchemaSpec{},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			return execute(exec)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(ctx, tools.Key)
	if _, err := service.Register(ctx, tool); err != nil {
		t.Fatal(err)
	}
}

// waitIdle blocks until the harness agent settles.
func waitIdle(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
}

// reminderSources is DSH's `adapter.requests.map(request => request.messages
// .filter(message => message.role === 'user' && message.source?.kind ===
// 'repeat-tool-reminder').map(message => message.source))`.
func reminderSources(t *testing.T, requests []*llm.GenerateOptions) []any {
	t.Helper()
	out := make([]any, 0, len(requests))
	for _, request := range requests {
		sources := []map[string]any{}
		for _, message := range request.Messages {
			if message.Role != llm.RoleUser || message.Source.Kind != "repeat-tool-reminder" {
				continue
			}
			encoded, err := json.Marshal(message.Source)
			if err != nil {
				t.Fatal(err)
			}
			var source map[string]any
			if err := json.Unmarshal(encoded, &source); err != nil {
				t.Fatal(err)
			}
			sources = append(sources, source)
		}
		out = append(out, sources)
	}
	return out
}

// TestLoopSeesTheNestedCaseRemindersInLaterRequests is the loop-observable half
// of DSH's `nested %s calls neither count nor reset the model-direct chain`:
// nested calls add 25 results and inject the downstream context into each, but
// never touch the chain, and the two reminders reach the model from the next
// request on.
func TestLoopSeesTheNestedCaseRemindersInLaterRequests(t *testing.T) {
	for _, nestedName := range []string{"composite", "other"} {
		t.Run(nestedName, func(t *testing.T) {
			root := loopHarness(t, nil)
			downstreamContext := llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("nested policy context")},
				llm.MessageSource{Kind: "test", Raw: json.RawMessage(`{"kind":"test"}`)},
			)
			nestedCalls := 0
			nestedResults := []tools.ToolExecutionResult{}
			if _, err := tools.OnPostExecute(root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
				decision, err := next()
				if exec.Parent == nil {
					return decision, err
				}
				nestedCalls++
				decision.AdditionalContexts = []llm.Message{downstreamContext}
				return decision, err
			}); err != nil {
				t.Fatal(err)
			}
			loopContentTool(t, root, "composite", func(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
				if exec.Parent == nil {
					for index := 0; index < 5; index++ {
						result, err := tooltestkit.ExecuteToolFixture(root, tools.ToolExecutionInput{
							CallID:    llm.ToolCallID(string(exec.CallID) + ":nested:" + string(rune('0'+index))),
							Name:      nestedName,
							Arguments: json.RawMessage(`{}`),
							Agent:     exec.Agent,
							Parent:    exec.Token,
							Signal:    exec.Signal,
						})
						if err != nil {
							return nil, err
						}
						nestedResults = append(nestedResults, result)
					}
				}
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
			loopContentTool(t, root, "probe", nil)
			loopContentTool(t, root, "other", nil)

			entries := []agentlooptestkit.ScriptEntry{}
			for index := 0; index < 5; index++ {
				entries = append(entries, agentlooptestkit.ChunksEntry(
					agentlooptestkit.ToolCallResponse("c"+string(rune('0'+index)), "composite", map[string]any{}, "")))
			}
			entries = append(entries, agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")))
			adapter := agentlooptestkit.NewMockAdapter(entries...)
			runtime, _ := cordis.Get(root, llm.Key)
			if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
				t.Fatal(err)
			}
			harness, err := agentlooptestkit.MountHarness(root)
			if err != nil {
				t.Fatal(err)
			}
			agent, err := harness.Create(session.SessionID("nested"), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
				t.Fatal(err)
			}
			waitIdle(t, agent)

			if nestedCalls != 25 {
				t.Fatalf("nested calls = %d", nestedCalls)
			}
			if len(nestedResults) != 25 {
				t.Fatalf("nested results = %d", len(nestedResults))
			}
			for _, result := range nestedResults {
				if result.IsError || len(result.AdditionalContexts) != 1 || result.AdditionalContexts[0].ID != downstreamContext.ID {
					t.Fatalf("%+v", result)
				}
			}
			requests := adapter.Requests()
			if got := reminderSources(t, requests); !reflect.DeepEqual(got, []any{
				[]map[string]any{},
				[]map[string]any{},
				[]map[string]any{},
				[]map[string]any{guardSource("composite", "3")},
				[]map[string]any{guardSource("composite", "3")},
				[]map[string]any{guardSource("composite", "3"), guardSource("composite", "5")},
			}) {
				t.Fatalf("per-request reminder sources = %+v", got)
			}
		})
	}
}
