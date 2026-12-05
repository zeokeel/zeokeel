// Port of DSH packages/session/session-format-v2-to-v3/tests/structural-regressions.spec.ts.
//
// Structural promotion preserves each historical request and distinguishes local from captured coordinates.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const structuralHeader = `{"version":2,"id":"structural-regressions","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const structuralConfig = `{"provider":"mock","model":"mock"}`

func srMessage(id string) *sf.Object {
	return sf.NewObject("id", id, "role", "user", "source", j(`{"kind":"user"}`), "content", []sf.Value{sf.NewObject("type", "text", "text", id)})
}

func srRow(typ string, d sf.Value, fields ...any) sf.Event {
	return sf.NewObject("type", typ, "seq", 0, "time", 0, "data", d).With(fields...)
}

func srUser(id string) sf.Event { return srRow("user/message", srMessage(id), "surfaceOp", "append") }

func srRequest(system ...string) sf.Event {
	header := sf.NewObject("config", j(structuralConfig))
	if len(system) > 0 {
		header.Set("system", system[0])
	}
	return srRow("request/header", sf.NewObject("reason", "initial", "header", header))
}

func srDense(events ...[]sf.Event) []sf.Event {
	all := concat(events...)
	out := make([]sf.Event, len(all))
	for i, e := range all {
		out[i] = e.With("seq", i, "time", -100+i*7)
	}
	return out
}

func srOpening(turn, step int) []sf.Event {
	return []sf.Event{srRow("turn/start", sf.NewObject("turn", turn)), srRow("step/start", sf.NewObject("turn", turn, "step", step))}
}

func srClosing(turn, step int) []sf.Event {
	return []sf.Event{srRow("step/end", sf.NewObject("turn", turn, "step", step)), srRow("turn/end", sf.NewObject("turn", turn, "reason", j(`{"kind":"completed"}`)))}
}

func srTurn(number int, prompt string) []sf.Event {
	return concat(srOpening(number, 1), []sf.Event{srUser("user-" + sf.FormatNumber(float64(number))), srRequest(prompt)}, srClosing(number, 1))
}

func srMigrate(events []sf.Event, sourceHeader *sf.Object, cut sf.OptionalCount) (*sf.Artifact, error) {
	if sourceHeader == nil {
		sourceHeader = o(structuralHeader)
	}
	artifact, err := runStage(sourceHeader, cut, "decoded", events)
	if err != nil {
		return nil, err
	}
	return RestoreReleasedV3Artifact(artifact, noKnown())
}

// codecRoundTrip encodes and strictly decodes through the V3 codec alone, then restores.
func codecRoundTrip(artifact *sf.Artifact) (*sf.Artifact, error) {
	physicalHeader, err := ReleasedV3SessionFormatCodec.EncodeHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		return nil, err
	}
	decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryStrict)
	if err != nil {
		return nil, err
	}
	collector := &sf.EventCollector{}
	for _, e := range artifact.Events {
		row, err := ReleasedV3SessionFormatCodec.EncodeEvent(e)
		if err != nil {
			return nil, err
		}
		if err := decoder.DecodeRow(row, collector); err != nil {
			return nil, err
		}
	}
	inherited, err := decoder.Finish(collector)
	if err != nil {
		return nil, err
	}
	values := collector.Values
	if values == nil {
		values = []sf.Event{}
	}
	return RestoreReleasedV3Artifact(&sf.Artifact{Header: decoder.Header(), InheritedEventCount: inherited, Events: values}, noKnown())
}

func expectRoundTrip(t *testing.T, artifact *sf.Artifact) {
	t.Helper()
	got, err := codecRoundTrip(artifact)
	expectNoError(t, err)
	expectArtifactEqual(t, got, artifact)
}

