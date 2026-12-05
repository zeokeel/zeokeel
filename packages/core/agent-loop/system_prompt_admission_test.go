// Port of DSH packages/core/agent-loop/tests/system-prompt-admission.spec.ts:
// prompt/tool admission on a prepared route — which captured sections become
// `system/message` writes, when a new declaration series re-baselines, and what
// the provider-visible request looks like afterwards.
//
// The assertions that DSH makes through `toPiContext` (dsh-llm-pi-ai) are
// ported through `piContextView`, a test-side mirror of that module's
// text-only conversion: the spec only uses it to check the leading
// `systemPrompt` slot and the user-role `<system-reminder>` rendering of
// in-history system messages.

package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// --- harness ---

// admissionEnv is the spec's `harness()`: the real services with a "capable"
// and a "plain" route, one agent, one mutable prompt section, and a
// `system-prompt/assemble` filter that keeps only the spec's own section.
type admissionEnv struct {
	*harness
	t     *testing.T
	agent *ReactLoopAgent
	// capable and plain are the two routes the model selection switches
	// between.
	capable *mockAdapter
	plain   *mockAdapter
	// promptText is the section text provider's current value.
	promptText string
	// promptDisposer is the live `test` section registration.
	promptDisposer *cordis.Disposer
}

func okEntries(n int) []scriptEntry {
	out := make([]scriptEntry, n)
	for i := range out {
		out[i] = chunksEntry(textResponse("ok"))
	}
	return out
}

