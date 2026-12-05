// Port of DSH packages/core/agent-loop/tests/loop.spec.ts remainder cases (6
// of the 34 unported: the system-prompt identity/personality/variable cases and
// the injection cases that the ported suite did not yet assert). Each test
// names the spec case it translates; see PARITY.md for what stays out.

package agentloop

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// systemPromptSection is one contributed prompt section.
func systemPromptSection(name string, order int, text string) systemprompt.PromptSection {
	return systemprompt.PromptSection{Name: name, Order: order, Text: text}
}

// systemPromptAssemblyFor is one agent's assembly context.
func systemPromptAssemblyFor(a coreagent.Agent) *systemprompt.AssembleContext {
	return &systemprompt.AssembleContext{Session: a.Session(), Scope: a}
}

// systemPromptAssemble installs a waterfall listener that mutates the
// presentation's variables before continuing (DSH `ctx.on('system-prompt/
// assemble', ...)`).
func systemPromptAssemble(h *harness, mutate func(variables map[string]*string, next func() error) error) (*cordisDisposer, error) {
	return systemprompt.OnAssemble(h.root, func(_ context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		if err := mutate(nil, func() error { return nil }); err != nil {
			return nil, err
		}
		return next()
	})
}

// cordisDisposer aliases the kernel disposer for helper signatures.
type cordisDisposer = cordis.Disposer

// requestSystemText is the request's system head ("" when absent).
func requestSystemText(request *llm.GenerateOptions) string {
	for _, message := range request.Messages {
		if message.Role == llm.RoleSystem {
			return systemText(message.Content)
		}
	}
	if request.System != nil {
		return *request.System
	}
	return ""
}

// "renders harness identity, then the persona, then tool guidance — with
// {{variables}} resolved".
func TestLoopRemainderRendersIdentityPersonaAndToolGuidance(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarnessWithPromptConfig(t, cordisRoot(t), adapter, nil, map[string]any{"personaPrefix": "You are a test agent on {{model}}."})
	if _, err := h.prompt.Section(h.root, systemPromptSection("tool:noop", 100, "Use the noop tool wisely.")); err != nil {
		t.Fatal(err)
	}
	noop, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "noop", Description: "does nothing",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, noop); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "hi")
	waitIdle(t, a)

	want := "You are an AI agent powered by DeepSeek Harness.\n\nYou are a test agent on mock.\n\nUse the noop tool wisely."
	if got := requestSystemText(adapter.Requests()[0]); got != want {
		t.Fatalf("system %q", got)
	}
	if tools := adapter.Requests()[0].Tools; len(tools) != 1 || tools[0].Name != "noop" {
		t.Fatalf("tools %+v", tools)
	}
}

