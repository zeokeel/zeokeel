// Port of DSH packages/experimental/session-title-all-prompts-llm/tests/provider.spec.ts.

package sessiontitleallpromptsllm

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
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

var allTitleScript = []llm.StreamChunk{
	llm.TextDeltaChunk(0, "All messages model title"),
	llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
}

var titleConfig = map[string]any{"fallbackMaxWords": 5.0, "fallbackMaxBytes": 40.0, "maxTitleBytes": 80.0}

func llmConfig() map[string]any {
	return map[string]any{"targetWords": 5.0, "targetCjkCharacters": 10.0, "maxInputBytes": 1000.0, "maxOutputTokens": 32.0,
		"timeoutMs": 1000.0, "provider": "title-route", "model": "title-model"}
}

// systemBase pins the exact all-prompts system instruction.
var systemBase = strings.Join([]string{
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

func harness(t *testing.T, config map[string]any, title map[string]any, script []llm.StreamChunk, efforts ...string) *world {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(llm.Plugin{}, nil))
	must(root.Plugin(session.Plugin{}, nil))
	must(agenttest.Mount(root))
	if fiber := must(root.Plugin(&sessiontitle.Plugin{}, title)); fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	w := &world{ctx: root, adapter: &recordingAdapter{script: script, efforts: efforts}}
	runtime, _ := cordis.Get(root, llm.Key)
	must(runtime.RegisterAdapter(root, []string{"title-route"}, w.adapter))
	if fiber := must(root.Plugin(Plugin{}, config)); fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	w.sessions, _ = cordis.Get(root, session.Key)
	w.titles, _ = cordis.Get(root, sessiontitle.Key)
	return w
}

var systemWithTitle = systemBase + "\n" + strings.Join([]string{
	"An existing title is supplied as currentTitle. If it still accurately describes the main topic or task, return it exactly unchanged.",
	"Follow-up questions, additional details within the same topic, acknowledgements such as \"thanks\", and requests to continue do not by themselves justify a title change.",
	"Do not reword, polish, shorten, or replace synonyms in an adequate title. Keeping its exact wording takes priority over the target length.",
	"Change the title only when the messages materially change or expand the main topic or task so that the existing title is no longer accurate.",
}, "\n")

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func appendHumanPrompt(s *session.Session, text string) session.SessionEvent {
	return must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
}

func textOf(options *llm.GenerateOptions) string { return options.Messages[0].Content[0].Text }

func last(w *world) *llm.GenerateOptions {
	requests := w.adapter.requests()
	return requests[len(requests)-1]
}

func initialInput(messages ...sessiontitle.SessionTitleUserMessage) string {
	return "Generate the session title from this JSON array of human messages:\n" + jsJSON(messages)
}

func revisionText(currentTitle string, messages ...sessiontitle.SessionTitleUserMessage) string {
	return "Update the session title from this JSON object:\n" + fmt.Sprintf(`{"currentTitle":%s,"messages":%s}`, jsJSON(currentTitle), jsJSON(messages))
}

func TestAnchorsCurrentTitleOnlyForAnAcceptedProviderTitle(t *testing.T) {
	w := harness(t, llmConfig(), titleConfig, allTitleScript)
	fallbackSession := must(w.sessions.Create(w.ctx, "all-source-fallback", nil))
	fallbackMessage := appendHumanPrompt(fallbackSession, "阳台种番茄和罗勒")
	must(w.titles.Refresh(fallbackSession, nil))
	if options := last(w); textOf(options) != initialInput(sessiontitle.SessionTitleUserMessage{Seq: fallbackMessage.Seq, Text: "阳台种番茄和罗勒"}) || *options.System != systemBase {
		t.Fatalf("%q %q", textOf(options), *options.System)
	}
	userSession := must(w.sessions.Create(w.ctx, "all-source-user", nil))
	userMessage := appendHumanPrompt(userSession, "阳台种番茄和罗勒")
	must(w.titles.Rename(userSession, "用户标题"))
	must(w.titles.Refresh(userSession, nil))
	if options := last(w); textOf(options) != initialInput(sessiontitle.SessionTitleUserMessage{Seq: userMessage.Seq, Text: "阳台种番茄和罗勒"}) || *options.System != systemBase {
		t.Fatalf("%q", textOf(options))
	}
	must(w.titles.Refresh(fallbackSession, nil))
	if options := last(w); textOf(options) != revisionText("All messages model title", sessiontitle.SessionTitleUserMessage{Seq: fallbackMessage.Seq, Text: "阳台种番茄和罗勒"}) || *options.System != systemWithTitle {
		t.Fatalf("%q", textOf(options))
	}
	foreignSession := must(w.sessions.Create(w.ctx, "all-source-foreign", nil))
	foreignMessage := appendHumanPrompt(foreignSession, "阳台种番茄和罗勒")
	must(foreignSession.Append(sessiontitle.EventSessionTitle, sessiontitle.SessionTitleEventData{Title: "前一个提供方标题", MessageSeqs: []session.SessionSeq{foreignMessage.Seq},
		Source: sessiontitle.SessionTitleSource{Kind: sessiontitle.SourceProvider, Provider: "previous-provider"}}, nil))
	must(w.titles.Refresh(foreignSession, nil))
	if options := last(w); textOf(options) != revisionText("前一个提供方标题", sessiontitle.SessionTitleUserMessage{Seq: foreignMessage.Seq, Text: "阳台种番茄和罗勒"}) || *options.System != systemWithTitle {
		t.Fatalf("%q", textOf(options))
	}
}

func TestIncludesSeededHistoryAndInheritsTheLoggedRoute(t *testing.T) {
	seeded := must(session.NewSession("seed-source", nil, nil, nil, nil))
	must(seeded.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil))
	inherited := appendHumanPrompt(seeded, "inherited prompt")
	must(seeded.Append(sessiontitle.EventSessionTitle, sessiontitle.SessionTitleEventData{Title: "Inherited fallback", MessageSeqs: []session.SessionSeq{inherited.Seq}, Source: sessiontitle.SessionTitleSource{Kind: sessiontitle.SourceFallback}}, nil))
	must(seeded.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	config := llmConfig()
	delete(config, "provider")
	delete(config, "model")
	w := harness(t, config, titleConfig, allTitleScript)
	count := seeded.Seq()
	s := must(w.sessions.Create(w.ctx, "all-plugin", &session.CreateSessionOptions{Seed: seeded.Events(), InheritedEventCount: &count,
		Meta: &session.SessionHeaderMeta{ParentSession: seeded.ID(), IsSeeded: true}}))
	must(s.Append(session.EventTurnStart, map[string]any{"turn": 2}, nil))
	latest := appendHumanPrompt(s, "latest prompt")
	w.titles.Idle()
	must(s.Append(session.EventRequestHeader, map[string]any{"header": map[string]any{"config": map[string]any{"provider": "title-route", "model": "title-model"}}, "reason": "resume"}, nil))
	w.titles.Idle()
	requests := w.adapter.requests()
	if len(requests) != 1 || requests[0].Provider != "title-route" || requests[0].Model != "title-model" || *requests[0].System != systemBase ||
		textOf(requests[0]) != initialInput(sessiontitle.SessionTitleUserMessage{Seq: inherited.Seq, Text: "inherited prompt"}, sessiontitle.SessionTitleUserMessage{Seq: latest.Seq, Text: "latest prompt"}) {
		t.Fatalf("%+v", requests)
	}
	got := w.titles.Get(s)
	if got.Title != "All messages model title" || len(got.MessageSeqs) != 2 || got.Source.Provider != Name {
		t.Fatalf("%+v", got)
	}
}

func TestInitialPathWhenNoFallbackIsDerivable(t *testing.T) {
	w := harness(t, llmConfig(), map[string]any{"fallbackMaxWords": 5.0, "fallbackMaxBytes": 1.0, "maxTitleBytes": 80.0}, allTitleScript)
	s := must(w.sessions.Create(w.ctx, "absent-current-title", nil))
	message := appendHumanPrompt(s, "番")
	must(w.titles.Refresh(s, nil))
	if options := w.adapter.requests()[0]; textOf(options) != initialInput(sessiontitle.SessionTitleUserMessage{Seq: message.Seq, Text: "番"}) || *options.System != systemBase {
		t.Fatalf("%q", textOf(options))
	}
}

func TestSelectsTheLeastSupportedReasoningEffort(t *testing.T) {
	w := harness(t, llmConfig(), titleConfig, allTitleScript, "low", "high")
	s := must(w.sessions.Create(w.ctx, "all-floor-effort", nil))
	appendHumanPrompt(s, "first prompt")
	must(w.titles.Refresh(s, nil))
	if effort := w.adapter.requests()[0].ReasoningEffort; effort != "low" {
		t.Fatalf("%q", effort)
	}
}

func TestTakesTheTitleFromTheFirstNonEmptyLine(t *testing.T) {
	if got := TitleFromOutput("**Continuing Previous Session**\n\nThe only message is \"continue\"."); got != "Continuing Previous Session" {
		t.Fatal(got)
	}
	if got := TitleFromOutput("**a** and **b**\nnote"); got != "**a** and **b**" {
		t.Fatal(got)
	}
	if got := TitleFromOutput("****"); got != "****" {
		t.Fatal(got)
	}
}

func TestRejectsTerminalToolCallsAndMaxTokens(t *testing.T) {
	for _, item := range []struct {
		kind, want string
	}{{llm.FinishToolCalls, "output must contain text only"}, {llm.FinishMaxTokens, "reached maxOutputTokens"}} {
		w := harness(t, llmConfig(), titleConfig, []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "Title"), llm.FinishChunk(llm.FinishReason{Kind: item.kind}, nil)})
		s := must(w.sessions.Create(w.ctx, "reject", nil))
		appendHumanPrompt(s, "first input")
		if _, err := w.titles.Refresh(s, nil); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Fatalf("%v", err)
		}
	}
}