func newAdmissionEnv(t *testing.T, capable *mockAdapter) *admissionEnv {
	t.Helper()
	if capable == nil {
		capable = newMockAdapter(okEntries(8)...)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, map[string]any{"personaPrefix": "", "personaSuffix": ""})
	if _, err := h.llm.RegisterAdapter(root, []string{"capable"}, capable); err != nil {
		t.Fatal(err)
	}
	plain := newMockAdapter(okEntries(8)...)
	if _, err := h.llm.RegisterAdapter(root, []string{"plain"}, plain); err != nil {
		t.Fatal(err)
	}
	mount(t, root, pluginEntry{&Plugin{}, map[string]any{
		"agents": []any{}, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	}})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	env := &admissionEnv{harness: h, t: t, capable: capable, plain: plain, promptText: "prompt one"}
	env.registerPrompt()
	if _, err := systemprompt.OnAssemble(root, func(c context.Context, presentation *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		assembled, err := next()
		if err != nil {
			return nil, err
		}
		filtered := *assembled
		sections := []systemprompt.AssembledSection{}
		for _, section := range assembled.Sections {
			if section.Name == "test" {
				sections = append(sections, section)
			}
		}
		filtered.Sections = sections
		return &filtered, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent, err := h.loop.Create(session.SessionID("admission"), &coreagent.AgentOptions{Provider: "capable", Model: "model"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.agent = agent.(*ReactLoopAgent)
	if _, err := coreagent.InstallModelSelection(env.agent.ctx); err != nil {
		t.Fatal(err)
	}
	// The provider sees history derived from copied source events, not the live
	// projection's cached state.
	if _, err := root.OnWaterfall(llm.EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		request, _ := args[0].(*llm.GenerateOptions)
		env.assertReplayRequest(request)
		return next.Next()
	}); err != nil {
		t.Fatal(err)
	}
	return env
}

func (e *admissionEnv) assertReplayRequest(request *llm.GenerateOptions) {
	e.t.Helper()
	if request == nil {
		e.t.Error("llm/stream without a request")
		return
	}
	subject, ok := e.store.Get(session.SessionID(request.SessionID))
	if !ok {
		e.t.Errorf("llm/stream for unknown session %q", request.SessionID)
		return
	}
	events := subject.SnapshotEvents(0, -1)
	replay, err := session.NewSession(subject.ID(), events, nil, nil, e.store.MessageProjections())
	if err != nil {
		e.t.Errorf("replay session: %v", err)
		return
	}
	want, err := replay.DeriveMessages()
	if err != nil {
		e.t.Errorf("replay derive: %v", err)
		return
	}
	if !reflect.DeepEqual(request.Messages, want) {
		e.t.Errorf("request messages differ from the replayed derivation:\n got %d messages\nwant %d", len(request.Messages), len(want))
	}
	if request.System != nil {
		e.t.Errorf("request.system = %q, want absent", *request.System)
	}
}

func (e *admissionEnv) setPrompt(text string) { e.promptText = text }

// registerPrompt registers the `test` section (DSH `registerPrompt()`).
func (e *admissionEnv) registerPrompt() {
	e.t.Helper()
	replacement := ""
	retirement := "These instructions no longer apply."
	disposer, err := e.prompt.Section(e.root, systemprompt.PromptSection{
		Name:        "test",
		TextFunc:    func(*systemprompt.AssembleContext) string { return e.promptText },
		Replacement: &replacement,
		Order:       0,
		Retirement:  &retirement,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.promptDisposer = disposer
}

// disposePrompt retires the current `test` section registration.
func (e *admissionEnv) disposePrompt() {
	if e.promptDisposer == nil {
		return
	}
	e.promptDisposer.Dispose()
	e.promptDisposer = nil
}

// registerTool registers one content tool through the real tools service
// (DSH `registerTool(ctx, name, description = name + " tool")`).
func (e *admissionEnv) registerTool(name string, description ...string) *cordis.Disposer {
	e.t.Helper()
	text := name + " tool"
	if len(description) > 0 {
		text = description[0]
	}
	return namedContentTool(e.t, e.harness, name, text, nil)
}

// send delivers one user message and waits for the agent to become idle.
func (e *admissionEnv) send(text string) {
	e.t.Helper()
	send(e.t, e.agent, text)
	waitIdle(e.t, e.agent)
}

func (e *admissionEnv) lastCapableRequest() *llm.GenerateOptions {
	e.t.Helper()
	requests := e.capable.Requests()
	if len(requests) == 0 {
		e.t.Fatal("capable adapter received no request")
	}
	return requests[len(requests)-1]
}

func (e *admissionEnv) capableRequest(index int) *llm.GenerateOptions {
	e.t.Helper()
	requests := e.capable.Requests()
	if index < 0 || index >= len(requests) {
		e.t.Fatalf("capable request %d of %d", index, len(requests))
	}
	return requests[index]
}

// --- request-shape helpers ---

// systemTexts is the spec's `systemTexts()`: the text blocks of every system
// message in order.
func systemTexts(request *llm.GenerateOptions) [][]string {
	out := [][]string{}
	for _, message := range request.Messages {
		if message.Role != llm.RoleSystem {
			continue
		}
		texts := []string{}
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				texts = append(texts, block.Text)
			}
		}
		out = append(out, texts)
	}
	return out
}

func requireSystemTexts(t *testing.T, request *llm.GenerateOptions, want [][]string) {
	t.Helper()
	if got := systemTexts(request); !reflect.DeepEqual(got, want) {
		t.Fatalf("system texts = %q, want %q", got, want)
	}
}

func developerTexts(request *llm.GenerateOptions) [][]string {
	out := [][]string{}
	for _, message := range request.Messages {
		if message.Role != llm.RoleDeveloper {
			continue
		}
		texts := []string{}
		for _, block := range message.Content {
			texts = append(texts, block.Type+":"+block.ToolName)
		}
		out = append(out, texts)
	}
	return out
}

func toolByName(t *testing.T, request *llm.GenerateOptions, name string) *llm.ToolSchema {
	t.Helper()
	for i := range request.Tools {
		if request.Tools[i].Name == name {
			return &request.Tools[i]
		}
	}
	return nil
}

// requirePrefix fails unless request starts with every message of previous.
func requirePrefix(t *testing.T, request, previous *llm.GenerateOptions) {
	t.Helper()
	if len(previous.Messages) > len(request.Messages) {
		t.Fatalf("request has %d messages, previous %d", len(request.Messages), len(previous.Messages))
	}
	if got, want := request.Messages[:len(previous.Messages)], previous.Messages; !reflect.DeepEqual(got, want) {
		t.Fatalf("request does not extend the previous wire prefix")
	}
}

func lastHeaderData(t *testing.T, s *session.Session) session.RequestHeaderData {
	t.Helper()
	headers := eventsOf(s, session.EventRequestHeader)
	if len(headers) == 0 {
		t.Fatalf("no request/header in %v", eventTypes(s))
	}
	return decode[session.RequestHeaderData](t, headers[len(headers)-1])
}

func systemMessageEvents(t *testing.T, s *session.Session) []session.SessionEvent {
	t.Helper()
	return eventsOf(s, session.EventSystemMessage)
}

// --- pi-ai conversion view ---

// piMessageView is the part of pi-ai's message vocabulary this spec asserts.
type piMessageView struct {
	Role string
	Text string
}

// piContextView is the part of pi-ai's Context this spec asserts.
type piContextView struct {
	SystemPrompt string
	Messages     []piMessageView
}

// systemText joins one message's text blocks the way dsh-llm-pi-ai's
// `systemText` does (blank-line separator, trimmed, empty blocks dropped).
func systemText(content []llm.ContentBlock) string {
	return llm.ExtractTextContent(content, llm.ExtractTextOptions{Separator: "\n\n", Trim: true})
}

// piContextOf mirrors `toPiContext` from dsh-llm-pi-ai/src/context.ts for the
// text-only requests these cases build: no images and no
// mid-conversation-system capability, so later system text renders as a
// user-role `<system-reminder>`. The real conversion is covered by that
// package's own tests.
func piContextOf(request *llm.GenerateOptions) piContextView {
	parts := []string{}
	if request.System != nil && *request.System != "" {
		parts = append(parts, *request.System)
	}
	end := 0
	for _, message := range request.Messages {
		if message.Role != llm.RoleSystem {
			break
		}
		if text := systemText(message.Content); text != "" {
			parts = append(parts, text)
		}
		end++
	}
	view := piContextView{SystemPrompt: strings.Join(parts, "\n\n")}
	for _, message := range request.Messages[end:] {
		switch message.Role {
		case llm.RoleSystem:
			content := systemText(message.Content)
			if content == "" {
				continue
			}
			reminder := strings.ReplaceAll(content, "</system-reminder>", `<\/system-reminder>`)
			view.Messages = append(view.Messages, piMessageView{Role: "user", Text: "<system-reminder>\n" + reminder + "\n</system-reminder>"})
		case llm.RoleDeveloper:
			view.Messages = append(view.Messages, piMessageView{Role: "system", Text: systemText(message.Content)})
		default:
			view.Messages = append(view.Messages, piMessageView{Role: message.Role, Text: systemText(message.Content)})
		}
	}
	return view
}

func userTextsOf(view piContextView) []string {
	out := []string{}
	for _, message := range view.Messages {
		if message.Role == "user" {
			out = append(out, message.Text)
		}
	}
	return out
}

// expectPlain is the spec's `expectPlain`: one leading system prompt, and no
// in-history copy of an earlier prompt text.
func expectPlain(t *testing.T, request *llm.GenerateOptions, prompt string) {
	t.Helper()
	requireSystemTexts(t, request, [][]string{{prompt}})
	converted := piContextOf(request)
	if converted.SystemPrompt != prompt {
		t.Fatalf("pi systemPrompt = %q, want %q", converted.SystemPrompt, prompt)
	}
	for _, text := range userTextsOf(converted) {
		if text == "prompt one" || text == "prompt two" {
			t.Fatalf("pi user message repeats a prompt: %q", text)
		}
	}
}

// --- compaction ---

// compact is the spec's `compact()`: log a compaction over the surface range
// [start, end] and replace it with one compacted-history user message.
func (e *admissionEnv) compact(start, end session.SessionSeq, turn *int) {
	e.t.Helper()
	e.compactOn(e.agent.Session(), start, end, turn)
}

// compactOn is compact on an explicit Session (a resumed agent's history).
func (e *admissionEnv) compactOn(s *session.Session, start, end session.SessionSeq, turn *int) {
	e.t.Helper()
	nodes := s.Surface().Nodes()
	startIndex := -1
	endIndex := -1
	for index, seq := range nodes {
		if seq == start {
			startIndex = index
		}
		if seq == end {
			endIndex = index
		}
	}
	if startIndex < 0 || endIndex < 0 || startIndex > endIndex {
		e.t.Fatalf("compact range %d..%d not in surface %v", start, end, nodes)
	}
	shadowed := append([]session.SessionSeq{}, nodes[startIndex:endIndex+1]...)
	compactionID := fmt.Sprintf("compact-%d", s.Seq())
	var turnValue any
	if turn != nil {
		turnValue = *turn
	}
	opening, err := s.Append("compaction/start", map[string]any{"compactionId": compactionID, "turn": turnValue}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	summary, err := s.Append("compaction/summary", map[string]any{
		"compactionId": compactionID,
		"summary":      []any{map[string]any{"type": "text", "text": "compacted history"}},
		"shadowedRange": map[string]any{
			"start": float64(start), "end": float64(end),
		},
		"shadowedSeqs": shadowed, "shadowedTokenCount": 0, "provider": "capable", "model": "model",
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	sourceSeqs := append([]session.SessionSeq{opening.Seq, summary.Seq}, shadowed...)
	if _, err := s.Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted history")},
			llm.MessageSource{Kind: "compact-checkpoint"}),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(start, end), SourceEventSeqs: sourceSeqs}); err != nil {
		e.t.Fatal(err)
	}
	if _, err := s.Append("compaction/end", map[string]any{"compactionId": compactionID, "turn": turnValue}, nil); err != nil {
		e.t.Fatal(err)
	}
}

// --- cases ---

func TestSystemPromptAdmissionPreservesEarlierInputAndDefersAdditions(t *testing.T) {
	for _, toolUpdate := range []string{llm.ToolUpdateAdditionOnly, llm.ToolUpdateInHistory} {
		for _, timing := range []string{"simultaneous", "after-prompt-update"} {
			t.Run(toolUpdate+"/"+timing, func(t *testing.T) {
				env := newAdmissionEnv(t, nil)
				env.capable.toolUpdate = toolUpdate
				env.registerTool("search")
				env.send("first")
				env.setPrompt("prompt two")
				if timing == "after-prompt-update" {
					env.send("second")
				}
				previous := env.lastCapableRequest()

				env.registerTool("fetch")
				env.send("add fetch")
				request := env.lastCapableRequest()
				requirePrefix(t, request, previous)
				requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
				if tool := toolByName(t, request, "fetch"); tool == nil || !tool.DeferLoading {
					t.Fatalf("fetch declaration = %+v, want deferred", tool)
				}
				if got := developerTexts(request); !reflect.DeepEqual(got, [][]string{{"tool-addition:fetch"}}) {
					t.Fatalf("developer updates = %v", got)
				}
				header := lastHeaderData(t, env.agent.Session())
				if header.Reason != session.HeaderChange || header.StartsSeries {
					t.Fatalf("header = %+v", header)
				}
			})
		}
	}
}

func TestSystemPromptAdmissionPreservesSectionHistoryWithoutNativeSystemUpdates(t *testing.T) {
	for _, toolUpdate := range []string{llm.ToolUpdateAdditionOnly, llm.ToolUpdateInHistory} {
		t.Run(toolUpdate, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.capable.toolUpdate = toolUpdate
			env.registerTool("search")
			env.send("first")
			env.setPrompt("prompt two")
			env.send("second")
			env.capable.systemPromptUpdate = ""
			env.registerTool("fetch")
			env.send("add fetch")
			request := env.lastCapableRequest()
			requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
			found := false
			for _, message := range piContextOf(request).Messages {
				if message.Role == "user" && message.Text == "<system-reminder>\nprompt two\n</system-reminder>" {
					found = true
				}
			}
			if !found {
				t.Fatalf("pi history has no prompt-two reminder: %v", piContextOf(request).Messages)
			}
			if tool := toolByName(t, request, "fetch"); tool == nil || !tool.DeferLoading {
				t.Fatalf("fetch declaration = %+v, want deferred", tool)
			}
		})
	}
}

func TestSystemPromptAdmissionRebuildsDeclarationsAtASeriesStart(t *testing.T) {
	for _, toolUpdate := range []string{llm.ToolUpdateAdditionOnly, llm.ToolUpdateInHistory} {
		for _, reason := range []string{"explicit", "replacement"} {
			t.Run(toolUpdate+"/"+reason, func(t *testing.T) {
				env := newAdmissionEnv(t, nil)
				env.capable.toolUpdate = toolUpdate
				env.send("first")
				env.setPrompt("prompt two")
				env.send("second")
				if reason == "explicit" {
					if _, err := coreagent.OnWaterfall(env.root, coreagent.EventPreStep, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
						decision, err := next()
						if err != nil {
							return decision, err
						}
						if decision.Kind == coreagent.DecisionEnter {
							decision.StartsRequestSeries = true
						}
						return decision, nil
					}); err != nil {
						t.Fatal(err)
					}
				} else {
					seq := firstSurfaceNodeOfType(t, env.agent.Session(), session.EventUserMessage)
					if _, err := env.agent.Session().Append(session.EventUserMessage,
						llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted history")},
							llm.MessageSource{Kind: "test-compaction"}),
						&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(seq, seq), SourceEventSeqs: []session.SessionSeq{seq}}); err != nil {
						t.Fatal(err)
					}
				}
				env.registerTool("fetch")
				env.send("add fetch")

				request := env.capableRequest(len(env.capable.Requests()) - 1)
				previous := env.capableRequest(len(env.capable.Requests()) - 2)
				requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
				if !reflect.DeepEqual(request.Messages[0], previous.Messages[0]) {
					t.Fatalf("message 0 moved:\n got %+v\nwant %+v", request.Messages[0], previous.Messages[0])
				}
				if tool := toolByName(t, request, "fetch"); tool == nil || tool.DeferLoading {
					t.Fatalf("fetch declaration = %+v, want immediate", tool)
				}
				if got := developerTexts(request); len(got) != 0 {
					t.Fatalf("developer updates = %v", got)
				}
				header := lastHeaderData(t, env.agent.Session())
				if header.Reason != session.HeaderChange || !header.StartsSeries {
					t.Fatalf("header = %+v", header)
				}
			})
		}
	}
}

