// Port of DSH packages/session/session-title-first-prompt-llm/tests/provider.spec.ts.

package sessiontitlefirstpromptllm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	stl "github.com/zeokeel/zeokeel/packages/session/session-title-llm"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type recordingAdapter struct {
	script  []llm.StreamChunk
	efforts []string
	mu      sync.Mutex
	calls   []*llm.GenerateOptions
}

func (a *recordingAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	if len(a.efforts) > 0 {
		info.Reasoning = &llm.LlmModelReasoningInfo{}
		for _, id := range a.efforts {
			info.Reasoning.Efforts = append(info.Reasoning.Efforts, llm.LlmReasoningEffortInfo{ID: llm.ReasoningEffortID(id), Name: id})
		}
	}
	return info, nil
}

func (a *recordingAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.mu.Lock()
	a.calls = append(a.calls, options)
	a.mu.Unlock()
	return llm.ChunksOf(a.script...)
}

func (a *recordingAdapter) requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.calls...)
}

var firstTitleScript = []llm.StreamChunk{
	llm.TextDeltaChunk(0, "First-message model title"),
	llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
}

var titleConfig = map[string]any{"fallbackMaxWords": 5.0, "fallbackMaxBytes": 40.0, "maxTitleBytes": 80.0}

func llmConfig() map[string]any {
	return map[string]any{"targetWords": 5.0, "targetCjkCharacters": 10.0, "maxInputBytes": 1000.0, "maxOutputTokens": 32.0,
		"timeoutMs": 1000.0, "provider": "title-route", "model": "title-model"}
}

// system pins the exact first-prompt system instruction.
var system = strings.Join([]string{
	"Create a concise title for an AI coding-assistant session from the supplied human messages.",
	"Return only the title on one line, **in plain text of natural language**, with no quotes, prefix, explanation, Markdown, XML, or terminal control codes. No code is allowed.",
	"Use the language of the messages.",
	"Aim for about 5 words in non-CJK languages or 10 CJK characters.",
	"If the messages give little to name, still return a short best-effort title, such as Greeting, instead of explaining.",
}, "\n")

type world struct {
	ctx      cordis.Context
	sessions *session.SessionStore
	titles   *sessiontitle.SessionTitleService
	adapter  *recordingAdapter
}

func harness(t *testing.T, script []llm.StreamChunk, efforts ...string) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(llm.Plugin{}, nil))
	must(root.Plugin(session.Plugin{}, nil))
	must(agenttest.Mount(root))
	if fiber := must(root.Plugin(&sessiontitle.Plugin{}, titleConfig)); fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	w := &world{ctx: root, adapter: &recordingAdapter{script: script, efforts: efforts}}
	runtime, _ := cordis.Get(root, llm.Key)
	must(runtime.RegisterAdapter(root, []string{"title-route"}, w.adapter))
	if fiber := must(root.Plugin(Plugin{}, llmConfig())); fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	w.sessions, _ = cordis.Get(root, session.Key)
	w.titles, _ = cordis.Get(root, sessiontitle.Key)
	return w
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func appendHumanPrompt(s *session.Session, text string) session.SessionEvent {
	return must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
}

func textOf(options *llm.GenerateOptions) string { return options.Messages[0].Content[0].Text }

func framed(seq session.SessionSeq, text string) string {
	encoded, _ := json.Marshal([]map[string]any{{"seq": seq, "text": text}})
	return "Generate the session title from this JSON array of human messages:\n" + string(encoded)
}

func TestSelectsOnlyTheFirstEligibleMessageIncludingRefresh(t *testing.T) {
	w := harness(t, firstTitleScript)
	s := must(w.sessions.Create(w.ctx, "first-plugin", nil))
	must(s.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil))
	first := appendHumanPrompt(s, "first input")
	w.titles.Idle()
	must(s.Append(session.EventRequestHeader, map[string]any{"header": map[string]any{"config": map[string]any{"provider": "main", "model": "main-model"}}, "reason": "initial"}, nil))
	w.titles.Idle()
	appendHumanPrompt(s, "second input must be ignored")
	w.titles.Idle()
	must(w.titles.Refresh(s, nil))
	requests := w.adapter.requests()
	if len(requests) != 2 {
		t.Fatalf("%d", len(requests))
	}
	for _, options := range requests {
		if textOf(options) != framed(first.Seq, "first input") || *options.System != system {
			t.Fatalf("%q %q", textOf(options), *options.System)
		}
	}
	got := w.titles.Get(s)
	if got.Title != "First-message model title" || got.Source.Provider != Name || *got.Source.Model != (sessiontitle.SessionTitleModelIdentity{Provider: "title-route", Model: "title-model"}) {
		t.Fatalf("%+v", got)
	}
}