func srRequestMessages(t *testing.T, events []sf.Event) []sf.Value {
	t.Helper()
	surface := []sf.Event{}
	requests := []sf.Value{}
	indexOf := func(seq sf.Value) int {
		for i, candidate := range surface {
			if sf.StrictEqual(candidate.At("seq"), seq) {
				return i
			}
		}
		return -1
	}
	for _, event := range events {
		if op := event.At("surfaceOp"); op == "append" {
			surface = append(surface, event)
		} else if !sf.IsUndefined(op) {
			operation := op.(*sf.Object)
			start, end := indexOf(operation.At("startSeq")), indexOf(operation.At("endSeq"))
			if start < 0 || end < start {
				t.Fatalf("invalid replacement %s", sf.Stringify(operation))
			}
			surface = append(surface[:start], append([]sf.Event{event}, surface[end+1:]...)...)
		}
		if eventType(event) == "request/header" {
			messages := []sf.Value{}
			for _, entry := range surface {
				value := data(entry)
				if eventType(entry) != "user/message" {
					value = value.At("message").(*sf.Object)
				}
				if content, _ := sf.AsArray(value.At("content")); len(content) > 0 {
					messages = append(messages, sf.NewObject("role", value.At("role"), "content", value.At("content")))
				}
			}
			requests = append(requests, messages)
		}
	}
	return requests
}

func srVisible(role, text string) sf.Value {
	return sf.NewObject("role", role, "content", []sf.Value{sf.NewObject("type", "text", "text", text)})
}

func systemsOf(artifact *sf.Artifact) []sf.Event {
	return filterEvents(artifact.Events, ofType("system/message"))
}

func systemID(event sf.Event) sf.Value { return data(event).At("message").(*sf.Object).At("id") }

func startedToolCall() []sf.Event {
	return []sf.Event{
		srRow("assistant/message", j(`{"turn":1,"step":1,"stream":[],"message":{"id":"tool-request","role":"assistant","source":{"kind":"model","provider":"mock","model":"mock"},"content":[{"type":"tool-call","id":"call","name":"read","arguments":"{}"}]}}`), "surfaceOp", "append"),
		srRow("tool/call", j(`{"turn":1,"step":1,"callId":"call","name":"read","arguments":"{}"}`)),
	}
}

type carrier struct {
	name  string
	carry func(value *sf.Object) sf.Event
}

var srCarriers = []carrier{
	{"user", func(value *sf.Object) sf.Event { return srRow("user/message", value, "surfaceOp", "append") }},
	{"assistant", func(value *sf.Object) sf.Event {
		return srRow("assistant/message", sf.NewObject("turn", 1, "step", 1, "stream", []sf.Value{}, "message", value.With("role", "assistant", "source", j(`{"kind":"model","provider":"mock","model":"mock"}`))), "surfaceOp", "append")
	}},
	{"tool", func(value *sf.Object) sf.Event {
		return srRow("tool/result", sf.NewObject("turn", 1, "step", 1, "message", value.With("source", j(`{"kind":"tool","callId":"call"}`), "content", j(`[{"type":"tool-result","toolCallId":"call","content":[]}]`))), "surfaceOp", "append")
	}},
	{"inbox", func(value *sf.Object) sf.Event {
		return srRow("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{value}))
	}},
	{"title", func(value *sf.Object) sf.Event {
		return srRow("session/title-llm-request", sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(2), "route", j(structuralConfig), "system", "title",
			"messages", []sf.Value{value.With("source", j(`{"kind":"plugin","plugin":"dsh-session-title-llm"}`))}, "maxTokens", 20))
	}},
}

