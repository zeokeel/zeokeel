// Port of DSH packages/guard/repeat-tool-reminder/tests/repeat-tool-reminder.spec.ts.
//
// DSH drives each case through a real agent loop against a scripted mock
// adapter. The concrete loop is not ported yet, so each scripted
// `toolCallResponse` becomes one model-direct call through the real tool
// pipeline with a stub Agent (internal/agenttest), and each user prompt is a
// direct `agent/pre-step` dispatch carrying a user message. The reminders a
// loop would log are the user messages in each call's AdditionalContexts.

package repeattoolreminder

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type world struct {
	root  cordis.Context
	tools *tools.ToolsService
}

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err != nil {
		return nil, err
	}
	if fiber.State() != cordis.Active {
		return fiber, fiber.Error()
	}
	return fiber, nil
}

// spine mounts the core spine (DSH mountAgentLoopTestDependencies minus the
// loop) and the probe/other tools.
func spine(t *testing.T) *world {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	for _, plugin := range []struct {
		p cordis.Plugin
		c cordis.Value
	}{
		{session.Plugin{}, nil},
		{sp.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
	} {
		if _, err := mount(t, ctx, plugin.p, plugin.c); err != nil {
			t.Fatalf("%s: %v", plugin.p.Name(), err)
		}
	}
	svc, _ := cordis.Get(ctx, tools.Key)
	return &world{root: ctx, tools: svc}
}

// harness boots the spine plus the guard; the caller registers extra
// listeners.
func harness(t *testing.T, config map[string]any) *world {
	t.Helper()
	w := spine(t)
	if config == nil {
		config = map[string]any{}
	}
	if _, err := mount(t, w.root, &Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	w.register(t, "probe", nil)
	w.register(t, "other", nil)
	return w
}

func (w *world) register(t *testing.T, name string, execute func(exec *tools.ToolExecution) ([]llm.ContentBlock, error)) {
	t.Helper()
	if execute == nil {
		execute = func(*tools.ToolExecution) ([]llm.ContentBlock, error) {
			return []llm.ContentBlock{llm.TextBlock("ok")}, nil
		}
	}
	tool, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, []llm.ContentBlock]{
		Name: name, Description: name, Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, []llm.ContentBlock]{
			Schema: tools.ValueSchemaSpec{Type: "json"},
			Render: func(_ map[string]any, value []llm.ContentBlock) []llm.ContentBlock { return value },
		},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) { return execute(exec) },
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
	prepared := pipeline.Prepare(input)
	if prepared.Kind != tools.StageDispatch {
		return pipeline.Complete(prepared.Exec, tools.ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result})
	}
	return pipeline.Complete(prepared.Exec, pipeline.Dispatch(prepared.Exec))
}

// run is one scripted agent: model-direct calls and user prompts, recording
// what a loop would log.
type run struct {
	w       *world
	agent   *agenttest.Stub
	logged  []llm.Message
	results []tools.ToolExecutionResult
}

func (w *world) agent(id string) *run {
	return &run{w: w, agent: agenttest.New(w.root, id, "")}
}

// call is one model-direct `toolCallResponse(id, name, args)`.
func (r *run) call(t *testing.T, id, name, args string) {
	t.Helper()
	result := r.w.execute(tools.ToolExecutionInput{
		CallID: llm.ToolCallID(id), Name: name, Arguments: json.RawMessage(args), Agent: r.agent,
	})
	r.results = append(r.results, result)
	r.logged = append(r.logged, result.AdditionalContexts...)
}

// prompt is a user followup: the loop's next pre-step carries it.
func (r *run) prompt(t *testing.T, text string) {
	t.Helper()
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})
	_, err := coreagent.Waterfall(coreagent.AgentEvents(r.w.root, r.agent, nil), context.Background(), coreagent.EventPreStep,
		coreagent.PreStepPayload{Turn: 1, Step: 1, Messages: []llm.Message{message}},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{message}}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
}

type reminder struct {
	text   string
	source map[string]any
}

