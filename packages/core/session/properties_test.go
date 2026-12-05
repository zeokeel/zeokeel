// Port of DSH packages/core/session/tests/properties.spec.ts.
//
// DSH uses fast-check; Go has no property-testing dependency in the allowed
// list, so the same invariants run over a deterministic pseudo-random corpus
// (fixed seeds, so a failure is reproducible).

package session

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// propertyEvent is one generated appendable event.
type propertyEvent struct {
	eventType string
	data      any
	surface   *SurfaceIntent
}

// propertyRandSource produces the DSH arbitrary's event vocabulary.
type propertyRandSource struct{ rng *rand.Rand }

func (g *propertyRandSource) textContent() []llm.ContentBlock {
	count := g.rng.Intn(4)
	content := make([]llm.ContentBlock, count)
	for i := range content {
		content[i] = llm.TextBlock(fmt.Sprintf("text-%d", g.rng.Intn(1000)))
	}
	return content
}

func (g *propertyRandSource) messageEvent() propertyEvent {
	switch g.rng.Intn(4) {
	case 0:
		message := llm.CreateUserMessage(g.textContent(), llm.MessageSource{Kind: llm.SourceUser})
		return propertyEvent{eventType: EventUserMessage, data: message, surface: &SurfaceIntent{SurfaceOp: AppendOp}}
	case 1:
		message := llm.CreateMessage(llm.Message{
			Role:    llm.RoleAssistant,
			Content: g.textContent(),
			Source:  llm.MessageSource{Kind: llm.SourceModel, Provider: "mock", Model: "mock"},
		})
		return propertyEvent{
			eventType: EventAssistantMessage,
			data:      map[string]any{"turn": 1, "step": 1, "stream": []any{}, "message": message},
			surface:   &SurfaceIntent{SurfaceOp: AppendOp},
		}
	case 2:
		message := llm.CreateMessage(llm.Message{
			Role:    llm.RoleAssistant,
			Content: g.textContent(),
			Source:  llm.MessageSource{Kind: llm.SourceModel, Provider: "mock", Model: "mock"},
		})
		return propertyEvent{
			eventType: EventAssistantMessage,
			data: map[string]any{
				"turn": 1, "step": 1, "stream": []any{}, "message": message,
				"usage": map[string]any{"inputTokens": 1, "outputTokens": 1},
			},
			surface: &SurfaceIntent{SurfaceOp: AppendOp},
		}
	default:
		message := llm.CreateToolResultMessage(llm.ToolResultMessageInput{
			CallID:  llm.ToolCallID(fmt.Sprintf("call-%d", g.rng.Intn(3))),
			Content: g.textContent(),
			IsError: g.rng.Intn(2) == 1,
		})
		return propertyEvent{
			eventType: EventToolResult,
			data:      map[string]any{"turn": 1, "step": 1, "message": message},
			surface:   &SurfaceIntent{SurfaceOp: AppendOp},
		}
	}
}

func (g *propertyRandSource) nonMessageEvent() propertyEvent {
	switch g.rng.Intn(5) {
	case 0:
		return propertyEvent{eventType: EventTurnStart, data: map[string]any{"turn": 1}}
	case 1:
		return propertyEvent{eventType: EventTurnEnd, data: map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}}
	case 2:
		return propertyEvent{eventType: EventStepStart, data: map[string]any{"turn": 1, "step": 1}}
	case 3:
		return propertyEvent{eventType: EventStepEnd, data: map[string]any{"turn": 1, "step": 1}}
	default:
		return propertyEvent{
			eventType: EventAssistantAttempt,
			data: map[string]any{
				"turn": 1, "step": 1,
				"stream": []any{map[string]any{
					"type": "text-chunks", "time0": 1, "index": 0, "dt": []any{},
					"texts": []any{fmt.Sprintf("attempt-%d", g.rng.Intn(100))},
				}},
			},
		}
	}
}

func (g *propertyRandSource) log(maxLength int) []propertyEvent {
	n := g.rng.Intn(maxLength + 1)
	events := make([]propertyEvent, n)
	for i := range events {
		events[i] = g.messageEvent()
	}
	return events
}

func buildPropertySession(t *testing.T, name string, events []propertyEvent) *Session {
	t.Helper()
	s, err := NewSession(SessionID(name), nil, nil, nil, nil)
	mustOK(t, err)
	appendPropertyEvents(t, s, events)
	return s
}

func appendPropertyEvents(t *testing.T, s *Session, events []propertyEvent) {
	t.Helper()
	for _, e := range events {
		_, err := s.Append(e.eventType, e.data, e.surface)
		if err != nil {
			t.Fatalf("%s: %v", e.eventType, err)
		}
	}
}

func sameMessages(t *testing.T, a, b []llm.Message) bool {
	t.Helper()
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if sf.Stringify(jsonOf(t, a[i])) != sf.Stringify(jsonOf(t, b[i])) {
			return false
		}
	}
	return true
}