func TestSystemPromptAdmissionRebuildsRetainedDeclarationsAfterADefinitionChange(t *testing.T) {
	for _, toolUpdate := range []string{llm.ToolUpdateAdditionOnly, llm.ToolUpdateInHistory} {
		t.Run(toolUpdate, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.capable.toolUpdate = toolUpdate
			disposeSearch := env.registerTool("search")
			env.send("first")
			env.setPrompt("prompt two")
			env.registerTool("fetch")
			env.send("add fetch")
			if tool := toolByName(t, env.lastCapableRequest(), "fetch"); tool == nil || !tool.DeferLoading {
				t.Fatalf("fetch declaration = %+v, want deferred", tool)
			}

			disposeSearch.Dispose()
			env.registerTool("search", "updated search tool")
			env.send("use updated search")
			request := env.lastCapableRequest()
			got := [][3]any{}
			for _, tool := range request.Tools {
				got = append(got, [3]any{tool.Name, tool.Description, tool.DeferLoading})
			}
			want := [][3]any{{"fetch", "fetch tool", false}, {"search", "updated search tool", false}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("tool declarations = %v, want %v", got, want)
			}
			if request.ToolHistory == nil || len(request.ToolHistory.Updates) != 0 {
				t.Fatalf("tool history = %+v, want no updates", request.ToolHistory)
			}
			if got := developerTexts(request); len(got) != 0 {
				t.Fatalf("developer updates = %v", got)
			}
			requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
		})
	}
}