// reminders is every injected-context user message in the agent's log.
func (r *run) reminders(t *testing.T) []reminder {
	t.Helper()
	out := []reminder{}
	for _, message := range r.logged {
		if message.Role != llm.RoleUser || message.Source.Kind == llm.SourceUser {
			continue
		}
		parts := []string{}
		for _, block := range message.Content {
			parts = append(parts, block.Text)
		}
		encoded, err := json.Marshal(message.Source)
		if err != nil {
			t.Fatal(err)
		}
		var source map[string]any
		if err := json.Unmarshal(encoded, &source); err != nil {
			t.Fatal(err)
		}
		out = append(out, reminder{text: strings.Join(parts, "|"), source: source})
	}
	return out
}

func guardSource(tool string, count string) map[string]any {
	return map[string]any{"kind": "repeat-tool-reminder", "form": "notice", "summary": tool + " × " + count}
}

func sources(found []reminder) []map[string]any {
	out := []map[string]any{}
	for _, item := range found {
		out = append(out, item.source)
	}
	return out
}

func repeat(t *testing.T, r *run, n int, name, args string) {
	t.Helper()
	for i := 0; i < n; i++ {
		r.call(t, "c"+string(rune('0'+i)), name, args)
	}
}

func TestRemindsGentlyAtTheFirstDefaultThresholdAndInDetailAtTheSecond(t *testing.T) {
	r := harness(t, nil).agent("a1")
	r.prompt(t, "go")
	repeat(t, r, 5, "probe", `{"q":"same"}`)
	found := r.reminders(t)
	if len(found) != 2 {
		t.Fatalf("%+v", found)
	}
	if !strings.Contains(found[0].text, "repeating the exact same tool call") || !reflect.DeepEqual(found[0].source, guardSource("probe", "3")) {
		t.Fatalf("%+v", found[0])
	}
	for _, want := range []string{"consecutive_calls: 5", "- tool: probe", `{"q":"same"}`} {
		if !strings.Contains(found[1].text, want) {
			t.Fatalf("%q lacks %q", found[1].text, want)
		}
	}
	if !reflect.DeepEqual(found[1].source, guardSource("probe", "5")) {
		t.Fatalf("%+v", found[1].source)
	}
}

func TestKeysTheGentleTextToTheFirstThreshold(t *testing.T) {
	r := harness(t, map[string]any{"thresholds": []any{4, 2}}).agent("a1") // unsorted on purpose
	repeat(t, r, 4, "probe", `{}`)
	found := r.reminders(t)
	if len(found) != 2 || !strings.Contains(found[0].text, "repeating the exact same tool call") || !strings.Contains(found[1].text, "consecutive_calls: 4") {
		t.Fatalf("%+v", found)
	}
}