// "keeps the Session directory out of system-prompt variables".
func TestLoopRemainderKeepsTheSessionDirectoryOutOfVariables(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarnessWithPromptConfig(t, cordisRoot(t), adapter, nil, map[string]any{"personaPrefix": "A coding agent."})
	handle, err := h.agents.Create(h.root, coreagent.CreateAgentOptions{
		SessionID: "s-cwd", Meta: &coreagent.CreateAgentMeta{Cwd: "/work/space"},
		AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, handle.Agent, "hi")
	waitIdle(t, handle.Agent)

	if got := requestSystemText(adapter.Requests()[0]); got != "You are an AI agent powered by DeepSeek Harness.\n\nA coding agent." {
		t.Fatalf("system %q", got)
	}
	assembly, err := h.prompt.Assemble(context.Background(), systemPromptAssemblyFor(handle.Agent))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := assembly.Variables["cwd"]; ok {
		t.Fatalf("variables %+v", assembly.Variables)
	}
}

// "contains a strict-variable render failure: the turn errors, the loop keeps
// serving turns".
func TestLoopRemainderContainsAStrictVariableRenderFailure(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok after rescue")), chunksEntry(textResponse("ok again")))
	h := newHarnessWithPromptConfig(t, cordisRoot(t), adapter, nil, map[string]any{"personaPrefix": "In {{custom_directory}}."})
	if _, err := h.prompt.Variable(h.root, "custom_directory", func(*systemprompt.AssembleContext) (string, bool) {
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reported []string
	if _, err := coreagent.OnError(h.root, func(p coreagent.ErrorPayload) error {
		mu.Lock()
		reported = append(reported, p.Error.Error())
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a1", nil)
	send(t, a, "hi")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 0 {
		t.Fatalf("requests %d", got)
	}
	mu.Lock()
	if len(reported) != 1 || !strings.Contains(reported[0], "has no value for this assembly") {
		t.Fatalf("reported %v", reported)
	}
	mu.Unlock()
	reason := turnEndReasons(t, a.Session())[0]
	if reason.Kind != session.TurnEndError || reason.Error == nil || !strings.Contains(reason.Error.Message, "no value for this assembly") {
		t.Fatalf("reason %+v", reason)
	}

	// A waterfall listener supplies the variable; the failed turn's prompt is
	// returned and served, and the loop survives.
	if _, err := systemprompt.OnAssemble(h.root, func(_ context.Context, assembly *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		rescued := "/rescued"
		assembly.Variables["custom_directory"] = &rescued
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	send(t, a, "again")
	waitIdle(t, a)

	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests %d", got)
	}
	if got := requestSystemText(adapter.Requests()[0]); !strings.Contains(got, "In /rescued.") {
		t.Fatalf("system %q", got)
	}
	if texts := logTexts(t, a.Session(), "user"); !slices.Equal(texts, []string{"hi", "again"}) {
		t.Fatalf("user texts %v", texts)
	}
	var kinds []string
	for _, reason := range turnEndReasons(t, a.Session()) {
		kinds = append(kinds, reason.Kind)
	}
	// The failed turn's prompt is served after the rescue, then the waking one.
	if !slices.Equal(kinds, []string{session.TurnEndError, session.TurnEndCompleted, session.TurnEndCompleted}) {
		t.Fatalf("turn ends %v", kinds)
	}
}

// "logs an empty system head without sending it when assembly has no
// instructions".
func TestLoopRemainderLogsAnEmptySystemHeadWithoutSendingIt(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarnessWithPromptConfig(t, cordisRoot(t), adapter, nil, nil)
	// The documented escape valve: short-circuit the waterfall with an empty
	// presentation, so the request carries no instructions.
	if _, err := systemprompt.OnAssemble(h.root, func(context.Context, *systemprompt.PromptPresentation, *systemprompt.AssembleContext, func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		return &systemprompt.PromptPresentation{Variables: map[string]*string{}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	a := h.create(t, "a-no-system", nil)
	send(t, a, "hi")
	waitIdle(t, a)

	requests := adapter.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests %d", len(requests))
	}
	if requestSystemText(requests[0]) != "" {
		t.Fatalf("system must be absent: %q", requestSystemText(requests[0]))
	}
	var roles []string
	for _, message := range requests[0].Messages {
		roles = append(roles, message.Role)
	}
	if !slices.Equal(roles, []string{llm.RoleUser}) {
		t.Fatalf("roles %v", roles)
	}
	head := eventsOf(a.Session(), session.EventSystemMessage)
	if len(head) != 1 || len(decode[session.SystemMessageData](t, head[0]).Message.Content) != 0 {
		t.Fatalf("system head %v", eventTypes(a.Session()))
	}
}

// "inject() persists structured context content verbatim with durable source".
func TestLoopRemainderInjectsStructuredContextVerbatim(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("ok")))
	h := newHarness(t, adapter, nil)
	a := h.create(t, "raw-context", nil)
	text := "<system-reminder>Additional instructions from: pkg/AGENTS.md</system-reminder>"
	if err := a.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{
		Kind: "agent-instructions", Raw: []byte(`{"kind":"agent-instructions","form":"instructions","changes":[]}`),
	})); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	var contextEvent *llm.Message
	for _, event := range eventsOf(a.Session(), session.EventUserMessage) {
		message := decode[llm.Message](t, event)
		if string(message.Source.Kind) == "agent-instructions" {
			copied := message
			contextEvent = &copied
		}
	}
	if contextEvent == nil || string(contextEvent.Source.Raw) != `{"kind":"agent-instructions","form":"instructions","changes":[]}` {
		t.Fatalf("context source %+v", contextEvent)
	}
	sent := requestText(adapter.Requests()[0])
	if !strings.Contains(sent, "Additional instructions from: pkg/AGENTS.md") || strings.Contains(sent, "<context source=") {
		t.Fatalf("request %q", sent)
	}
}

// "defers inject() during tool execution until after the tool result".
func TestLoopRemainderDefersInjectDuringToolExecution(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(toolCallResponse("c1", "noticer", map[string]any{}, "calling")),
		chunksEntry(textResponse("done")),
	)
	h := newHarness(t, adapter, nil)
	a := h.create(t, "a1", nil)
	var mu sync.Mutex
	visibleDuringTool := false
	noticer, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: "noticer", Description: "injects a notice",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ map[string]any, value string) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(value)}
			},
		},
		Execute: func(_ map[string]any, _ *tools.ToolExecution) (string, error) {
			if err := p(a, "mid-turn notice"); err != nil {
				return "", err
			}
			if err := p(a, "second notice"); err != nil {
				return "", err
			}
			mu.Lock()
			for _, event := range eventsOf(a.Session(), session.EventUserMessage) {
				if string(decode[llm.Message](t, event).Source.Kind) == "x" {
					visibleDuringTool = true
				}
			}
			mu.Unlock()
			return "ok", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, noticer); err != nil {
		t.Fatal(err)
	}
	send(t, a, "go")
	waitIdle(t, a)

	mu.Lock()
	defer mu.Unlock()
	if visibleDuringTool {
		t.Fatal("an injection must not be recorded while the tool body runs")
	}
	if got := countEvent(a.Session(), session.EventTurnStart); got != 1 {
		t.Fatalf("turn/start %d", got)
	}
	results := eventsOf(a.Session(), session.EventToolResult)
	contexts := eventsOf(a.Session(), session.EventUserMessage)
	var injected []session.SessionEvent
	for _, event := range contexts {
		if string(decode[llm.Message](t, event).Source.Kind) == "x" {
			injected = append(injected, event)
		}
	}
	if len(results) != 1 || len(injected) != 2 || results[0].Seq >= injected[0].Seq {
		t.Fatalf("order result=%d contexts=%d", len(results), len(injected))
	}
	var texts []string
	for _, event := range injected {
		texts = append(texts, decode[llm.Message](t, event).Content[0].Text)
	}
	if !slices.Equal(texts, []string{"mid-turn notice", "second notice"}) {
		t.Fatalf("injected %v", texts)
	}
	// The second request keeps the tool result ahead of both contexts.
	second := adapter.Requests()[1].Messages
	resultIndex, contextIndexes := -1, 0
	for index, message := range second {
		if message.Role == llm.RoleTool {
			resultIndex = index
		}
		for _, block := range message.Content {
			if block.Type == llm.BlockText && (strings.Contains(block.Text, "mid-turn notice") || strings.Contains(block.Text, "second notice")) && index > 0 {
				contextIndexes++
			}
		}
	}
	if resultIndex < 0 || contextIndexes != 2 {
		t.Fatalf("second request result=%d contexts=%d", resultIndex, contextIndexes)
	}
}

// p injects a plugin-sourced user context into the running agent.
func p(a *ReactLoopAgent, text string) error {
	return a.Inject(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "x"}))
}