// firstSurfaceNodeOfType returns the first surface node whose event has
// eventType.
func firstSurfaceNodeOfType(t *testing.T, s *session.Session, eventType string) session.SessionSeq {
	t.Helper()
	for _, seq := range s.Surface().Nodes() {
		if event, ok := s.EventAt(seq); ok && event.Type == eventType {
			return seq
		}
	}
	t.Fatalf("no %s node in surface", eventType)
	return 0
}

func lastSurfaceNodeOfType(t *testing.T, s *session.Session, eventType string) session.SessionSeq {
	t.Helper()
	nodes := s.Surface().Nodes()
	for index := len(nodes) - 1; index >= 0; index-- {
		if event, ok := s.EventAt(nodes[index]); ok && event.Type == eventType {
			return nodes[index]
		}
	}
	t.Fatalf("no %s node in surface", eventType)
	return 0
}

// --- listener and route helpers ---

const retirementNotice = "These instructions no longer apply."

func strPointer(value string) *string { return &value }

func floatPointer(value float64) *float64 { return &value }

func (e *admissionEnv) sendTo(agent coreagent.Agent, text string) {
	e.t.Helper()
	send(e.t, agent, text)
	waitIdle(e.t, agent)
}

func (e *admissionEnv) selectModel(selection coreagent.ModelSelection) {
	e.t.Helper()
	if err := e.agent.Model().Select(selection); err != nil {
		e.t.Fatal(err)
	}
}

func (e *admissionEnv) onPreStep(listener func(context.Context, coreagent.PreStepPayload, func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error)) *cordis.Disposer {
	e.t.Helper()
	disposer, err := coreagent.OnWaterfall[coreagent.PreStepPayload, coreagent.PreStepDecision](e.root, coreagent.EventPreStep, listener)
	if err != nil {
		e.t.Fatal(err)
	}
	return disposer
}

func (e *admissionEnv) onRequest(listener func(context.Context, coreagent.RequestPayload, func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error)) *cordis.Disposer {
	e.t.Helper()
	disposer, err := coreagent.OnWaterfall[coreagent.RequestPayload, llm.LlmCallConfig](e.root, coreagent.EventRequest, listener)
	if err != nil {
		e.t.Fatal(err)
	}
	return disposer
}

func (e *admissionEnv) onRequestError(listener func(coreagent.RequestErrorPayload) *coreagent.RequestErrorAction) *cordis.Disposer {
	e.t.Helper()
	disposer, err := coreagent.OnWaterfall[coreagent.RequestErrorPayload, *coreagent.RequestErrorAction](e.root, coreagent.EventRequestError,
		func(_ context.Context, payload coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
			return listener(payload), nil
		})
	if err != nil {
		e.t.Fatal(err)
	}
	return disposer
}

// countAssemblies counts subsequent `system-prompt/assemble` runs.
func (e *admissionEnv) countAssemblies() func() int {
	e.t.Helper()
	var mu sync.Mutex
	count := 0
	if _, err := systemprompt.OnAssemble(e.root, func(_ context.Context, presentation *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		mu.Lock()
		count++
		mu.Unlock()
		return next()
	}); err != nil {
		e.t.Fatal(err)
	}
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

// --- remaining cases ---

func TestSystemPromptAdmissionKeepsRegistrationRetirementAcrossHistory(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.send("first")
	env.setPrompt("prompt two")
	env.send("second")
	env.disposePrompt()
	env.send("retire")
	texts := systemTexts(env.lastCapableRequest())
	if len(texts) != 3 {
		t.Fatalf("system texts = %q, want 3", texts)
	}
	if got := texts[len(texts)-1]; !reflect.DeepEqual(got, []string{retirementNotice}) {
		t.Fatalf("last system text = %q", got)
	}
	count := len(systemMessageEvents(t, env.agent.Session()))
	env.send("still retired")

	seeded, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID:    session.SessionID("retired-resume"),
		AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "model"},
		Seed:         env.agent.Session().SnapshotEvents(0, -1),
	})
	if err != nil {
		t.Fatal(err)
	}
	resumed := seeded.Agent.(*ReactLoopAgent)
	env.sendTo(resumed, "resume")
	if got := len(systemMessageEvents(t, resumed.Session())); got != count {
		t.Fatalf("resumed system messages = %d, want %d", got, count)
	}
	env.registerPrompt()
	env.setPrompt("restored instruction")
	env.sendTo(resumed, "restore")
	texts = systemTexts(env.lastCapableRequest())
	if got := texts[len(texts)-1]; !reflect.DeepEqual(got, []string{"restored instruction"}) {
		t.Fatalf("last system text = %q", got)
	}
}

func TestSystemPromptAdmissionKeepsSurvivingPromptVersionsAtASeriesStart(t *testing.T) {
	for _, reason := range []string{"explicit", "tools"} {
		t.Run(reason, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.send("first")
			env.setPrompt("prompt two")
			env.send("second")
			if reason == "explicit" {
				env.onPreStep(func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
					decision, err := next()
					if err != nil {
						return decision, err
					}
					if decision.Kind == coreagent.DecisionEnter {
						decision.StartsRequestSeries = true
					}
					return decision, nil
				})
			} else {
				env.registerTool("extra")
			}
			env.send("third")
			previous := env.capableRequest(1)
			request := env.capableRequest(2)
			requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
			requirePrefix(t, request, previous)
			header := lastHeaderData(t, env.agent.Session())
			wantReason := session.HeaderChange
			if reason == "explicit" {
				wantReason = session.HeaderSeries
			}
			if header.Reason != wantReason {
				t.Fatalf("header reason = %q, want %q", header.Reason, wantReason)
			}
			if reason == "tools" {
				if header.StartsSeries {
					t.Fatalf("tools header starts a series: %+v", header)
				}
				if got := toolNamesInRequest(request); !reflect.DeepEqual(got, []string{"extra"}) {
					t.Fatalf("tools = %v", got)
				}
			}
		})
	}
}

func TestSystemPromptAdmissionKeepsTheCachedPrefixAtACompactionSeriesStart(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.send("first")
	env.setPrompt("prompt two")
	env.send("second")
	previous := env.capableRequest(1)

	seq := lastSurfaceNodeOfType(t, env.agent.Session(), session.EventUserMessage)
	if _, err := env.agent.Session().Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted history")}, llm.MessageSource{Kind: "test-compaction"}),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(seq, seq), SourceEventSeqs: []session.SessionSeq{seq}}); err != nil {
		t.Fatal(err)
	}
	env.send("third")

	request := env.capableRequest(2)
	requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
	shared := len(previous.Messages) - 1
	if !reflect.DeepEqual(request.Messages[:shared], previous.Messages[:shared]) {
		t.Fatalf("shared wire prefix changed")
	}
}