func TestNestedCallsNeitherCountNorResetTheModelDirectChain(t *testing.T) {
	for _, nestedName := range []string{"composite", "other"} {
		t.Run(nestedName, func(t *testing.T) {
			w := harness(t, nil)
			downstreamContext := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("nested policy context")}, llm.MessageSource{Kind: "test", Raw: json.RawMessage(`{"kind":"test"}`)})
			nestedCalls := 0
			nestedResults := []tools.ToolExecutionResult{}
			if _, err := tools.OnPostExecute(w.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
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
			w.register(t, "composite", func(exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
				if exec.Parent == nil {
					for index := 0; index < 5; index++ {
						nestedResults = append(nestedResults, w.execute(tools.ToolExecutionInput{
							CallID: llm.ToolCallID(string(exec.CallID) + ":nested:" + string(rune('0'+index))),
							Name:   nestedName, Arguments: json.RawMessage(`{}`), Agent: exec.Agent, Parent: exec.Token, Signal: exec.Signal,
						}))
					}
				}
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			})
			r := w.agent("nested")
			repeat(t, r, 5, "composite", `{}`)
			if nestedCalls != 25 || len(nestedResults) != 25 {
				t.Fatal(nestedCalls, len(nestedResults))
			}
			for _, result := range nestedResults {
				if result.IsError || len(result.AdditionalContexts) != 1 || result.AdditionalContexts[0].ID != downstreamContext.ID {
					t.Fatalf("%+v", result)
				}
			}
			if got := sources(r.reminders(t)); !reflect.DeepEqual(got, []map[string]any{guardSource("composite", "3"), guardSource("composite", "5")}) {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestCapsTheDetailedReminderArguments(t *testing.T) {
	r := harness(t, map[string]any{"thresholds": []any{2, 3}, "argumentsPreviewChars": 24}).agent("a1")
	big := strings.Repeat("x", 400)
	repeat(t, r, 3, "probe", `{"body":"`+big+`"}`)
	found := r.reminders(t)
	if len(found) != 2 {
		t.Fatalf("%+v", found)
	}
	detailed := found[1].text
	if !strings.Contains(detailed, `- arguments: {"body":"xxxxxxxxxxxxxx`) || !strings.Contains(detailed, "… (+387 more chars)") || strings.Contains(detailed, big) {
		t.Fatal(detailed)
	}
}

func TestADifferentTrackedCallResetsTheChain(t *testing.T) {
	r := harness(t, nil).agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "probe", `{"q":1}`)
	r.call(t, "c3", "other", `{}`)
	r.call(t, "c4", "probe", `{"q":1}`)
	r.call(t, "c5", "probe", `{"q":1}`)
	r.call(t, "c6", "probe", `{"q":1}`)
	if found := r.reminders(t); len(found) != 1 {
		t.Fatalf("%+v", found)
	}
}

func TestExcludedCallsAreTransparent(t *testing.T) {
	r := harness(t, map[string]any{"exclude": []any{"other"}}).agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "other", `{}`)
	r.call(t, "c3", "probe", `{"q":1}`)
	r.call(t, "c4", "other", `{}`)
	r.call(t, "c5", "probe", `{"q":1}`)
	found := r.reminders(t)
	if len(found) != 1 || !strings.Contains(found[0].text, "repeating the exact same tool call") {
		t.Fatalf("%+v", found)
	}
}

func TestRestartCountAfterCallsEndTheChainWithoutCounting(t *testing.T) {
	r := harness(t, map[string]any{"include": []any{"probe"}, "exclude": []any{"other"}, "restartCountAfter": []any{"oth*"}}).agent("a1")
	repeat(t, r, 5, "other", `{}`)
	r.call(t, "c1", "probe", `{}`)
	r.call(t, "c2", "probe", `{}`)
	r.call(t, "c3", "other", `{}`)
	r.call(t, "c4", "probe", `{}`)
	r.call(t, "c5", "probe", `{}`)
	if found := r.reminders(t); len(found) != 0 {
		t.Fatalf("%+v", found)
	}
}

func TestFailedRestartCountAfterCallsCountLikeAnyOtherCall(t *testing.T) {
	w := harness(t, map[string]any{"restartCountAfter": []any{"failing"}})
	w.register(t, "failing", func(*tools.ToolExecution) ([]llm.ContentBlock, error) { return nil, errors.New("unknown job") })
	r := w.agent("a1")
	repeat(t, r, 3, "failing", `{}`)
	if got := sources(r.reminders(t)); !reflect.DeepEqual(got, []map[string]any{guardSource("failing", "3")}) {
		t.Fatalf("%+v", got)
	}
}

func TestIncludePatternsTrackOnlyMatchingTools(t *testing.T) {
	r := harness(t, map[string]any{"include": []any{"pro*"}}).agent("a1")
	repeat(t, r, 3, "other", `{}`)
	repeat(t, r, 3, "probe", `{}`)
	found := r.reminders(t)
	if len(found) != 1 || !strings.Contains(found[0].text, "repeating the exact same tool call") {
		t.Fatalf("%+v", found)
	}
}

func TestEscapesRegexMetacharactersInPatterns(t *testing.T) {
	r := harness(t, map[string]any{"exclude": []any{"pr.be"}}).agent("a1")
	repeat(t, r, 3, "probe", `{}`)
	if found := r.reminders(t); len(found) != 1 {
		t.Fatalf("%+v", found)
	}
}

func TestCanonicalizationIgnoresPropertyOrderDeeply(t *testing.T) {
	r := harness(t, nil).agent("a1")
	r.call(t, "c1", "probe", `{"a":1,"nested":{"x":[1,2],"y":null}}`)
	r.call(t, "c2", "probe", `{"nested":{"y":null,"x":[1,2]},"a":1}`)
	r.call(t, "c3", "probe", `{"a":1,"nested":{"x":[1,2],"y":null}}`)
	if found := r.reminders(t); len(found) != 1 {
		t.Fatalf("%+v", found)
	}
}

func TestKeysChainsPerAgent(t *testing.T) {
	w := harness(t, nil)
	a, b := w.agent("a"), w.agent("b")
	a.call(t, "a1", "probe", `{"q":1}`)
	b.call(t, "b1", "probe", `{"q":1}`)
	a.call(t, "a2", "probe", `{"q":1}`)
	b.call(t, "b2", "probe", `{"q":1}`)
	b.call(t, "b3", "probe", `{"q":1}`)
	if len(a.reminders(t)) != 0 || len(b.reminders(t)) != 1 {
		t.Fatal(a.reminders(t), b.reminders(t))
	}
}

func TestANewUserPromptResetsTheChain(t *testing.T) {
	r := harness(t, nil).agent("a1")
	r.prompt(t, "go")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "probe", `{"q":1}`)
	r.prompt(t, "again")
	r.call(t, "c3", "probe", `{"q":1}`)
	if found := r.reminders(t); len(found) != 0 {
		t.Fatalf("%+v", found)
	}
}

func TestDropsAnAgentChainOnDisposal(t *testing.T) {
	w := harness(t, map[string]any{"thresholds": []any{2}})
	first := w.agent("reused")
	first.call(t, "c1", "probe", `{"q":1}`)
	// A fresh agent with the same id is a different chain key.
	second := w.agent("reused")
	second.call(t, "c2", "probe", `{"q":1}`)
	if found := second.reminders(t); len(found) != 0 {
		t.Fatalf("%+v", found)
	}
	// Go-only: `agent/disposed` drops the chain of the agent object itself.
	coreagent.AgentEvents(w.root, first.agent, nil).Emit(coreagent.EventDisposed, coreagent.DisposedPayload{})
	first.call(t, "c3", "probe", `{"q":1}`)
	if found := first.reminders(t); len(found) != 0 {
		t.Fatalf("%+v", found)
	}
}

func TestCountsDeniedCalls(t *testing.T) {
	w := harness(t, map[string]any{"thresholds": []any{2}})
	if _, err := tools.OnPreExecute(w.root, func(context.Context, *tools.ToolExecution, func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		return tools.DenyDecision("sealed", nil), nil
	}); err != nil {
		t.Fatal(err)
	}
	r := w.agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "probe", `{"q":1}`)
	if found := r.reminders(t); len(found) != 1 {
		t.Fatalf("%+v", found)
	}
	if !r.results[1].IsError {
		t.Fatalf("%+v", r.results[1])
	}
}