func TestStructuralPromptHistoryRegressions(t *testing.T) {
	t.Run("preserves every request across step and turn changes, repeated text, clear and reintroduction", func(t *testing.T) {
		input := srDense(srOpening(1, 1), []sf.Event{srUser("a"), srRequest("alpha"), srRow("step/end", j(`{"turn":1,"step":1}`)),
			srRow("step/start", j(`{"turn":1,"step":2}`)), srUser("b"), srRequest("beta"), srRequest("beta")}, srClosing(1, 2),
			srOpening(2, 1), []sf.Event{srUser("c"), srRequest(), srRequest("alpha")}, srClosing(2, 1))
		before := jsonOf(input)
		target, err := srMigrate(input, nil, sf.UnknownCount)
		expectNoError(t, err)
		a, b, c := srVisible("user", "a"), srVisible("user", "b"), srVisible("user", "c")
		expectEqual(t, srRequestMessages(t, target.Events), []sf.Value{
			[]sf.Value{srVisible("system", "alpha"), a},
			[]sf.Value{srVisible("system", "beta"), a, b},
			[]sf.Value{srVisible("system", "beta"), a, b},
			[]sf.Value{a, b, c},
			[]sf.Value{srVisible("system", "alpha"), a, b, c},
		})
		got := []sf.Value{}
		for _, e := range systemsOf(target) {
			got = append(got, []sf.Value{e.At("seq"), e.At("time"), data(e).At("turn"), data(e).At("step"), e.At("surfaceOp"), e.At("sourceEventSeqs")})
		}
		u := sf.Undefined
		expectEqual(t, got, []sf.Value{
			[]sf.Value{2.0, input[1].At("time"), 1.0, 1.0, "append", u},
			[]sf.Value{4.0, input[3].At("time"), 1.0, 1.0, j(`{"op":"replace","startSeq":2,"endSeq":2}`), sf.Arr(2)},
			[]sf.Value{9.0, input[7].At("time"), 1.0, 2.0, j(`{"op":"replace","startSeq":4,"endSeq":4}`), sf.Arr(4)},
			[]sf.Value{17.0, input[14].At("time"), 2.0, 1.0, j(`{"op":"replace","startSeq":9,"endSeq":9}`), sf.Arr(9)},
			[]sf.Value{19.0, input[15].At("time"), 2.0, 1.0, j(`{"op":"replace","startSeq":17,"endSeq":17}`), sf.Arr(17)},
		})
		users := []sf.Value{}
		for _, e := range filterEvents(target.Events, ofType("user/message")) {
			users = append(users, e.At("data"))
		}
		expectEqual(t, users, []sf.Value{srMessage("a"), srMessage("b"), srMessage("c")})
		kept, want := []sf.Value{}, []sf.Value{}
		for _, e := range filterEvents(target.Events, notType("system/message")) {
			kept = append(kept, []sf.Value{e.At("type"), e.At("time")})
		}
		for _, e := range input {
			want = append(want, []sf.Value{e.At("type"), e.At("time")})
		}
		expectEqual(t, kept, want)
		for _, e := range filterEvents(target.Events, ofType("request/header")) {
			expectEqual(t, e.At("data"), sf.NewObject("reason", "initial", "header", sf.NewObject("config", j(structuralConfig))))
		}
		if n := len(filterEvents(target.Events, ofType("request/header"))); n != 5 {
			t.Fatal(n)
		}
		expectRoundTrip(t, target)
		if jsonOf(input) != before {
			t.Fatal("input mutated")
		}
	})

	t.Run("keeps generated identities stable across reads but distinct across Session IDs and source anchors", func(t *testing.T) {
		input := srDense(srOpening(1, 1), []sf.Event{srRequest("alpha"), srRequest("beta"), srRequest("alpha")})
		ids := func(header *sf.Object, events []sf.Event) []sf.Value {
			target, err := srMigrate(events, header, sf.UnknownCount)
			expectNoError(t, err)
			out := []sf.Value{}
			for _, e := range systemsOf(target) {
				out = append(out, systemID(e))
			}
			return out
		}
		first := ids(nil, input)
		unique := map[string]bool{}
		for _, id := range first {
			unique[id.(string)] = true
		}
		if len(unique) != 4 {
			t.Fatal(len(unique))
		}
		expectEqual(t, ids(nil, input), first)
		for _, id := range ids(o(structuralHeader).With("id", "another-session"), input) {
			if unique[id.(string)] {
				t.Fatal("id reused across sessions")
			}
		}
		shifted := make([]sf.Event, len(input))
		for i, e := range input {
			shifted[i] = e.With("time", num(e.At("time"))+1000)
		}
		expectEqual(t, ids(nil, shifted), first)
	})

	for _, c := range srCarriers {
		t.Run("refuses generated head IDs in later "+c.name+" message carriers", func(t *testing.T) {
			prefixParts := concat(srOpening(1, 1), []sf.Event{srUser("human"), srRequest("prompt")})
			if c.name == "tool" {
				prefixParts = concat(prefixParts, startedToolCall())
			}
			prefix := srDense(prefixParts)
			head, err := srMigrate(prefix, nil, sf.UnknownCount)
			expectNoError(t, err)
			id := systemID(systemsOf(head)[0]).(string)
			ordinary := c.carry(srMessage("ordinary"))
			control, err := srMigrate(srDense(prefix, []sf.Event{ordinary}, srClosing(1, 1)), nil, sf.UnknownCount)
			expectNoError(t, err)
			want := ordinary.At("data")
			if c.name == "title" {
				want = data(ordinary).With("messageSeqs", sf.Arr(3))
			}
			expectEqual(t, control.Events[len(control.Events)-3].At("data"), want)
			expectRoundTrip(t, control)
			input := srDense(prefix, []sf.Event{c.carry(srMessage(id))}, srClosing(1, 1))
			before := jsonOf(input)
			_, err = srMigrate(input, nil, sf.UnknownCount)
			expectUnsupported(t, err)
			expectError(t, err, `source message id collides`)
			if jsonOf(input) != before {
				t.Fatal("input mutated")
			}
		})
	}
}