func TestRequiresPositiveTargetsAndRejectsUnknownKeys(t *testing.T) {
	for _, item := range []struct {
		key   string
		value any
		want  string
	}{
		{"targetWords", 0.0, "session-title-all-prompts-llm: targetWords must be a positive integer"},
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

func TestPreservesAnAcceptedTitleReturnedVerbatim(t *testing.T) {
	w := harness(t, llmConfig(), titleConfig, []llm.StreamChunk{llm.TextDeltaChunk(0, "阳台种番茄与罗勒"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil)})
	s := must(w.sessions.Create(w.ctx, "all-stability", nil))
	first := appendHumanPrompt(s, "我想在阳台种番茄和罗勒，请给入门建议。")
	must(w.titles.Refresh(s, nil))
	if w.titles.Get(s).Title != "阳台种番茄与罗勒" {
		t.Fatal(w.titles.Get(s).Title)
	}
	second := appendHumanPrompt(s, "花盆要多大？")
	accepted := must(w.titles.Refresh(s, nil))
	if accepted.Title != "阳台种番茄与罗勒" || len(accepted.MessageSeqs) != 2 || accepted.MessageSeqs[0] != first.Seq || accepted.MessageSeqs[1] != second.Seq ||
		accepted.Source.Provider != Name || *last(w).System != systemWithTitle || !strings.Contains(textOf(last(w)), `"currentTitle":"阳台种番茄与罗勒"`) {
		t.Fatalf("%+v", accepted)
	}
}
