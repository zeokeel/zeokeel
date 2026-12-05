// Port of DSH packages/session/session-format-v1-to-v2/tests/validation.spec.ts.

package sessionformatv1tov2

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const vTextBlock = `{"type":"text","text":"hello"}`
const vUsage = `{"inputTokens":3,"outputTokens":2}`
const vReplayState = `{"response":{"id":"response"},"blocks":["text-meta"]}`

func userData(id string) string {
	if id == "" {
		id = "user"
	}
	return `{"id":` + sf.Stringify(id) + `,"role":"user","content":[` + vTextBlock + `],"source":{"kind":"user"}}`
}

type assistantOptions struct {
	content, stream, usage, replayState string // "" = default, "null" = omit (where the spec uses null)
	interrupted                         bool
}

func assistantData(opts assistantOptions) string {
	content := opts.content
	if content == "" {
		content = `[` + vTextBlock + `]`
	}
	source := `{"kind":"model","provider":"mock","model":"mock"`
	switch opts.replayState {
	case "":
		source += `,"replayState":` + vReplayState
	case "null":
	default:
		source += `,"replayState":` + opts.replayState
	}
	source += `}`
	stream := opts.stream
	if stream == "" {
		stream = `[{"type":"text-chunks","time0":3,"index":0,"dt":[],"texts":["hello"]},{"type":"chunk","time":4,"chunk":{"type":"usage","usage":` + vUsage + `}},{"type":"chunk","time":5,"chunk":{"type":"finish","reason":{"kind":"stop"},"replayState":` + vReplayState + `}}]`
	}
	out := `{"turn":1,"step":1,"message":{"id":"assistant","role":"assistant","content":` + content + `,"source":` + source + `},"stream":` + stream
	switch opts.usage {
	case "":
		out += `,"usage":` + vUsage
	case "null":
	default:
		out += `,"usage":` + opts.usage
	}
	if opts.interrupted {
		out += `,"interrupted":true`
	}
	return out + `}`
}

func toolResultData(includeMeta bool) *sf.Object {
	data := o(`{"turn":1,"step":1,"message":{"id":"tool","role":"user","content":[{"type":"tool-result","toolCallId":"call","content":[` + vTextBlock + `],"isError":false}],"source":{"kind":"tool","callId":"call"}}}`)
	if includeMeta {
		data.Set("meta", j(`{"durable":true}`))
	}
	return data
}

// vev mirrors the spec's event(type, seq, data, optional) with time = seq + 1.
func vev(typ string, seq int, data sf.Value, optional ...any) sf.Event {
	e := sf.NewObject("type", typ, "seq", seq, "time", seq+1, "data", data)
	for i := 0; i+1 < len(optional); i += 2 {
		e.Set(optional[i].(string), optional[i+1])
	}
	return e
}