func jsonOf(t *testing.T, value any) sf.Value {
	t.Helper()
	snapshot, ok := ToJSONValue(value)
	if !ok {
		t.Fatalf("not JSON: %T", value)
	}
	return snapshot
}

func TestSessionPropertiesDeriveMessagesIsDeterministic(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		s := buildPropertySession(t, fmt.Sprintf("prop-%d", seed), g.log(25))
		first, err := s.DeriveMessages()
		mustOK(t, err)
		second, err := s.DeriveMessages()
		mustOK(t, err)
		if !sameMessages(t, first, second) {
			t.Fatalf("seed %d: derivation differs", seed)
		}
	}
}

func TestSessionPropertiesSeqIsStrictlyMonotonic(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		events := g.log(25)
		s := buildPropertySession(t, fmt.Sprintf("prop-%d", seed), events)
		for i, event := range s.Events() {
			if int(event.Seq) != i {
				t.Fatalf("seed %d: event %d has seq %d", seed, i, event.Seq)
			}
		}
		if int(s.Seq()) != len(events) {
			t.Fatalf("seed %d: seq = %d, want %d", seed, s.Seq(), len(events))
		}
	}
}

func TestSessionPropertiesReplayFromSeedReproducesDerivation(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		original := buildPropertySession(t, "prop", g.log(25))
		replayed, err := NewSession("replay", original.Events(), nil, nil, nil)
		mustOK(t, err)
		want, err := original.DeriveMessages()
		mustOK(t, err)
		got, err := replayed.DeriveMessages()
		mustOK(t, err)
		if !sameMessages(t, got, want) {
			t.Fatalf("seed %d: replay derivation differs", seed)
		}
		for i, event := range original.Events() {
			if replayed.Events()[i].Type != event.Type || replayed.Events()[i].Seq != event.Seq {
				t.Fatalf("seed %d: replay prefix differs at %d", seed, i)
			}
		}
		if replayed.Seq() != original.Seq()+1 {
			t.Fatalf("seed %d: replay seq = %d, want %d", seed, replayed.Seq(), original.Seq()+1)
		}
	}
}

func TestSessionPropertiesReplayingAnEndSeedLogAddsNoMarker(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		original := buildPropertySession(t, "prop", g.log(25))
		once, err := NewSession("idem-a", original.Events(), nil, nil, nil)
		mustOK(t, err)
		twice, err := NewSession("idem-b", once.Events(), nil, nil, nil)
		mustOK(t, err)
		if len(twice.Events()) != len(once.Events()) {
			t.Fatalf("seed %d: reseeding grew the log from %d to %d", seed, len(once.Events()), len(twice.Events()))
		}
	}
}

func TestSessionPropertiesNonMessageEventsNeverAffectDerivedHistory(t *testing.T) {
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		messageCount := g.rng.Intn(13)
		messages := make([]propertyEvent, messageCount)
		for i := range messages {
			messages[i] = g.messageEvent()
		}
		noiseCount := g.rng.Intn(13)
		noise := make([]propertyEvent, noiseCount)
		for i := range noise {
			noise[i] = g.nonMessageEvent()
		}
		clean, err := buildPropertySession(t, "clean", messages).DeriveMessages()
		if err != nil {
			// Derivation only fails when the projection needs an owner that is
			// absent; the fixtures never do.
			t.Fatal(err)
		}
		var interleaved []propertyEvent
		for mi, ni := 0, 0; mi < len(messages) || ni < len(noise); {
			takeNoise := ni < len(noise) && (mi >= len(messages) || g.rng.Intn(2) == 0)
			if takeNoise {
				interleaved = append(interleaved, noise[ni])
				ni++
			} else {
				interleaved = append(interleaved, messages[mi])
				mi++
			}
		}
		noisy, err := buildPropertySession(t, "noisy", interleaved).DeriveMessages()
		mustOK(t, err)
		if !sameMessages(t, noisy, clean) {
			t.Fatalf("seed %d: non-message events changed the derivation", seed)
		}
	}
}

func TestSessionPropertiesDerivedMessagesHaveKnownRoles(t *testing.T) {
	known := map[string]bool{llm.RoleUser: true, llm.RoleAssistant: true, llm.RoleSystem: true, llm.RoleTool: true}
	for seed := int64(0); seed < 50; seed++ {
		g := &propertyRandSource{rng: rand.New(rand.NewSource(seed))}
		s := buildPropertySession(t, "prop", g.log(25))
		messages, err := s.DeriveMessages()
		mustOK(t, err)
		before := types(s.Events())
		for _, message := range messages {
			if !known[message.Role] {
				t.Fatalf("seed %d: unknown role %q", seed, message.Role)
			}
		}
		eqStrings(t, types(s.Events()), before)
	}
}
