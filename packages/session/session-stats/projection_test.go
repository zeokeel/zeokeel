// Port of DSH packages/session/session-stats/tests/{projection,
// loader-composition}.spec.ts (selected cases; see PARITY.md).

package sessionstats

import (
	"fmt"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// at builds one synthetic committed event with a controlled timestamp.
func at(t *testing.T, time int, eventType, data string) session.SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON(fmt.Appendf(nil, `{"type":%q,"seq":%d,"time":%d,"data":%s}`, eventType, time, time, data))
	if err != nil {
		t.Fatal(err)
	}
	event, err := session.EventFromValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func fold(events ...session.SessionEvent) SessionStatsProjection {
	state := initState(session.SessionHeader{}, 0)
	for _, event := range events {
		state = SessionStatsProjectionDefinition.Apply(state, event)
	}
	return *SessionStatsProjectionDefinition.Wire.View(state).(*SessionStatsProjection)
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

const msgAnswer = `{"role":"assistant","id":"m","content":[{"type":"text","text":"answer"}],"source":{"kind":"model","provider":"mock","model":"mock"}}`

func messageAt(t *testing.T, time int, stream, usage string) session.SessionEvent {
	extra := ""
	if usage != "" {
		extra = `,"usage":` + usage
	}
	return at(t, time, "assistant/message", `{"turn":1,"step":1,"message":`+msgAnswer+`,"stream":`+stream+extra+`}`)
}

func chunk(time int, c string) string {
	return fmt.Sprintf(`{"type":"chunk","time":%d,"chunk":%s}`, time, c)
}

func TestFullyRecordedStep(t *testing.T) {
	got := fold(
		at(t, 1000, "step/start", `{"turn":1,"step":1}`),
		messageAt(t, 4800, `[`+chunk(1800, `{"type":"text-delta","index":0,"text":"a"}`)+`]`, `{"inputTokens":10,"outputTokens":60}`),
		at(t, 4900, "step/end", `{"turn":1,"step":1}`),
	)
	eq(t, got, SessionStatsProjection{Turns: 1, Steps: 1, LlmMs: 3800, TtftMs: 800, TtftSteps: 1, DecodeMs: 3000, DecodeTokens: 60})
}

func TestFirstTokenSurvivesRetry(t *testing.T) {
	attempt := func(time int, c string) session.SessionEvent {
		return at(t, time, "assistant/attempt", `{"turn":1,"step":1,"stream":[`+c+`]}`)
	}
	got := fold(
		at(t, 1000, "step/start", `{"turn":1,"step":1}`),
		attempt(1100, chunk(1100, `{"type":"text-delta","index":0,"text":""}`)),
		attempt(2000, chunk(1200, `{"type":"reasoning-delta","index":0,"text":"x"}`)),
		attempt(2500, chunk(1500, `{"type":"text-delta","index":0,"text":"later"}`)),
		messageAt(t, 5000, `[`+chunk(3000, `{"type":"text-delta","index":0,"text":"y"}`)+`]`, ""),
		at(t, 5100, "step/end", `{"turn":1,"step":1}`),
	)
	eq(t, got, SessionStatsProjection{Turns: 1, Steps: 1, LlmMs: 4000, TtftMs: 200, TtftSteps: 1})
}

func TestToolPairing(t *testing.T) {
	result := func(time int, id string) session.SessionEvent {
		return at(t, time, "tool/result", `{"turn":1,"step":1,"message":{"role":"tool","id":"r`+id+`","toolCallId":"`+id+`","content":[],"source":{"kind":"tool","callId":"`+id+`"}}}`)
	}
	call := func(time int, id string) session.SessionEvent {
		return at(t, time, "tool/call", `{"turn":1,"step":1,"callId":"`+id+`","name":"read","arguments":"{}"}`)
	}
	eq(t, fold(
		at(t, 1000, "step/start", `{"turn":1,"step":1}`),
		call(1100, "a"), call(1200, "b"),
		result(4200, "b"), result(1600, "a"), result(5000, "ghost"), result(5001, "toString"),
		at(t, 5100, "step/end", `{"turn":1,"step":1}`),
	), SessionStatsProjection{Turns: 1, Steps: 1, ToolMs: 3500})
	eq(t, fold(
		at(t, 1000, "step/start", `{"turn":1,"step":1}`),
		call(1100, "orphan"),
		at(t, 2000, "step/end", `{"turn":1,"step":1}`),
		at(t, 2100, "turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		result(9000, "orphan"),
	), SessionStatsProjection{Turns: 1, Steps: 1})
}

func TestInvalidUsageAndDuplicateMessage(t *testing.T) {
	start := at(t, 1000, "step/start", `{"turn":1,"step":1}`)
	message := messageAt(t, 2000, `[`+chunk(1400, `{"type":"text-delta","index":0,"text":"a"}`)+`]`, `{"inputTokens":1,"outputTokens":-5}`)
	eq(t, fold(start, message, at(t, 2100, "step/end", `{"turn":1,"step":1}`)),
		SessionStatsProjection{Turns: 1, Steps: 1, LlmMs: 1000, TtftMs: 400, TtftSteps: 1})
	state := SessionStatsProjectionDefinition.Apply(SessionStatsProjectionDefinition.Apply(initState(session.SessionHeader{}, 0), start), message)
	if SessionStatsProjectionDefinition.Apply(state, messageAt(t, 2050, `[]`, "")) != state {
		t.Fatal("duplicate message changed state")
	}
	// Negative clock skew clamps to zero.
	eq(t, fold(at(t, 2000, "step/start", `{"turn":1,"step":1}`), messageAt(t, 1000, `[]`, ""), at(t, 2100, "step/end", `{"turn":1,"step":1}`)),
		SessionStatsProjection{Turns: 1, Steps: 1})
}

func TestRegistryDriveAndUnload(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(sp.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, _ := root.Get(session.Key)
	registry, _ := root.Get(sp.Key)
	s, _ := store.Create(root, "counted", nil)
	appendEvent := func(eventType string, data any) {
		if _, err := s.Append(eventType, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(session.EventTurnStart, session.TurnStartData{Turn: 1})
	appendEvent(session.EventStepStart, session.StepData{Turn: 1, Step: 1})
	appendEvent(session.EventStepEnd, session.StepData{Turn: 1, Step: 1})
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := registry.Snapshot(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, *snap.Values["sessionStats"].(*SessionStatsProjection), SessionStatsProjection{Turns: 1, Steps: 1})
	if _, ok := registry.SummaryKeys()["sessionStats"]; ok {
		t.Fatal("sessionStats must be summary-excluded")
	}
	fiber.Dispose()
	snap, _ = registry.Snapshot(s, nil)
	if _, ok := snap.Values["sessionStats"]; ok {
		t.Fatal("key survived unload")
	}
}
