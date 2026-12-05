// Port of DSH packages/session/session-turn-outline/tests/projection.spec.ts
// (selected cases; see PARITY.md).

package sessionturnoutline

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

type h struct {
	t        *testing.T
	ctx      cordis.Context
	registry *sp.SessionProjectionRegistry
	s        *session.Session
}

func harness(t *testing.T, withPlugin bool) *h {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, _ = root.Plugin(session.Plugin{}, nil)
	_, _ = root.Plugin(sp.Plugin{}, nil)
	if withPlugin {
		if _, err := root.Plugin(Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	store, _ := root.Get(session.Key)
	registry, _ := root.Get(sp.Key)
	s, err := store.Create(root, "outlined", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &h{t: t, ctx: root, registry: registry, s: s}
}

func (h *h) append(eventType string, data any, intent *session.SurfaceIntent) session.SessionSeq {
	h.t.Helper()
	event, err := h.s.Append(eventType, data, intent)
	if err != nil {
		h.t.Fatal(err)
	}
	return event.Seq
}

var appendIntent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func (h *h) turnStart(turn int) session.SessionSeq {
	return h.append(session.EventTurnStart, session.TurnStartData{Turn: turn}, nil)
}

func (h *h) prompt(kind string, texts ...string) session.SessionSeq {
	var content []llm.ContentBlock
	for _, text := range texts {
		content = append(content, llm.TextBlock(text))
	}
	return h.append(session.EventUserMessage, llm.CreateUserMessage(content, llm.MessageSource{Kind: kind}), appendIntent)
}

func (h *h) assistant(turn, step int, text string) {
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: "deepseek-v4-flash"})
	h.append(session.EventAssistantMessage, session.AssistantMessageData{Turn: turn, Step: step, Message: message, Stream: []llm.AssistantStreamRecord{}}, appendIntent)
}

func (h *h) endTurn(turn int) session.SessionSeq {
	return h.append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}}, nil)
}

func (h *h) outline() []TurnOutlineEntry {
	h.t.Helper()
	snap, err := h.registry.Snapshot(h.s, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	value, _ := snap.Values["turnOutline"].([]TurnOutlineEntry)
	return value
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestEmptyOutline(t *testing.T) {
	h := harness(t, true)
	eq(t, h.outline(), []TurnOutlineEntry{})
	rows, err := h.registry.Checkpoint(h.s)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(rows["turnOutline"])
	eq(t, string(encoded), `{"ver":2,"seq":-1,"val":{"turns":[],"draft":""}}`)
}

func TestFoldsTurns(t *testing.T) {
	h := harness(t, true)
	first := h.turnStart(1)
	h.prompt("user", "hello world")
	h.prompt("user", "a later steer must not replace the prompt")
	h.assistant(1, 1, "first draft answer")
	h.assistant(1, 2, "final answer of turn one")
	h.endTurn(1)
	second := h.turnStart(2)
	h.prompt("user", "second prompt")
	eq(t, h.outline(), []TurnOutlineEntry{
		{Turn: 1, Seq: first, Prompt: "hello world", Response: "final answer of turn one"},
		{Turn: 2, Seq: second, Prompt: "second prompt"},
	})
}

func TestBoundedPreviews(t *testing.T) {
	h := harness(t, true)
	h.turnStart(1)
	h.prompt("user", "giant "+strings.Repeat("g", 500_000))
	h.assistant(1, 1, "answer "+strings.Repeat("a", 500_000))
	h.endTurn(1)
	h.turnStart(2)
	h.prompt("user", "  spaced\n\nprompt\t"+strings.Repeat("p", 80), "never reached past the budget")
	h.assistant(2, 1, "answer "+strings.Repeat("r", 200))
	h.endTurn(2)
	outline := h.outline()
	length := func(s string) int { return len(utf16.Encode([]rune(s))) }
	checks := []struct {
		value   string
		pattern string
		length  int
	}{
		{outline[0].Prompt, `^giant g+…$`, 50},
		{outline[0].Response, `^answer a+…$`, 120},
		{outline[1].Prompt, `^spaced prompt p+…$`, 50},
		{outline[1].Response, `^answer r+…$`, 120},
	}
	for _, c := range checks {
		if !regexp.MustCompile(c.pattern).MatchString(c.value) || length(c.value) != c.length {
			t.Errorf("%q (%d)", c.value, length(c.value))
		}
	}
}

func TestIgnoresNonHumanAndPreTurnPrompts(t *testing.T) {
	h := harness(t, true)
	h.prompt("user", "queued before any turn")
	h.turnStart(1)
	h.prompt("test-injector", "injected context")
	eq(t, h.outline(), []TurnOutlineEntry{{Turn: 1, Seq: 1}})
}

func TestPushesAtMostThreeTimesPerTurn(t *testing.T) {
	h := harness(t, true)
	var seqs []session.SessionSeq
	var last TurnOutlineEntry
	if _, err := h.registry.OnChanged(h.ctx, func(_ *session.Session, key sp.ProjectionKey, value any, seq session.SessionSeq) {
		if key != "turnOutline" {
			return
		}
		seqs = append(seqs, seq)
		entries := value.([]TurnOutlineEntry)
		last = entries[len(entries)-1]
	}); err != nil {
		t.Fatal(err)
	}
	boundary := h.turnStart(1)
	h.append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	prompt := h.prompt("user", "hello")
	h.prompt("user", "second human message in the same turn")
	h.assistant(1, 1, "draft one")
	h.assistant(1, 2, "draft two")
	h.append(session.EventStepEnd, session.StepData{Turn: 1, Step: 2}, nil)
	end := h.endTurn(1)
	eq(t, seqs, []session.SessionSeq{boundary, prompt, end})
	eq(t, last.Response, "draft two")
}

func TestQuietOnEmptyPromptAndRegressiveBoundary(t *testing.T) {
	h := harness(t, true)
	h.turnStart(1)
	h.prompt("user", " \t  ")
	h.endTurn(1)
	h.turnStart(1)
	eq(t, h.outline(), []TurnOutlineEntry{{Turn: 1, Seq: 0}})
}

func TestLateMountAndUnload(t *testing.T) {
	h := harness(t, false)
	h.turnStart(1)
	h.prompt("user", "early")
	fiber, err := h.ctx.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, h.outline(), []TurnOutlineEntry{{Turn: 1, Seq: 0, Prompt: "early"}})
	fiber.Dispose()
	if h.outline() != nil {
		t.Fatal("key survived unload")
	}
}

func TestRejectsNonIncreasingCheckpoint(t *testing.T) {
	_, err := TurnOutlineProjectionDefinition.StateSchema(json.RawMessage(`{"turns":[{"turn":2,"seq":0,"prompt":"","response":""},{"turn":1,"seq":1,"prompt":"","response":""}],"draft":""}`))
	if err == nil || !strings.Contains(err.Error(), "strictly increasing") {
		t.Fatal(err)
	}
}
