// Port of DSH packages/session/session-format-v3-to-v4/tests/validation.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var validationKnown = set("turn/start", "step/start", "assistant/message", "tool/call", "tool/result", "step/end", "turn/end", "user/message", "session/end-seed")

func validationHeader(overrides string) *sf.Object {
	h := o(`{"version":4,"id":"v4-session","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	if overrides != "" {
		o(overrides).Range(func(k string, v sf.Value) bool { h.Set(k, v); return true })
	}
	return h
}

func validationArtifact(evs []sf.Event, h *sf.Object, inherited int) *sf.Artifact {
	if h == nil {
		h = validationHeader("")
	}
	return &sf.Artifact{Header: h, InheritedEventCount: inherited, Events: evs}
}

// conversation is one canonical released-v4 turn: call a tool and receive its result.
func conversation() []sf.Event {
	return events(
		j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		j(`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
		j(`{"type":"assistant/message","seq":2,"time":3,"surfaceOp":"append","data":{"turn":1,"step":1,
			"message":{"id":"assistant-1","role":"assistant","content":[{"type":"text","text":"calling"},{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}},
			"stream":[{"type":"chunk","time":3,"chunk":{"type":"block-end","index":1,"block":{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}}}]}}`),
		j(`{"type":"tool/call","seq":3,"time":4,"data":{"turn":1,"step":1,"callId":"call-1","name":"bash","arguments":"{}"}}`),
		j(`{"type":"tool/result","seq":4,"time":5,"surfaceOp":"append","data":{"turn":1,"step":1,
			"message":{"id":"tool-1","role":"tool","content":[{"type":"text","text":"ok"}],"source":{"kind":"tool","callId":"call-1"},"toolCallId":"call-1","isError":false}}}`),
		j(`{"type":"step/end","seq":5,"time":6,"data":{"turn":1,"step":1}}`),
		j(`{"type":"turn/end","seq":6,"time":7,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	)
}

func reseq(evs []sf.Event) []sf.Event {
	for i, e := range evs {
		e.Set("seq", i)
	}
	return evs
}

func insert(evs []sf.Event, at int, e sf.Event) []sf.Event {
	out := append([]sf.Event{}, evs[:at]...)
	out = append(out, e)
	return append(out, evs[at:]...)
}

func TestAssertReleasedV4Header(t *testing.T) {
	t.Run("accepts the minimal and complete header images", func(t *testing.T) {
		expectNoError(t, v4.AssertReleasedV4Header(validationHeader("")))
		expectNoError(t, v4.AssertReleasedV4Header(validationHeader(`{"cwd":"/work","parentSession":"parent","origin":"subagent","agentPreset":"headless","isSeeded":true}`)))
	})

	t.Run("refuses malformed headers", func(t *testing.T) {
		for _, c := range []struct{ name, overrides, pattern string }{
			{"wrong version", `{"version":2}`, `expected format v4`},
			{"non-string id", `{"id":3}`, `id must be a string`},
			{"non-count createdAt", `{"createdAt":"x"}`, `createdAt`},
			{"non-count delegationDepth", `{"delegationDepth":-1}`, `delegationDepth`},
			{"non-boolean isSeeded", `{"isSeeded":1}`, `isSeeded must be boolean`},
			{"relative cwd", `{"cwd":"work"}`, `cwd must be absolute`},
			{"non-string parentSession", `{"parentSession":3}`, `parentSession must be a string`},
			{"non-string agentPreset", `{"agentPreset":3}`, `agentPreset must be a string`},
			{"invalid origin", `{"origin":"other"}`, `origin must be "subagent"`},
		} {
			t.Run(c.name, func(t *testing.T) {
				expectError(t, v4.AssertReleasedV4Header(validationHeader(c.overrides)), c.pattern)
			})
		}
	})
}

func TestRestoreReleasedV4Artifact(t *testing.T) {
	t.Run("validates dense envelopes, cuts, and event vocabulary", func(t *testing.T) {
		valid := validationArtifact(conversation(), nil, 0)
		if got := must(v4.RestoreReleasedV4Artifact(valid, validationKnown)); got != valid {
			t.Fatal("expected the same artifact")
		}
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(conversation(), validationHeader(`{"isSeeded":true}`), 20), validationKnown)
		expectError(t, err, `inherited event count exceeds its events`)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact(events(j(`{"type":"session/end-seed","seq":0,"time":1,"data":{"inherited":true}}`)), nil, 0), validationKnown)
		expectError(t, err, `format v4 unseeded Session contains an inherited end-seed marker`)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact(conversation(), nil, 1), validationKnown)
		expectError(t, err, `unseeded format v4 Session has inherited events`)
	})

	t.Run("retains unknown child membership and rejects invalid identities or duplicate child ids", func(t *testing.T) {
		known := set("turn/start", "step/start", "assistant/message", "tool/call", "tool/result", "step/end", "turn/end", "user/message", "session/end-seed", "subagent/catalog")
		data := o(`{"version":1,"childId":"unreadable","childCreatedAt":2,"mode":"unknown"}`)
		event := sf.NewObject("type", "subagent/catalog", "seq", 0, "time", 1, "data", data)
		valid := validationArtifact(events(event), nil, 0)
		if got := must(v4.RestoreReleasedV4Artifact(valid, known)); got != valid {
			t.Fatal("expected the same artifact")
		}
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(events(event.With("data", data.With("label", "retained"))), nil, 0), known)
		expectNoError(t, err)
		for _, invalid := range []sf.Value{nil, data.With("version", 0), data.With("version", 2), data.With("childId", 1),
			data.With("childCreatedAt", -1), data.With("mode", "invalid"), data.With("label", nil)} {
			_, err := v4.RestoreReleasedV4Artifact(validationArtifact(events(event.With("data", invalid)), nil, 0), known)
			expectAnyError(t, err)
		}
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact(events(event, event.With("seq", 1)), nil, 0), known)
		expectErrorText(t, err, "duplicate catalog child")
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact(events(event, sf.NewObject("type", "subagent/catalog", "seq", 1, "time", 1,
			"data", data.With("mode", "one-shot"))), nil, 0), known)
		expectErrorText(t, err, "duplicate catalog child")
	})

	t.Run("validates only the envelope in physical mode", func(t *testing.T) {
		unknown := reseq(insert(conversation(), 2, o(`{"type":"campaign/unknown","seq":0,"time":1,"data":{"x":1}}`)))
		expectNoError(t, v4.AssertReleasedV4Artifact(validationArtifact(unknown, nil, 0)))
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(unknown, nil, 0), validationKnown)
		expectError(t, err, `unknown event type`)
	})

	t.Run("refuses unknown non-ignorable types and admits ignorable ones", func(t *testing.T) {
		unknown := insert(conversation(), 2, o(`{"type":"campaign/unknown","seq":99,"time":1,"data":{"x":1}}`))
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(unknown, nil, 0), validationKnown)
		expectError(t, err, `unknown event type`)
		ignorable := reseq(insert(conversation(), 0, o(`{"type":"campaign/unknown","seq":0,"time":1,"ignorable":true,"data":{"x":1}}`)))
		known := set("turn/start", "step/start", "assistant/message", "tool/call", "tool/result", "step/end", "turn/end", "user/message", "session/end-seed", "campaign/unknown")
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact(ignorable, nil, 0), known)
		expectNoError(t, err)
	})

	t.Run("enforces V4-owned event density", func(t *testing.T) {
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(events(j(`{"type":"turn/start","time":1,"data":{}}`)), nil, 0), validationKnown)
		expectError(t, err, `is not dense`)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact([]sf.Event{conversation()[0], conversation()[1].With("seq", 3)}, nil, 0), validationKnown)
		expectError(t, err, `is not dense`)
	})

	t.Run("enforces end-seed marker agreement", func(t *testing.T) {
		marker := func(seq int, inherited bool) sf.Event {
			data := sf.NewObject()
			if inherited {
				data.Set("inherited", true)
			}
			return sf.NewObject("type", "session/end-seed", "seq", seq, "time", 1, "data", data)
		}
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact([]sf.Event{marker(0, true)}, validationHeader(`{"isSeeded":true}`), 0), validationKnown)
		expectNoError(t, err)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact([]sf.Event{marker(0, false), marker(1, true)}, validationHeader(`{"isSeeded":true}`), 0), validationKnown)
		expectError(t, err, `seeded header disagrees`)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact([]sf.Event{marker(0, true)}, nil, 0), validationKnown)
		expectError(t, err, `unseeded Session contains an inherited end-seed marker`)
	})

	t.Run("refuses non-object records and non-string event types", func(t *testing.T) {
		_, err := v4.RestoreReleasedV4Artifact(validationArtifact(events(j(`{"type":3,"seq":0,"time":1,"data":{}}`)), nil, 0), validationKnown)
		expectError(t, err, `unknown event type`)
		_, err = v4.RestoreReleasedV4Artifact(validationArtifact([]sf.Event{nil}, nil, 0), validationKnown)
		expectAnyError(t, err)
	})
}