const validationHeader = `{"version":2,"id":"validation","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const seededHeader = `{"version":2,"id":"seeded","createdAt":1,"isSeeded":true,"delegationDepth":0}`

func vArtifact(events ...sf.Event) *sf.Artifact {
	if events == nil {
		events = []sf.Event{}
	}
	return &sf.Artifact{Header: o(validationHeader), InheritedEventCount: 0, Events: events}
}

func withCut(a *sf.Artifact, cut int) *sf.Artifact { a.InheritedEventCount = cut; return a }
func withHeader(a *sf.Artifact, header string) *sf.Artifact {
	a.Header = o(header)
	return a
}

func assistantLifecycle(typ string, data string) *sf.Artifact {
	var extra []any
	if typ == "assistant/message" {
		extra = []any{"surfaceOp", "append"}
	}
	return vArtifact(
		vev("turn/start", 0, j(`{"turn":1}`)),
		vev("step/start", 1, j(`{"turn":1,"step":1}`)),
		vev(typ, 2, j(data), extra...),
		vev("step/end", 3, j(`{"turn":1,"step":1}`)),
		vev("turn/end", 4, j(`{"turn":1,"reason":{"kind":"completed"}}`)),
	)
}

func headerError(value sf.Value) (err error) {
	defer catch(&err)
	assertReleasedV2Header(value)
	return nil
}

func releasedV2Known() map[string]bool { return set(ReleasedV2EventTypes...) }

type artifactCase struct {
	name     string
	value    *sf.Artifact
	expected string
}

func TestReleasedV2HeaderValidation(t *testing.T) {
	minimal := o(`{"version":2,"id":"validation","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	t.Run("accepts minimal and complete logical headers", func(t *testing.T) {
		expectNoError(t, AssertReleasedV2Header(minimal))
		expectNoError(t, AssertReleasedV2Header(minimal.With("cwd", "/work", "parentSession", "parent", "origin", "subagent", "agentPreset", "default")))
	})
	cases := []struct {
		name     string
		value    sf.Value
		expected string
	}{
		{"null", nil, `must be an object`},
		{"array", []sf.Value{}, `must be an object`},
		{"scalar", "header", `must be an object`},
		{"missing field", minimal.Without("id"), `lacks required field id`},
		{"unexpected field", minimal.With("extra", true), `unexpected field extra`},
		{"wrong version", minimal.With("version", 1), `expected format v2`},
		{"non-string id", minimal.With("id", 1), `id must be a string`},
		{"invalid createdAt", minimal.With("createdAt", -1), `createdAt`},
		{"invalid depth", minimal.With("delegationDepth", -1), `delegationDepth`},
		{"invalid isSeeded", minimal.With("isSeeded", 1), `isSeeded must be boolean`},
		{"non-string cwd", minimal.With("cwd", 1), `cwd must be absolute`},
		{"relative cwd", minimal.With("cwd", "relative"), `cwd must be absolute`},
		{"invalid parent", minimal.With("parentSession", 1), `parentSession must be a string`},
		{"invalid preset", minimal.With("agentPreset", 1), `agentPreset must be a string`},
		{"invalid origin", minimal.With("origin", "parent"), `origin must be "subagent"`},
	}
	for _, c := range cases {
		t.Run("rejects exact logical header drift: "+c.name, func(t *testing.T) {
			expectError(t, headerError(c.value), c.expected)
		})
	}
}