func TestSystemPromptAdmissionDefersDisposalDuringAFailedRequest(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(errorResponse("CONTEXT_LENGTH", "context window exceeded")),
		chunksEntry(textResponse("retried")),
		chunksEntry(textResponse("next")),
	)
	env := newAdmissionEnv(t, adapter)
	assemblies := env.countAssemblies()
	env.onRequestError(func(coreagent.RequestErrorPayload) *coreagent.RequestErrorAction {
		env.disposePrompt()
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}
	})
	env.send("first")
	requests := adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	if !reflect.DeepEqual(requests[1].Messages, requests[0].Messages) {
		t.Fatalf("retry rebuilt the messages")
	}
	expectPlain(t, requests[1], "prompt one")
	if got := assemblies(); got != 1 {
		t.Fatalf("assemblies = %d", got)
	}
	env.send("next")
	requireSystemTexts(t, adapter.Requests()[2], [][]string{{"prompt one"}, {retirementNotice}})
	if got := assemblies(); got != 2 {
		t.Fatalf("assemblies = %d", got)
	}
}

func TestSystemPromptAdmissionRetainsTheCapturedSourceWhenDisposedDuringPreparation(t *testing.T) {
	for _, stage := range []string{"request", "prepare"} {
		t.Run(stage, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			if stage == "request" {
				env.onRequest(func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
					env.disposePrompt()
					return next()
				})
			} else {
				env.capable.resolveHook = env.disposePrompt
			}
			env.send("captured before disposal")
			expectPlain(t, env.capableRequest(0), "prompt one")
			env.send("retire on the next step")
			requireSystemTexts(t, env.capableRequest(1), [][]string{{"prompt one"}, {retirementNotice}})
		})
	}
}

func TestSystemPromptAdmissionDiscardsARejectedAssemblyWithoutRetiring(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	reject := true
	env.onPreStep(func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if !reject {
			return next()
		}
		reject = false
		env.disposePrompt()
		return coreagent.PreStepDecision{Kind: coreagent.DecisionReject}, nil
	})
	env.send("rejected")
	if got := len(env.capable.Requests()); got != 0 {
		t.Fatalf("requests = %d", got)
	}
	if got := systemMessageEvents(t, env.agent.Session()); len(got) != 0 {
		t.Fatalf("system messages = %d", len(got))
	}
	env.send("source is gone")
	requireSystemTexts(t, env.capableRequest(0), [][]string{})
	env.registerPrompt()
	env.setPrompt("newly registered")
	env.send("source returns")
	requireSystemTexts(t, env.capableRequest(1), [][]string{{"newly registered"}})
}

func TestSystemPromptAdmissionRebuildsOnceBeforeACompactionRetry(t *testing.T) {
	for _, retainLatest := range []bool{false, true} {
		t.Run(fmt.Sprintf("latest-update-survives=%v", retainLatest), func(t *testing.T) {
			adapter := newMockAdapter(
				chunksEntry(textResponse("one")),
				chunksEntry(textResponse("two")),
				chunksEntry(errorResponse("CONTEXT_LENGTH", "context window exceeded")),
				chunksEntry(errorResponse("CONTEXT_LENGTH", "context window exceeded")),
				chunksEntry(textResponse("done")),
			)
			env := newAdmissionEnv(t, adapter)
			env.send("first")
			env.setPrompt("prompt two")
			env.send("second")
			env.setPrompt("prompt three")
			assemblies := env.countAssemblies()
			preSteps := 0
			env.onPreStep(func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
				preSteps++
				return next()
			})
			attempts := 0
			env.onRequestError(func(payload coreagent.RequestErrorPayload) *coreagent.RequestErrorAction {
				if payload.Failure.Code != "CONTEXT_LENGTH" {
					t.Errorf("failure code = %q", payload.Failure.Code)
				}
				if attempts == 0 {
					s := env.agent.Session()
					nodes := s.Surface().Nodes()
					var systems []session.SessionSeq
					for _, seq := range nodes {
						if event, ok := s.EventAt(seq); ok && event.Type == session.EventSystemMessage {
							systems = append(systems, seq)
						}
					}
					end := systems[len(systems)-1]
					if retainLatest {
						end = systems[len(systems)-2]
					}
					turn := 3
					env.compact(nodes[1], end, &turn)
				}
				attempts++
				env.setPrompt("not admitted until next step")
				return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}
			})
			env.send("third")
			requests := adapter.Requests()
			if len(requests) != 5 {
				t.Fatalf("requests = %d", len(requests))
			}
			if got := assemblies(); got != 1 {
				t.Fatalf("assemblies = %d", got)
			}
			if preSteps != 1 {
				t.Fatalf("pre-steps = %d", preSteps)
			}
			adapter.mu.Lock()
			resolves := adapter.resolveCalls
			adapter.mu.Unlock()
			if resolves != 5 {
				t.Fatalf("resolveModel calls = %d", resolves)
			}
			texts := systemTexts(requests[3])
			if len(texts) != 1 || !reflect.DeepEqual(texts[0], []string{"prompt three"}) {
				t.Fatalf("retry system texts = %q", texts)
			}
			if !reflect.DeepEqual(requests[4].Messages, requests[3].Messages) {
				t.Fatalf("second retry rebuilt the messages")
			}
			last := requests[3].Messages[len(requests[3].Messages)-1]
			if !reflect.DeepEqual(last.Content, []llm.ContentBlock{llm.TextBlock("third")}) {
				t.Fatalf("last retry message = %+v", last)
			}
			s := env.agent.Session()
			if got := len(eventsOf(s, session.EventStepStart)); got != 3 {
				t.Fatalf("steps = %d", got)
			}
			userInputs := 0
			for _, event := range eventsOf(s, session.EventUserMessage) {
				if decode[llm.Message](t, event).Source.Kind == "user" {
					userInputs++
				}
			}
			if userInputs != 3 {
				t.Fatalf("user inputs = %d", userInputs)
			}
			var reasons []session.RequestHeaderReason
			for _, event := range eventsOf(s, session.EventRequestHeader) {
				reasons = append(reasons, decode[session.RequestHeaderData](t, event).Reason)
			}
			if !reflect.DeepEqual(reasons, []session.RequestHeaderReason{session.HeaderInitial, session.HeaderSeries}) {
				t.Fatalf("header reasons = %v", reasons)
			}
			thirdTurn := 0
			for _, event := range systemMessageEvents(t, s) {
				if decode[session.SystemMessageData](t, event).Turn == 3 {
					thirdTurn++
				}
			}
			want := 2
			if retainLatest {
				want = 3
			}
			if thirdTurn != want {
				t.Fatalf("turn-3 system messages = %d, want %d", thirdTurn, want)
			}
		})
	}
}

