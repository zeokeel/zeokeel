// Port of DSH packages/session/session-title/tests/session-title.spec.ts.

package sessiontitle

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var baseConfig = configOf(5, 40, 80)

func TestNormalizationRemovesControlsAndAppliesCaps(t *testing.T) {
	if got := must(NormalizeSessionTitle("\x1b]0;stolen\x07  Hello\t brave\nnew world  ", 80)); got != "Hello brave new world" {
		t.Fatalf("%q", got)
	}
	if got := must(FallbackSessionTitle("one two three four", 3, 80)); got != "one two three" {
		t.Fatalf("%q", got)
	}
	if got := must(FallbackSessionTitle("你好世界", 5, 7)); got != "你好" {
		t.Fatalf("%q", got)
	}
	if got := must(FallbackSessionTitle("😀😀", 5, 5)); len(got) != 4 {
		t.Fatalf("%q", got)
	}
	// Unterminated OSC tails, CSI, ESC pairs, C1 controls, and bidi marks.
	if got := must(NormalizeSessionTitle("\x1b[31mRed\x1b[0m ‮evil​ \x1bMx\u0085 tail\x1b]8;;unterminated", 80)); got != "Red evil x tail" {
		t.Fatalf("%q", got)
	}
}

func TestRejectsNonPositiveLimits(t *testing.T) {
	_, err := TruncateTitleUtf8("title", 0)
	wantErr(t, err, "maxBytes must be a positive integer")
	_, err = FallbackSessionTitle("title", 0, 10)
	wantErr(t, err, "maxWords must be a positive integer")
}

func TestLogsAndFoldsAnImmediateFallback(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("fresh")
	turnStart(s, 1)
	message := appendHumanPrompt(s, "  Build\nlog-backed session titles please  ")
	w.settle()
	events := titleEvents(s)
	if len(events) != 1 || events[0].Seq != 2 {
		t.Fatalf("%+v", events)
	}
	want := &SessionTitleSnapshot{
		SessionTitleEventData: SessionTitleEventData{Title: "Build log-backed session titles please", MessageSeqs: []session.SessionSeq{message.Seq}, Source: SessionTitleSource{Kind: SourceFallback}},
		EventSeq:              2, UpdatedAt: events[0].Time,
	}
	if got := w.titles.Get(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if encoded := string(must(events[0].MarshalJSON())); !containsAll(encoded, `"data":{"title":"Build log-backed session titles please","messageSeqs":[1],"source":{"kind":"fallback"}}`) {
		t.Fatal(encoded)
	}
	if messages := must(s.DeriveMessages()); len(messages) != 1 {
		t.Fatalf("%d", len(messages))
	}
}

func TestFallbackUsesTheDirectPromptNotInjectedContext(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("prefixed-title")
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Referenced session snapshot")},
		llm.MessageSource{Kind: "session-reference", Raw: []byte(`{"kind":"session-reference","form":"recall","version":1,"references":[]}`)}), appendIntent))
	turnStart(s, 1)
	appendHumanPrompt(s, "Explain this referenced session")
	w.settle()
	if got := w.titles.Get(s); got == nil || got.Title != "Explain this referenced session" {
		t.Fatalf("%+v", got)
	}
}

func TestWaitsThroughIneligibleMessagesThenKeepsTheFirstFallback(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("eligibility")
	turnStart(s, 1)
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("plugin text")}, llm.MessageSource{Kind: "seed", Raw: []byte(`{"kind":"seed"}`)}), appendIntent))
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.ReasoningBlock("not visible text")}, llm.MessageSource{Kind: llm.SourceUser}), appendIntent))
	appendHumanPrompt(s, " \n\t ")
	w.settle()
	if got := w.titles.Get(s); got != nil {
		t.Fatalf("%+v", got)
	}
	eligible := appendHumanPrompt(s, "first real prompt")
	w.settle()
	first := w.titles.Get(s)
	appendHumanPrompt(s, "later prompt")
	w.settle()
	if first == nil || !reflect.DeepEqual(first.MessageSeqs, []session.SessionSeq{eligible.Seq}) || !reflect.DeepEqual(w.titles.Get(s), first) || len(titleEvents(s)) != 1 {
		t.Fatalf("%+v %+v", first, titleEvents(s))
	}
}

func TestFoldsTheLatestTitleEventDuringReplay(t *testing.T) {
	seed := must(session.NewSession("source", nil, nil, nil, nil))
	must(seed.Append(EventSessionTitle, SessionTitleEventData{Title: "Earlier", MessageSeqs: []session.SessionSeq{1}, Source: SessionTitleSource{Kind: SourceFallback}}, nil))
	must(seed.Append(EventSessionTitle, SessionTitleEventData{Title: "Later", MessageSeqs: []session.SessionSeq{1, 4},
		Source: SessionTitleSource{Kind: SourceProvider, Provider: "test-provider", Model: &SessionTitleModelIdentity{Provider: "mock", Model: "title-model"}}}, nil))
	events := seed.Events()
	want := &SessionTitleSnapshot{
		SessionTitleEventData: SessionTitleEventData{Title: "Later", MessageSeqs: []session.SessionSeq{1, 4},
			Source: SessionTitleSource{Kind: SourceProvider, Provider: "test-provider", Model: &SessionTitleModelIdentity{Provider: "mock", Model: "title-model"}}},
		EventSeq: 1, UpdatedAt: events[1].Time,
	}
	if got := FoldSessionTitle(events); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if encoded := string(must(events[1].MarshalJSON())); !containsAll(encoded, `"source":{"kind":"provider","provider":"test-provider","model":{"provider":"mock","model":"title-model"}}`) {
		t.Fatal(encoded)
	}
}

func TestFoldsAnEmptyLogToNil(t *testing.T) {
	if FoldSessionTitle(nil) != nil {
		t.Fatal("expected nil")
	}
	empty := must(session.NewSession("no-title", nil, nil, nil, nil))
	if FoldSessionTitle(empty.Events()) != nil {
		t.Fatal("expected nil")
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