func TestReleasedV2EventEnvelopesAndPayloads(t *testing.T) {
	t.Run("accepts empty artifacts and ordinary log events with a true ignorable marker", func(t *testing.T) {
		expectNoError(t, AssertReleasedV2Artifact(vArtifact()))
		expectNoError(t, AssertReleasedV2Artifact(vArtifact(vev("feedback/record", 0, j(`{"text":"feedback"}`), "ignorable", true))))
	})

	t.Run("preserves the referenced Session generation across containing-log migration", func(t *testing.T) {
		containing := func(version int) *sf.Artifact {
			return vArtifact(vev("user/message", 0, j(`{"id":"reference","role":"user","content":[`+vTextBlock+`],"source":{"kind":"session-reference","form":"recall","version":1,"references":[{"sessionId":"source","label":"Source","capturedFormatVersion":`+sf.FormatNumber(float64(version))+`,"capturedThroughSeq":0,"compacted":false,"originalMessages":1,"retainedMessages":1,"omittedMessages":0,"omittedBytes":0,"truncated":false,"inputIndex":0}]}}`), "surfaceOp", "append"))
		}
		expectNoError(t, AssertReleasedV2Artifact(containing(1)))
		expectNoError(t, AssertReleasedV2Artifact(containing(2)))
		expectError(t, AssertReleasedV2Artifact(containing(0)), `capturedFormatVersion`)
		expectError(t, AssertReleasedV2Artifact(containing(3)), `capturedFormatVersion`)
	})

	x := j(`{"text":"x"}`)
	drift := []artifactCase{
		{"inherited count beyond events", withCut(vArtifact(), 1), `exceeds its events`},
		{"unseeded inherited count", withCut(vArtifact(vev("feedback/record", 0, x)), 1), `unseeded.*inherited events`},
		{"non-object event", vArtifact(nil), `event 0 must be an object`},
		{"non-string type", vArtifact(o(`{"type":1,"seq":0,"time":1,"data":{}}`)), `type must be a string`},
		{"unknown type", vArtifact(vev("external/unknown", 0, j(`{}`), "ignorable", true)), `unknown event type.*external/unknown`},
		{"missing envelope field", vArtifact(o(`{"type":"feedback/record","seq":0,"time":1}`)), `lacks required field data`},
		{"extra log field", vArtifact(vev("feedback/record", 0, x, "surfaceOp", "append")), `unexpected field surfaceOp`},
		{"extra surface field", vArtifact(vev("user/message", 0, j(userData("")), "surfaceOp", "append", "extra", true)), `unexpected field extra`},
		{"non-dense seq", vArtifact(vev("feedback/record", 1, x)), `not dense`},
		{"unsafe time", vArtifact(vev("feedback/record", 0, x).With("time", 0.5)), `time`},
		{"false ignorable marker", vArtifact(vev("feedback/record", 0, x, "ignorable", false)), `ignorable must be true`},
		{"non-object payload", vArtifact(vev("feedback/record", 0, nil)), `data must be an object`},
		{"missing payload member", vArtifact(vev("feedback/record", 0, j(`{}`))), `lacks required field text`},
		{"extra payload member", vArtifact(vev("feedback/record", 0, j(`{"text":"x","extra":true}`))), `unexpected field extra`},
		{"invalid payload semantics", vArtifact(vev("feedback/record", 0, j(`{"text":""}`))), `non-empty string`},
	}
	for _, c := range drift {
		t.Run("rejects exact event or payload drift: "+c.name, func(t *testing.T) {
			expectError(t, AssertReleasedV2Artifact(c.value), c.expected)
		})
	}

	production := []artifactCase{
		{"inherited count beyond events", withCut(vArtifact(), 1), `exceeds its events`},
		{"unseeded inherited count", withCut(vArtifact(vev("feedback/record", 0, x)), 1), `unseeded.*inherited events`},
		{"non-string type", vArtifact(o(`{"type":1,"seq":0,"time":1,"data":{}}`)), `type must be a string`},
		{"non-dense seq", vArtifact(vev("feedback/record", 1, x)), `not dense`},
		{"false ignorable marker", vArtifact(vev("feedback/record", 0, x, "ignorable", false)), `ignorable must be true`},
	}
	for _, c := range production {
		t.Run("rejects production artifact drift before payload restoration: "+c.name, func(t *testing.T) {
			_, err := RestoreReleasedV2Artifact(c.value, releasedV2Known())
			expectError(t, err, c.expected)
		})
	}

	t.Run("validates present and absent opaque payload members before relationship checks", func(t *testing.T) {
		for _, includeMeta := range []bool{false, true} {
			value := vArtifact(
				vev("turn/start", 0, j(`{"turn":1}`)),
				vev("step/start", 1, j(`{"turn":1,"step":1}`)),
				vev("tool/result", 2, toolResultData(includeMeta), "surfaceOp", "append"),
			)
			expectError(t, AssertReleasedV2Artifact(value), `no advertised tool lifecycle`)
		}
		invalidOpaque := toolResultData(true)
		invalidOpaque.Set("meta", sf.NewObject().With("callback", sf.Undefined))
		err := AssertReleasedV2Artifact(vArtifact(
			vev("turn/start", 0, j(`{"turn":1}`)),
			vev("step/start", 1, j(`{"turn":1,"step":1}`)),
			vev("tool/result", 2, invalidOpaque, "surfaceOp", "append"),
		))
		if err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestReleasedV2AssistantStreams(t *testing.T) {
	t.Run("accepts successful, interrupted, legacy-empty, and failed-attempt streams", func(t *testing.T) {
		expectNoError(t, AssertReleasedV2Artifact(assistantLifecycle("assistant/message", assistantData(assistantOptions{}))))
		expectNoError(t, AssertReleasedV2Artifact(assistantLifecycle("assistant/message", assistantData(assistantOptions{interrupted: true}))))
		expectNoError(t, AssertReleasedV2Artifact(assistantLifecycle("assistant/message", assistantData(assistantOptions{
			content: `[]`, stream: `[]`, usage: "null", replayState: "null",
		}))))
		expectNoError(t, AssertReleasedV2Artifact(assistantLifecycle("assistant/attempt",
			`{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":3,"index":0,"dt":[1],"texts":["a","b"]}]}`)))
	})

	cases := []artifactCase{
		{"non-array stream", assistantLifecycle("assistant/attempt", `{"turn":1,"step":1,"stream":null}`), `invalid embedded stream`},
		{"invalid compact record", assistantLifecycle("assistant/attempt", `{"turn":1,"step":1,"stream":[{"type":"future"}]}`), `invalid embedded stream`},
		{"invalid embedded chunk semantics", assistantLifecycle("assistant/attempt", `{"turn":1,"step":1,"stream":[{"type":"chunk","time":3,"chunk":{"type":"future"}}]}`), `invalid embedded stream`},
		{"invalid turn coordinate", assistantLifecycle("assistant/attempt", `{"turn":-1,"step":1,"stream":[]}`), `turn`},
		{"invalid step coordinate", assistantLifecycle("assistant/attempt", `{"turn":1,"step":-1,"stream":[]}`), `step`},
		{"content disagreement", assistantLifecycle("assistant/message", assistantData(assistantOptions{content: `[{"type":"text","text":"different"}]`})), `content disagrees`},
		{"usage disagreement", assistantLifecycle("assistant/message", assistantData(assistantOptions{usage: `{"inputTokens":9,"outputTokens":2}`})), `usage disagrees`},
		{"replay disagreement", assistantLifecycle("assistant/message", assistantData(assistantOptions{replayState: `{"response":{"id":"different"},"blocks":["text-meta"]}`})), `replay state disagrees`},
	}
	for _, c := range cases {
		t.Run("rejects an invalid embedded stream or projection: "+c.name, func(t *testing.T) {
			expectError(t, AssertReleasedV2Artifact(c.value), c.expected)
		})
	}
}

func TestReleasedV2SeedAndSurfaceRelationships(t *testing.T) {
	t.Run("accepts tagged seeded lineage and an ordinary unseeded marker", func(t *testing.T) {
		expectNoError(t, AssertReleasedV2Artifact(withHeader(vArtifact(vev("session/end-seed", 0, j(`{"inherited":true}`))), seededHeader)))
		expectNoError(t, AssertReleasedV2Artifact(vArtifact(vev("session/end-seed", 0, j(`{}`)))))
	})

	seed := []artifactCase{
		{"seeded marker cut mismatch", withCut(withHeader(vArtifact(vev("session/end-seed", 0, j(`{"inherited":true}`))), seededHeader), 1), `seeded header disagrees`},
		{"seeded header without marker", withHeader(vArtifact(), seededHeader), `seeded header disagrees`},
		{"unseeded tagged marker", vArtifact(vev("session/end-seed", 0, j(`{"inherited":true}`))), `unseeded.*inherited end-seed`},
		{"invalid inherited tag", vArtifact(vev("session/end-seed", 0, j(`{"inherited":false}`))), `inherited must be true`},
	}
	for _, c := range seed {
		t.Run("rejects seed lineage disagreement: "+c.name, func(t *testing.T) {
			expectError(t, AssertReleasedV2Artifact(c.value), c.expected)
		})
	}

	t.Run("rejects production seed lineage disagreement", func(t *testing.T) {
		known := releasedV2Known()
		_, err := RestoreReleasedV2Artifact(withHeader(vArtifact(), seededHeader), known)
		expectError(t, err, `seeded header disagrees`)
		_, err = RestoreReleasedV2Artifact(vArtifact(vev("session/end-seed", 0, j(`{"inherited":true}`))), known)
		expectError(t, err, `unseeded.*inherited end-seed`)
	})

	t.Run("accepts append and exact replacement surface operations", func(t *testing.T) {
		expectNoError(t, AssertReleasedV2Artifact(vArtifact(vev("user/message", 0, j(userData("one")), "surfaceOp", "append"))))
		expectNoError(t, AssertReleasedV2Artifact(vArtifact(
			vev("user/message", 0, j(userData("one")), "surfaceOp", "append"),
			vev("user/message", 1, j(userData("two")), "surfaceOp", j(`{"op":"replace","start":0,"end":0}`), "sourceEventSeqs", sf.Arr(0)),
		)))
	})

	x := j(`{"text":"x"}`)
	user := func(seq int, extra ...any) sf.Event { return vev("user/message", seq, j(userData("")), extra...) }
	fb := vev("feedback/record", 0, x)
	surface := []artifactCase{
		{"assistant chunk references", vArtifact(
			user(0, "surfaceOp", "append"),
			vev("assistant/message", 1, j(assistantData(assistantOptions{content: `[]`, stream: `[]`, usage: "null", replayState: "null"})), "surfaceOp", "append", "sourceEventSeqs", sf.Arr(0)),
		), `obsolete chunk references`},
		{"non-array source-event references", vArtifact(fb, user(1, "surfaceOp", "append", "sourceEventSeqs", 0)), `must be an array`},
		{"invalid source-event reference", vArtifact(fb, user(1, "surfaceOp", "append", "sourceEventSeqs", sf.Arr(-1))), `sourceEventSeqs member`},
		{"current source-event reference", vArtifact(fb, user(1, "surfaceOp", "append", "sourceEventSeqs", sf.Arr(1))), `unique earlier seqs`},
		{"duplicate source-event reference", vArtifact(fb, vev("feedback/record", 1, j(`{"text":"y"}`)), user(2, "surfaceOp", "append", "sourceEventSeqs", sf.Arr(0, 0))), `unique earlier seqs`},
		{"empty source-event references", vArtifact(fb, user(1, "surfaceOp", "append", "sourceEventSeqs", []sf.Value{})), `must be non-empty`},
		{"missing operation", vArtifact(user(0)), `requires a surfaceOp`},
		{"non-object replacement", vArtifact(fb, user(1, "surfaceOp", true)), `surfaceOp must be a JSON object`},
		{"missing replacement member", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":0}`))), `lacks required member "end"`},
		{"extra replacement member", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":0,"end":0,"extra":true}`))), `unexpected member "extra"`},
		{"wrong replacement op", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"append","start":0,"end":0}`))), `surfaceOp must replace`},
		{"invalid replacement start", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":-1,"end":0}`))), `surface start`},
		{"invalid replacement end", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":0,"end":-1}`))), `surface end`},
		{"reversed replacement", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":1,"end":0}`))), `invalid surface replacement`},
		{"replacement reaches current event", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":0,"end":1}`))), `invalid surface replacement`},
		{"replacement misses current surface", vArtifact(fb, user(1, "surfaceOp", j(`{"op":"replace","start":0,"end":0}`), "sourceEventSeqs", sf.Arr(0))), `range is not on the current surface`},
	}
	for _, c := range surface {
		t.Run("rejects invalid surface metadata or relationships: "+c.name, func(t *testing.T) {
			expectError(t, AssertReleasedV2Artifact(c.value), c.expected)
		})
	}

	t.Run("reports cross-event relationship errors after exact local validation", func(t *testing.T) {
		expectError(t, AssertReleasedV2Artifact(vArtifact(vev("turn/end", 0, j(`{"turn":1,"reason":{"kind":"completed"}}`)))), `no matching open turn`)
		expectError(t, AssertReleasedV2Artifact(vArtifact(vev("session-log-deepseek/delivery-accepted", 0, j(`{"sessionId":"other","throughSeq":0,"sessionFormatVersion":2}`)))), `throughSeq`)
	})
}

func TestReleasedV2RestorationSeam(t *testing.T) {
	t.Run("returns the same validated artifact and preserves safe vocabulary extensions", func(t *testing.T) {
		same := func(value *sf.Artifact, known map[string]bool) {
			t.Helper()
			got, err := RestoreReleasedV2Artifact(value, known)
			expectNoError(t, err)
			if got != value {
				t.Fatal("expected the same artifact")
			}
		}
		same(vArtifact(), releasedV2Known())
		same(vArtifact(vev("external/ignorable", 0, j(`{"retained":true}`), "ignorable", true)), releasedV2Known())
		installed := releasedV2Known()
		installed["external/installed"] = true
		same(vArtifact(vev("external/installed", 0, j(`{"retained":true}`))), installed)
		same(vArtifact(vev("turn/start", 0, j(`{"turn":1,"postReleaseMember":true}`))), releasedV2Known())
		_, err := RestoreReleasedV2Artifact(vArtifact(vev("external/unknown", 0, j(`{}`))), releasedV2Known())
		expectError(t, err, `unknown event type`)
	})
}