func TestSystemPromptAdmissionRebuildsFromCapturedSectionsAfterCompaction(t *testing.T) {
	for _, stage := range []string{"pre-step", "request"} {
		t.Run(stage, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.send("first")
			env.setPrompt("captured before compaction")
			assemblies := env.countAssemblies()
			rebuild := func() {
				seq := firstSurfaceNodeOfType(t, env.agent.Session(), session.EventUserMessage)
				turn := 2
				env.compact(seq, seq, &turn)
				env.setPrompt("updated after compaction")
			}
			var dispose *cordis.Disposer
			if stage == "pre-step" {
				dispose = env.onPreStep(func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
					rebuild()
					return next()
				})
			} else {
				dispose = env.onRequest(func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
					rebuild()
					return next()
				})
			}
			env.send("compact before admission")
			expectPlain(t, env.capableRequest(1), "captured before compaction")
			if got := assemblies(); got != 1 {
				t.Fatalf("assemblies = %d", got)
			}
			if got := len(systemMessageEvents(t, env.agent.Session())); got != 2 {
				t.Fatalf("system messages = %d", got)
			}
			dispose.Dispose()
			env.send("next checkpoint")
			requireSystemTexts(t, env.capableRequest(2), [][]string{{"captured before compaction"}, {"updated after compaction"}})
			if got := len(systemMessageEvents(t, env.agent.Session())); got != 3 {
				t.Fatalf("system messages = %d", got)
			}
		})
	}
}

func TestSystemPromptAdmissionRecoversDeferredRebuildingFromSeededHistory(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.send("first")
	env.setPrompt("prompt two")
	env.send("second")
	seq := firstSurfaceNodeOfType(t, env.agent.Session(), session.EventUserMessage)
	env.compact(seq, seq, nil)
	seed := env.agent.Session().SnapshotEvents(0, -1)
	if got := len(systemMessageEvents(t, env.agent.Session())); got != 2 {
		t.Fatalf("seeded system messages = %d", got)
	}
	resumedHandle, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID:    session.SessionID("compacted-resume"),
		AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "model"},
		Seed:         seed,
	})
	if err != nil {
		t.Fatal(err)
	}
	resumed := resumedHandle.Agent.(*ReactLoopAgent)
	env.setPrompt("uncommitted current text")
	env.sendTo(resumed, "resume")
	expectPlain(t, env.lastCapableRequest(), "uncommitted current text")

	writes := systemMessageEvents(t, resumed.Session())
	if len(writes) < 2 {
		t.Fatalf("resumed system messages = %d", len(writes))
	}
	var contents [][]llm.ContentBlock
	for _, event := range writes[2:] {
		contents = append(contents, decode[session.SystemMessageData](t, event).Message.Content)
	}
	wantContents := [][]llm.ContentBlock{{}, {llm.TextBlock("uncommitted current text")}}
	if !reflect.DeepEqual(contents, wantContents) {
		t.Fatalf("rebuild writes = %+v, want %+v", contents, wantContents)
	}
	for _, event := range writes[2:] {
		if event.SurfaceOp == nil || !event.SurfaceOp.Replace {
			t.Fatalf("rebuild write %d is not a replacement", event.Seq)
		}
	}
	env.sendTo(resumed, "continue")
	if got := len(systemMessageEvents(t, resumed.Session())); got != 4 {
		t.Fatalf("system messages = %d", got)
	}
	latestUser := lastSurfaceNodeOfType(t, resumed.Session(), session.EventUserMessage)
	env.compactOn(resumed.Session(), latestUser, latestUser, nil)
	env.sendTo(resumed, "compact again")
	expectPlain(t, env.lastCapableRequest(), "uncommitted current text")
	if got := len(systemMessageEvents(t, resumed.Session())); got != 5 {
		t.Fatalf("system messages = %d", got)
	}
}

func TestSystemPromptAdmissionAdmitsAFullPromptAfterCompactingAnImportedConversation(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	s := env.agent.Session()
	input, err := s.Append(session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("imported conversation")}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	env.compact(input.Seq, input.Seq, nil)
	env.send("continue")
	requireSystemTexts(t, env.capableRequest(0), [][]string{{"prompt one"}})
	env.send("continue again")
	if got := len(systemMessageEvents(t, s)); got != 1 {
		t.Fatalf("system messages = %d", got)
	}
	systemSeq := firstSurfaceNodeOfType(t, s, session.EventSystemMessage)
	nodes := s.Surface().Nodes()
	env.compact(nodes[0], systemSeq, nil)
	env.send("rebuild a removed system node")
	env.send("no repeated rebuild")
	if got := len(systemMessageEvents(t, s)); got != 2 {
		t.Fatalf("system messages = %d", got)
	}
}

func TestSystemPromptAdmissionPreservesSectionHistoryAcrossARouteChange(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%v", changed), func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.send("first")
			env.setPrompt("prompt two")
			env.send("second")
			env.selectModel(coreagent.ModelSelection{Provider: "plain", Model: "model"})
			if changed {
				env.setPrompt("prompt three")
			}
			env.send("third")
			want := 2
			if changed {
				want = 3
			}
			if got := len(systemTexts(env.plain.requests[0])); got != want {
				t.Fatalf("plain system texts = %d, want %d", got, want)
			}
			for _, event := range systemMessageEvents(t, env.agent.Session()) {
				if event.SurfaceOp != nil && event.SurfaceOp.Replace {
					t.Fatalf("route change rewrote a system node at %d", event.Seq)
				}
			}
			env.send("fourth")
			if got, want := systemTexts(env.plain.requests[1]), systemTexts(env.plain.requests[0]); !reflect.DeepEqual(got, want) {
				t.Fatalf("plain history = %q, want %q", got, want)
			}
		})
	}
}