func TestFramesTheFirstMessageAsDataAndLogsTheRequest(t *testing.T) {
	w := harness(t, firstTitleScript)
	s := must(w.sessions.Create(w.ctx, "first-logging", nil))
	first := appendHumanPrompt(s, `Room "quote" and 番茄 <b>`)
	must(w.titles.Refresh(s, nil))
	options := w.adapter.requests()[0]
	if want := "Generate the session title from this JSON array of human messages:\n" + fmt.Sprintf(`[{"seq":%d,"text":"Room \"quote\" and 番茄 <b>"}]`, first.Seq); textOf(options) != want {
		t.Fatalf("%q", textOf(options))
	}
	var logged *stl.SessionTitleLlmRequestEventData
	for _, event := range s.Events() {
		if event.Type == stl.EventTitleLlmRequest {
			data := must(session.DecodeData[stl.SessionTitleLlmRequestEventData](event))
			logged = &data
		}
	}
	if logged == nil || logged.TitleProvider != Name || logged.System != system || logged.MaxTokens != 32 || logged.ReasoningEffort != "" ||
		logged.Route != (sessiontitle.SessionTitleModelIdentity{Provider: "title-route", Model: "title-model"}) || logged.Messages[0].ID != options.Messages[0].ID {
		t.Fatalf("%+v", logged)
	}
}

func TestSelectsTheLeastSupportedReasoningEffort(t *testing.T) {
	w := harness(t, firstTitleScript, "low", "high")
	s := must(w.sessions.Create(w.ctx, "first-floor-effort", nil))
	appendHumanPrompt(s, "first input")
	must(w.titles.Refresh(s, nil))
	if effort := w.adapter.requests()[0].ReasoningEffort; effort != "low" {
		t.Fatalf("%q", effort)
	}
}

func textScript(kind string, deltas ...string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, delta := range deltas {
		chunks = append(chunks, llm.TextDeltaChunk(0, delta))
	}
	return append(chunks, llm.FinishChunk(llm.FinishReason{Kind: kind}, nil))
}

func TestTakesTheTitleFromTheFirstNonEmptyLine(t *testing.T) {
	for index, item := range []struct {
		deltas []string
		title  string
	}{
		{[]string{"**Continuing Previous", " Session**\n\nThe only message is \"continue\"."}, "Continuing Previous Session"},
		{[]string{"\n  *Greeting*  \n"}, "Greeting"},
		{[]string{"**a** and **b**\nnote"}, "**a** and **b**"},
		{[]string{"Use **bold** for emphasis"}, "Use **bold** for emphasis"},
		{[]string{"Fix *args* handling"}, "Fix *args* handling"},
		{[]string{"*args"}, "*args"},
		{[]string{"****"}, "****"},
	} {
		w := harness(t, textScript(llm.FinishStop, item.deltas...))
		s := must(w.sessions.Create(w.ctx, session.SessionID(fmt.Sprintf("first-parse-%d", index)), nil))
		appendHumanPrompt(s, "first input")
		must(w.titles.Refresh(s, nil))
		if got := w.titles.Get(s).Title; got != item.title {
			t.Fatalf("%q: %q", item.deltas, got)
		}
	}
}

func refreshError(t *testing.T, script []llm.StreamChunk, id string) error {
	t.Helper()
	w := harness(t, script)
	s := must(w.sessions.Create(w.ctx, session.SessionID(id), nil))
	appendHumanPrompt(s, "first input")
	_, err := w.titles.Refresh(s, nil)
	return err
}

func TestRejectsToolCallsMaxTokensToolBlocksAndNoText(t *testing.T) {
	name := "unexpected"
	for _, item := range []struct {
		script []llm.StreamChunk
		want   string
	}{
		{textScript(llm.FinishToolCalls, "Title from text"), "output must contain text only"},
		{textScript(llm.FinishMaxTokens, "Partial title"), "reached maxOutputTokens"},
		{[]llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockToolCall), llm.ToolCallDeltaChunk(0, "title-tool", &name, "{}"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil)}, "output must contain text only"},
		{[]llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockReasoning), llm.ReasoningDeltaChunk(0, "no final title"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil)}, "produced no text"},
	} {
		if err := refreshError(t, item.script, "reject"); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Fatalf("%v, want %q", err, item.want)
		}
	}
}

func TestRequiresPositiveTargetsAndRejectsUnknownKeys(t *testing.T) {
	for _, item := range []struct {
		key   string
		value any
		want  string
	}{
		{"targetWords", 0.0, "targetWords must be a positive integer"},
		{"targetCjkCharacters", 1.5, "targetCjkCharacters must be a positive integer"},
		{"extra", true, `unknown config key "extra"`},
	} {
		config := llmConfig()
		config[item.key] = item.value
		if _, err := ResolveConfig(config); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Fatalf("%v", err)
		}
	}
}

func TestRejectsAnImpossibleEmptyRequest(t *testing.T) {
	provider := NewProvider(cordis.Root(), must(ResolveConfig(llmConfig())))
	_, err := provider.Generate(sessiontitle.SessionTitleProviderRequest{Session: must(session.NewSession("empty-first-provider", nil, nil, nil, nil)), Signal: context.Background()})
	if err == nil || !strings.Contains(err.Error(), "requires one human message") {
		t.Fatalf("%v", err)
	}
}