func TestIgnoresDirectExecutesWithNoAgent(t *testing.T) {
	w := harness(t, map[string]any{"thresholds": []any{2}})
	direct := w.execute(tools.ToolExecutionInput{CallID: "d1", Name: "probe", Arguments: json.RawMessage(`{"q":1}`)})
	if direct.IsError || len(direct.AdditionalContexts) != 0 {
		t.Fatalf("%+v", direct)
	}
	r := w.agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	if found := r.reminders(t); len(found) != 0 {
		t.Fatalf("%+v", found)
	}
}

func TestFoldsTheReminderOntoADownstreamBlock(t *testing.T) {
	w := harness(t, map[string]any{"thresholds": []any{2}})
	if _, err := tools.OnPostExecute(w.root, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{
			Kind:     tools.DecisionBlock,
			Feedback: []llm.ContentBlock{llm.TextBlock("nope")},
			Info:     &tools.ToolErrorInfo{Name: "DownstreamPolicyError", Code: "DOWNSTREAM_BLOCKED"},
			AdditionalContexts: []llm.Message{llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("downstream-ctx")}, llm.MessageSource{Kind: "test", Raw: json.RawMessage(`{"kind":"test"}`)},
			)},
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	r := w.agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "probe", `{"q":1}`)
	found := r.reminders(t)
	if len(found) != 3 {
		t.Fatalf("%+v", found)
	}
	test := map[string]any{"kind": "test"}
	if found[0].text != "downstream-ctx" || !reflect.DeepEqual(found[0].source, test) {
		t.Fatalf("%+v", found[0])
	}
	if !strings.Contains(found[1].text, "repeating the exact same tool call") || !reflect.DeepEqual(found[1].source, guardSource("probe", "2")) {
		t.Fatalf("%+v", found[1])
	}
	if found[2].text != "downstream-ctx" || !reflect.DeepEqual(found[2].source, test) {
		t.Fatalf("%+v", found[2])
	}
	for _, result := range r.results {
		if !result.IsError || result.Error == nil || !reflect.DeepEqual(result.Error.Info, &tools.ToolErrorInfo{Name: "DownstreamPolicyError", Code: "DOWNSTREAM_BLOCKED"}) {
			t.Fatalf("%+v", result)
		}
	}
	if !reflect.DeepEqual(r.results[1].Content, []llm.ContentBlock{llm.TextBlock("nope")}) {
		t.Fatalf("%+v", r.results[1].Content)
	}
}