func TestSystemPromptAdmissionAppendsOnTheFirstCapableRequestAfterAPlainRoute(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.selectModel(coreagent.ModelSelection{Provider: "plain", Model: "model"})
	env.send("first")
	env.selectModel(coreagent.ModelSelection{Provider: "capable", Model: "model"})
	env.setPrompt("prompt two")
	env.send("second")
	requireSystemTexts(t, env.capableRequest(0), [][]string{{"prompt one"}, {"prompt two"}})
	messages := env.capableRequest(0).Messages
	roles := make([]string, len(messages))
	for i, message := range messages {
		roles[i] = message.Role
	}
	if want := []string{"system", "user", "assistant", "system", "user", "user"}; !reflect.DeepEqual(roles, want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	notice := "[model changed: assistant turns above this point were generated by plain/model; the session continues with capable/model]"
	tail := messages[len(messages)-2:]
	if !reflect.DeepEqual(tail[0].Content, []llm.ContentBlock{llm.TextBlock("second")}) {
		t.Fatalf("penultimate message = %+v", tail[0])
	}
	if !reflect.DeepEqual(tail[1].Content, []llm.ContentBlock{llm.TextBlock(notice)}) {
		t.Fatalf("notice = %+v", tail[1])
	}
	notices := []session.SessionEvent{}
	for _, event := range eventsOf(env.agent.Session(), session.EventUserMessage) {
		if decode[llm.Message](t, event).Source.Kind == "model-selection" {
			notices = append(notices, event)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("notices = %d", len(notices))
	}
	data := decode[llm.Message](t, notices[0])
	if !reflect.DeepEqual(data.Content, []llm.ContentBlock{llm.TextBlock(notice)}) {
		t.Fatalf("notice content = %+v", data.Content)
	}
	var source struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(data.Source.Raw, &source); err != nil {
		t.Fatal(err)
	}
	if source.Kind != "model-selection" || source.Form != "notice" || source.Summary != "plain/model → capable/model" {
		t.Fatalf("notice source = %+v", source)
	}
}

func TestSystemPromptAdmissionResumesCapableHistoryWithAFirstPreStepReplacement(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace=%v", replace), func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			env.send("first")
			env.setPrompt("prompt two")
			env.send("second")
			seeded, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
				SessionID:    session.SessionID("resumed-capable"),
				AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "model"},
				Seed:         env.agent.Session().SnapshotEvents(0, -1),
			})
			if err != nil {
				t.Fatal(err)
			}
			resumed := seeded.Agent.(*ReactLoopAgent)
			env.onPreStep(func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
				if payload.Agent == coreagent.Agent(resumed) && replace {
					seq := firstSurfaceNodeOfType(t, payload.Agent.Session(), session.EventUserMessage)
					if _, err := payload.Agent.Session().Append(session.EventUserMessage,
						llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted history")}, llm.MessageSource{Kind: "test-compaction"}),
						&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(seq, seq), SourceEventSeqs: []session.SessionSeq{seq}}); err != nil {
						t.Fatal(err)
					}
				}
				return next()
			})
			env.sendTo(resumed, "resume")
			previous := env.capableRequest(1)
			request := env.capableRequest(2)
			requireSystemTexts(t, request, [][]string{{"prompt one"}, {"prompt two"}})
			if !reflect.DeepEqual(request.Messages[0], previous.Messages[0]) {
				t.Fatalf("message 0 moved")
			}
			if !replace {
				requirePrefix(t, request, previous)
			}
			var reasons []session.RequestHeaderReason
			for _, event := range eventsOf(resumed.Session(), session.EventRequestHeader) {
				reasons = append(reasons, decode[session.RequestHeaderData](t, event).Reason)
			}
			if want := []session.RequestHeaderReason{session.HeaderInitial, session.HeaderResume}; !reflect.DeepEqual(reasons, want) {
				t.Fatalf("reasons = %v, want %v", reasons, want)
			}
		})
	}
}

func TestSystemPromptAdmissionPreservesRestoredHistoryOnTheDeclaredResumeRoute(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.send("first")
	env.setPrompt("prompt two")
	env.send("second")
	seeded, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID:    session.SessionID("resumed"),
		AgentOptions: &coreagent.AgentOptions{Provider: "plain", Model: "model"},
		Seed:         env.agent.Session().SnapshotEvents(0, -1),
		Setup: func(_ cordis.Context, a coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			if err := a.Model().Select(coreagent.ModelSelection{Provider: "plain", Model: "model"}); err != nil {
				return nil, err
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resumed := seeded.Agent
	env.sendTo(resumed, "resume")
	if got := len(systemTexts(env.plain.requests[0])); got != 2 {
		t.Fatalf("plain system texts = %d", got)
	}
	headers := eventsOf(resumed.Session(), session.EventRequestHeader)
	if got := decode[session.RequestHeaderData](t, headers[len(headers)-1]).Reason; got != session.HeaderResume {
		t.Fatalf("resume header reason = %q", got)
	}
}

func TestSystemPromptAdmissionCancelsWithABalancedEmptyStepBeforeInputAdmission(t *testing.T) {
	for _, stage := range []string{"request", "prepare"} {
		t.Run(stage, func(t *testing.T) {
			env := newAdmissionEnv(t, nil)
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			observe := func() {
				once.Do(func() {
					types := eventTypes(env.agent.Session())
					if !slices.Contains(types, session.EventStepStart) {
						t.Errorf("no step/start in %v", types)
					}
					for _, forbidden := range []string{session.EventSystemMessage, session.EventUserMessage, session.EventRequestHeader} {
						if slices.Contains(types, forbidden) {
							t.Errorf("%s admitted before cancellation: %v", forbidden, types)
						}
					}
					close(entered)
				})
				<-release
			}
			if stage == "request" {
				env.onRequest(func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
					observe()
					return next()
				})
			} else {
				env.capable.resolveHook = observe
			}
			if err := env.agent.Followup(userMessage("cancelled")); err != nil {
				t.Fatal(err)
			}
			<-entered
			if err := env.agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
				t.Fatal(err)
			}
			close(release)
			waitIdle(t, env.agent)
			if got := len(env.capable.Requests()); got != 0 {
				t.Fatalf("requests = %d", got)
			}
			var boundaries []string
			for _, eventType := range eventTypes(env.agent.Session()) {
				if eventType == session.EventStepStart || eventType == session.EventStepEnd {
					boundaries = append(boundaries, eventType)
				}
			}
			if want := []string{session.EventStepStart, session.EventStepEnd}; !reflect.DeepEqual(boundaries, want) {
				t.Fatalf("step boundaries = %v", boundaries)
			}
			for _, eventType := range eventTypes(env.agent.Session()) {
				if eventType == session.EventSystemMessage || eventType == session.EventUserMessage || eventType == session.EventRequestHeader {
					t.Fatalf("input admitted during cancellation: %v", eventTypes(env.agent.Session()))
				}
			}
			env.setPrompt("captured after cancellation")
			env.send("try again")
			expectPlain(t, env.capableRequest(0), "captured after cancellation")
			if got := len(systemMessageEvents(t, env.agent.Session())); got != 1 {
				t.Fatalf("system messages = %d", got)
			}
		})
	}
}