func TestStructuralInheritedOwnershipAndReferenceRegressions(t *testing.T) {
	seeded := o(structuralHeader).With("isSeeded", true, "parentSession", "parent")
	for _, cut := range []sf.OptionalCount{sf.UnknownCount, sf.Count(13)} {
		name := "undefined"
		if cut.Known {
			name = "13"
		}
		t.Run("maps the last inherited marker independently of later local prompt insertions (source cut "+name+")", func(t *testing.T) {
			input := srDense(srTurn(1, "grandparent"), []sf.Event{srRow("session/end-seed", j(`{"inherited":true}`))},
				srTurn(2, "parent"), []sf.Event{srRow("session/end-seed", j(`{"inherited":true}`))},
				srTurn(3, "local"), []sf.Event{srRow("session/end-seed", j(`{}`))})
			target, err := srMigrate(input, seeded, cut)
			expectNoError(t, err)
			if target.InheritedEventCount != 16 {
				t.Fatal(target.InheritedEventCount)
			}
			expectEqual(t, eventsValue(filterEvents(target.Events, ofType("session/end-seed"))), []sf.Value{
				input[6].With("seq", 8), input[13].With("seq", 16), input[20].With("seq", 24),
			})
			got := []sf.Value{}
			for _, e := range systemsOf(target) {
				got = append(got, num(e.At("seq")) < float64(target.InheritedEventCount))
			}
			expectEqual(t, got, []sf.Value{true, true, true, false})
			expectEqual(t, srRequestMessages(t, target.Events), []sf.Value{
				[]sf.Value{srVisible("system", "grandparent"), srVisible("user", "user-1")},
				[]sf.Value{srVisible("system", "parent"), srVisible("user", "user-1"), srVisible("user", "user-2")},
				[]sf.Value{srVisible("system", "local"), srVisible("user", "user-1"), srVisible("user", "user-2"), srVisible("user", "user-3")},
			})
			expectRoundTrip(t, target)
		})
	}

	t.Run("keeps a zero-length inherited prefix when the first step and all generated systems are local", func(t *testing.T) {
		input := srDense([]sf.Event{srRow("session/end-seed", j(`{"inherited":true}`))}, srTurn(1, "local"))
		target, err := srMigrate(input, seeded, sf.Count(0))
		expectNoError(t, err)
		if target.InheritedEventCount != 0 {
			t.Fatal(target.InheritedEventCount)
		}
		expectEqual(t, target.Events[0], input[0])
		seqs := []sf.Value{}
		for _, e := range systemsOf(target) {
			seqs = append(seqs, e.At("seq"))
		}
		expectEqual(t, seqs, sf.Arr(3, 5))
		expectRoundTrip(t, target)
	})

	t.Run("remaps references on both sides of a prompt insertion without reinterpreting same-Session captures or framed title input", func(t *testing.T) {
		capture := sf.NewObject("sessionId", "structural-regressions", "label", "same-session", "capturedThroughSeq", 2, "capturedFormatVersion", 2, "compacted", false, "originalMessages", 1, "retainedMessages", 1, "omittedMessages", 0, "omittedBytes", 0, "truncated", false, "inputIndex", 0)
		recalled := srMessage("capture").With("source", sf.NewObject("kind", "session-reference", "form", "recall", "version", 1, "references", []sf.Value{capture}))
		titleInput := srMessage("title-input").With("source", j(`{"kind":"plugin","plugin":"dsh-session-title-llm"}`), "content", []sf.Value{sf.NewObject("type", "text", "text", "Generate the session title from this JSON array of human messages:\n[{\"seq\":2,\"text\":\"a\"},{\"seq\":4,\"text\":\"b\"}]")})
		input := srDense(srOpening(1, 1), []sf.Event{srUser("a"), srRequest("prompt"), srUser("b"),
			srRow("user/message", recalled, "surfaceOp", "append", "sourceEventSeqs", sf.Arr(2, 4)),
			srRow("command/run", j(`{"commandId":"command","name":"recall","source":{"kind":"user"}}`)),
			srRow("command/done", j(`{"commandId":"command","kind":"success","sourceEventSeq":5}`)),
			srRow("session/title", j(`{"title":"title","messageSeqs":[2,4],"source":{"kind":"fallback"}}`)),
			srRow("session/title-llm-request", sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(2, 4), "route", j(structuralConfig), "system", "title prompt", "messages", []sf.Value{titleInput}, "maxTokens", 20)),
		})
		target, err := srMigrate(input, nil, sf.UnknownCount)
		expectNoError(t, err)
		expectEqual(t, target.Events[7], input[5].With("seq", 7, "sourceEventSeqs", sf.Arr(3, 6)))
		expectEqual(t, target.Events[7].At("data"), recalled)
		expectEqual(t, target.Events[9].At("data"), j(`{"commandId":"command","kind":"success","sourceEventSeq":7}`))
		expectEqual(t, target.Events[10].At("data"), j(`{"title":"title","messageSeqs":[3,6],"source":{"kind":"fallback"}}`))
		expectEqual(t, target.Events[11].At("data"), sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(3, 6), "route", j(structuralConfig), "system", "title prompt", "messages", []sf.Value{titleInput}, "maxTokens", 20))
		expectRoundTrip(t, target)
	})
}