func TestPreservesADownstreamCanonicalValueReplacementWhileFolding(t *testing.T) {
	w := harness(t, map[string]any{"thresholds": []any{2}})
	replaced := []llm.ContentBlock{llm.TextBlock("replaced")}
	if _, err := tools.OnPostExecute(w.root, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Value: replaced, HasValue: true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	r := w.agent("a1")
	r.call(t, "c1", "probe", `{"q":1}`)
	r.call(t, "c2", "probe", `{"q":1}`)
	found := r.reminders(t)
	if len(found) != 1 || !strings.Contains(found[0].text, "repeating the exact same tool call") {
		t.Fatalf("%+v", found)
	}
	if !reflect.DeepEqual(r.results[1].Content, replaced) {
		t.Fatalf("%+v", r.results[1].Content)
	}
}

func TestConfigValidationFailsLoud(t *testing.T) {
	for _, c := range []struct {
		config map[string]any
		want   string
	}{
		{map[string]any{"thresholds": []any{}}, "must not be empty"},
		{map[string]any{"thresholds": []any{1, 3}}, "integer >= 2"},
		{map[string]any{"thresholds": []any{2.5}}, "integer >= 2"},
		{map[string]any{"thresholds": []any{3, 3}}, "duplicates"},
		{map[string]any{"argumentsPreviewChars": 0}, "argumentsPreviewChars"},
		{map[string]any{"argumentsPreviewChars": 12.5}, "argumentsPreviewChars"},
	} {
		w := spine(t)
		_, err := mount(t, w.root, &Plugin{}, c.config)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.config, err)
		}
	}
}

func TestValidationMessagesAreVerbatim(t *testing.T) {
	_, err := validateThresholds([]float64{2.5})
	if err == nil || err.Error() != "repeat-tool-reminder: invalid threshold 2.5 — every threshold must be an integer >= 2" {
		t.Fatal(err)
	}
	if canonical := canonicalize(json.RawMessage(`{"b":{"d":1,"c":[{"z":0,"y":"<&>"}]},"a":1.0,"10":true,"2":false}`)); canonical != `{"2":false,"10":true,"a":1,"b":{"c":[{"y":"<&>","z":0}],"d":1}}` {
		t.Fatal(canonical)
	}
}