func TestSystemPromptAdmissionRejectsAnAgentRequestEffortChange(t *testing.T) {
	cases := []struct {
		name     string
		selected string
		proposed string
	}{
		{"unset-to-high", "", "high"},
		{"high-to-low", "high", "low"},
		{"high-to-unset", "high", ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			adapter := newMockAdapter(chunksEntry(textResponse("never")))
			adapter.reasoning = &llm.LlmModelReasoningInfo{
				Efforts: []llm.LlmReasoningEffortInfo{
					{ID: "low", Name: "Low"},
					{ID: "high", Name: "High"},
				},
				DefaultEffort: "low",
			}
			env := newAdmissionEnv(t, adapter)
			selection := coreagent.ModelSelection{Provider: "capable", Model: "model", ReasoningEffort: llm.ReasoningEffortID(test.selected)}
			env.selectModel(selection)
			env.onRequest(func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
				config, err := next()
				if err != nil {
					return config, err
				}
				config.ReasoningEffort = llm.ReasoningEffortID(test.proposed)
				return config, nil
			})
			env.send("reject the changed effort")
			if got := len(adapter.Requests()); got != 0 {
				t.Fatalf("requests = %d", got)
			}
			for _, event := range env.agent.Session().Events() {
				switch event.Type {
				case session.EventRequestHeader, session.EventUserMessage, session.EventSystemMessage:
					t.Fatalf("input admitted before rejection: %v", eventTypes(env.agent.Session()))
				}
			}
			label := func(effort string) string {
				if effort == "" {
					return "adapter default"
				}
				return effort
			}
			want := fmt.Sprintf(`agent "admission": agent/request proposed reasoning effort %q after step preparation fixed %q; use agent.model.select() before step preparation`,
				label(test.proposed), label(test.selected))
			events := env.agent.Session().Events()
			reason := decode[session.TurnEndData](t, events[len(events)-1]).Reason
			if reason.Kind != session.TurnEndError || reason.Error == nil || reason.Error.Message != want {
				t.Fatalf("turn end = %+v, want %q", reason, want)
			}
		})
	}
}

func TestSystemPromptAdmissionRetainsTheCapturedSelectionForARetry(t *testing.T) {
	adapter := newMockAdapter(
		chunksEntry(errorResponse("SERVER", "retry this request")),
		chunksEntry(textResponse("recovered")),
	)
	adapter.reasoning = &llm.LlmModelReasoningInfo{Efforts: []llm.LlmReasoningEffortInfo{{ID: "high", Name: "High"}}}
	env := newAdmissionEnv(t, adapter)
	selection := coreagent.ModelSelection{Provider: "capable", Model: "model", ReasoningEffort: "high"}
	env.selectModel(selection)
	var prepared []coreagent.ModelSelection
	if _, err := systemprompt.OnAssemble(env.root, func(_ context.Context, presentation *systemprompt.PromptPresentation, actx *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		if captured, ok := coreagent.AssemblyModelSelection(actx); ok {
			prepared = append(prepared, captured)
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	env.onPreStep(func(_ context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		prepared = append(prepared, payload.ModelSelection)
		return next()
	})
	env.onRequestError(func(coreagent.RequestErrorPayload) *coreagent.RequestErrorAction {
		if err := env.agent.Model().Select(coreagent.ModelSelection{Provider: "plain", Model: "next-model"}); err != nil {
			t.Errorf("select: %v", err)
		}
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}
	})
	env.send("retry once")
	if !reflect.DeepEqual(prepared, []coreagent.ModelSelection{selection, selection}) {
		t.Fatalf("prepared selections = %+v", prepared)
	}
	var routes [][3]string
	for _, request := range adapter.Requests() {
		routes = append(routes, [3]string{request.Provider, request.Model, string(request.ReasoningEffort)})
	}
	wantRoutes := [][3]string{{"capable", "model", "high"}, {"capable", "model", "high"}}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Fatalf("routes = %v", routes)
	}
	if got := len(env.plain.Requests()); got != 0 {
		t.Fatalf("plain requests = %d", got)
	}
	if current := env.agent.Model().Current(); current == nil || *current != (coreagent.ModelSelection{Provider: "plain", Model: "next-model"}) {
		t.Fatalf("current = %+v", current)
	}

	env.send("use the pending choice")
	plain := env.plain.Requests()
	if len(plain) != 1 || plain[0].Provider != "plain" || plain[0].Model != "next-model" {
		t.Fatalf("plain route = %+v", plain)
	}
	projection := env.modelSelectionProjection(t)
	wantProjection := `{"lastUsed":{"provider":"plain","model":"next-model"},"next":{"provider":"plain","model":"next-model"}}`
	if projection != wantProjection {
		t.Fatalf("modelSelection = %s, want %s", projection, wantProjection)
	}
}

// modelSelectionProjection is the Client view of the Session's selection fold.
func (e *admissionEnv) modelSelectionProjection(t *testing.T) string {
	t.Helper()
	registry, ok := cordis.Get(e.root, sp.Key)
	if !ok {
		t.Fatal("sessionProjection service missing")
	}
	snapshot, err := registry.Snapshot(e.agent.Session(), sp.KeySelection("modelSelection"))
	if err != nil {
		t.Fatal(err)
	}
	value, ok := snapshot.Values["modelSelection"]
	if !ok {
		t.Fatalf("no modelSelection value in %v", snapshot.Values)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestSystemPromptAdmissionKeepsGenericConfigChangesOnThePreparedRoute(t *testing.T) {
	env := newAdmissionEnv(t, nil)
	env.send("first")
	env.setPrompt("prompt two")
	env.onRequest(func(_ context.Context, _ coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
		config, err := next()
		if err != nil {
			return config, err
		}
		if err := env.agent.Model().Select(coreagent.ModelSelection{Provider: "plain", Model: "model"}); err != nil {
			t.Errorf("select: %v", err)
		}
		config.Temperature = floatPointer(0.5)
		maxTokens := 100
		config.MaxTokens = &maxTokens
		return config, nil
	})
	env.send("second")
	if got := len(env.plain.Requests()); got != 0 {
		t.Fatalf("plain requests = %d", got)
	}
	request := env.capableRequest(1)
	if request.Provider != "capable" || request.Temperature == nil || *request.Temperature != 0.5 || request.MaxTokens == nil || *request.MaxTokens != 100 {
		t.Fatalf("request = %+v", request)
	}
	if got := len(systemTexts(request)); got != 2 {
		t.Fatalf("system texts = %d", got)
	}
	if got := len(eventsOf(env.agent.Session(), session.EventUserMessage)); got != 2 {
		t.Fatalf("user messages = %d", got)
	}
}