func TestNestedSourceAuditRegressions(t *testing.T) {
	for _, c := range srCarriers {
		if c.name == "assistant" || c.name == "tool" {
			continue
		}
		t.Run("refuses unknown content in "+c.name+" messages even when the event is ignorable", func(t *testing.T) {
			carried := c.carry(srMessage("future").With("content", j(`[{"type":"future-block","sourceEventSeq":2}]`))).With("ignorable", true)
			_, err := srMigrate(srDense(srOpening(1, 1), []sf.Event{srUser("human"), carried}), nil, sf.UnknownCount)
			expectError(t, err, `cannot safely transform unclassified message content`)
		})
	}

	t.Run("audits nested tool-result content instead of preserving unknown blocks as opaque tool JSON", func(t *testing.T) {
		result := func(content string) sf.Event {
			return srRow("tool/result", j(`{"turn":1,"step":1,"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"call"},"content":[{"type":"tool-result","toolCallId":"call","content":`+content+`}]}}`), "surfaceOp", "append", "ignorable", true)
		}
		prefix := concat(srOpening(1, 1), []sf.Event{srRequest("prompt")}, startedToolCall())
		ordinary := result(`[{"type":"text","text":"file contents"}]`)
		control, err := srMigrate(srDense(prefix, []sf.Event{ordinary}, srClosing(1, 1)), nil, sf.UnknownCount)
		expectNoError(t, err)
		expectEqual(t, control.Events[len(control.Events)-3].At("data"), ordinary.At("data"))
		expectRoundTrip(t, control)
		_, err = srMigrate(srDense(prefix, []sf.Event{result(`[{"type":"future-block","sourceEventSeq":2}]`)}, srClosing(1, 1)), nil, sf.UnknownCount)
		expectError(t, err, `cannot safely transform unclassified message content`)
	})
}
