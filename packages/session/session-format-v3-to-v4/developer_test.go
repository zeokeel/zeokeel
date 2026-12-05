// Port of DSH packages/session/session-format-v3-to-v4/tests/developer.spec.ts.
//
// Developer messages and deferred schemas survive native V4 persistence.

package sessionformatv3tov4_test

import (
	"math"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	developerHeader    = o(`{"version":4,"id":"developer","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	developerMessage   = o(`{"id":"developer-1","role":"developer","source":{"kind":"tool-registry"},"content":[{"type":"tool-addition","toolName":"search"},{"type":"tool-removal","toolName":"old"}]}`)
	developerRow       = sf.NewObject("type", "developer/message", "seq", 3, "time", 4, "surfaceOp", "append", "data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "message", developerMessage))
	developerRequest   = o(`{"type":"request/header","seq":2,"time":3,"data":{"reason":"initial","header":{"config":{"provider":"test","model":"test"},"tools":[{"name":"search","description":"Search","parameters":{},"deferLoading":true}]}}}`)
	developerTestModel = o(`{"provider":"test","model":"test"}`)
)

func developerEvents() []sf.Event {
	return []sf.Event{
		o(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		o(`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
		developerRequest, developerRow,
		o(`{"type":"step/end","seq":4,"time":5,"data":{"turn":1,"step":1}}`),
		o(`{"type":"turn/end","seq":5,"time":6,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	}
}

func knownOf(evs []sf.Event) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		out[sf.EventType(e)] = true
	}
	return out
}

func shift(evs []sf.Event, by int) []sf.Event {
	out := make([]sf.Event, len(evs))
	for i, e := range evs {
		out[i] = e.With("seq", sf.EventSeq(e)+by)
	}
	return out
}

func concat(parts ...[]sf.Event) []sf.Event {
	var out []sf.Event
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func developerRoundTrip(t *testing.T, input []sf.Event) []sf.Event {
	t.Helper()
	codec := v4.ReleasedV4SessionFormatCodec
	decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(developerHeader, 0)), sf.RecoveryStrict))
	output := &sf.EventCollector{}
	for _, event := range input {
		expectNoError(t, decoder.DecodeRow(must(codec.EncodeEvent(event)), output))
	}
	must(decoder.Finish(output))
	return output.Values
}

func developerRestore(input []sf.Event, known map[string]bool) (*sf.Artifact, error) {
	return v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: developerHeader, Events: input}, known)
}

func requestWithTools(tools sf.Value) sf.Event {
	header := sf.NewObject("config", developerTestModel)
	if !sf.IsUndefined(tools) {
		header.Set("tools", tools)
	}
	return developerRequest.With("data", sf.NewObject("reason", "initial", "header", header))
}

func TestV4DeveloperMessages(t *testing.T) {
	codec := v4.ReleasedV4SessionFormatCodec
	message, developer, request := developerMessage, developerRow, developerRequest

	expectRestoreSame := func(t *testing.T, input []sf.Event, known map[string]bool) {
		t.Helper()
		artifact := &sf.Artifact{Header: developerHeader, Events: input}
		if must(v4.RestoreReleasedV4Artifact(artifact, known)) != artifact {
			t.Fatal("expected the same artifact")
		}
	}
	encodeErr := func(row sf.Event) error { _, err := codec.EncodeEvent(row); return err }

	t.Run("round trips native messages and deferred schemas without rewriting native payloads", func(t *testing.T) {
		input := developerEvents()
		expectEqual(t, eventsValue(developerRoundTrip(t, input)), eventsValue(input))
		expectRestoreSame(t, input, knownOf(input))
	})

	t.Run("preserves additional JSON fields in developer data, messages, sources, and blocks", func(t *testing.T) {
		input := developerEvents()
		input[3] = developer.With("data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "metadata", o(`{"future":true}`), "message", message.With(
			"metadata", j(`["retained"]`), "source", o(`{"kind":"tool-registry","future":1}`), "content", j(`[
				{"type":"tool-addition","toolName":"search","future":true},
				{"type":"tool-removal","toolName":"old","future":true}]`),
		)))
		input[2] = requestWithTools(j(`[{"name":"search","description":"Search","parameters":{},"deferLoading":true,"future":{"retained":true}}]`))
		expectEqual(t, eventsValue(developerRoundTrip(t, input)), eventsValue(input))
		expectRestoreSame(t, input, knownOf(input))
	})

	for i, toolName := range []sf.Value{sf.Undefined, nil, "", 1} {
		t.Run("rejects a malformed addition name "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			block := sf.NewObject("type", "tool-addition", "toolName", toolName)
			row := developer.With("data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "message", message.With("content", sf.Arr(block))))
			expectErrorText(t, encodeErr(row), "nonempty toolName")
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "nonempty toolName")
		})
	}

	t.Run("refuses an inline definition even when a header and name are present", func(t *testing.T) {
		row := developer.With("data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "message", message.With("content",
			j(`[{"type":"tool-addition","toolName":"search","tool":{"name":"search","description":"Duplicate","parameters":{}}}]`))))
		expectErrorText(t, encodeErr(row), "omit inline tool definitions")
		expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "omit inline tool definitions")
	})

	for i, headerSeq := range []sf.Value{sf.Undefined, nil, -1, math.Copysign(0, -1), 1.5, "2"} {
		t.Run("rejects an absent or invalid addition header sequence "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			row := developer.With("data", sf.NewObject("turn", 1, "step", 1, "message", message, "headerSeq", headerSeq))
			expectErrorText(t, encodeErr(row), "headerSeq")
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "headerSeq")
		})
	}

	t.Run("requires removal-only messages to omit the header sequence", func(t *testing.T) {
		row := developer.With("data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "message", message.With("content", j(`[{"type":"tool-removal","toolName":"search"}]`))))
		expectErrorText(t, encodeErr(row), "omit headerSeq")
	})

	for _, headerSeq := range []int{0, 3, 50} {
		t.Run("refuses a non-header or non-earlier schema reference "+sf.FormatNumber(float64(headerSeq)), func(t *testing.T) {
			input := developerEvents()
			input[3] = developer.With("data", sf.NewObject("turn", 1, "step", 1, "headerSeq", headerSeq, "message", message))
			_, err := developerRestore(input, knownOf(input))
			expectError(t, err, `headerSeq.*earlier`)
		})
	}

	for i, tools := range []sf.Value{sf.Undefined, j(`[null]`), j(`[{"name":"different","description":"","parameters":{}}]`),
		j(`[{"name":"search","description":"First","parameters":{}},{"name":"search","description":"Second","parameters":{}}]`)} {
		t.Run("refuses missing or ambiguous names in the referenced header "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			input := developerEvents()
			input[2] = requestWithTools(tools)
			_, err := developerRestore(input, knownOf(input))
			expectErrorText(t, err, "exactly one tool")
		})
	}

	for i, tool := range []string{`{"name":"search"}`, `{"name":"search","description":null,"parameters":{}}`,
		`{"name":"search","description":"","parameters":[]}`, `{"name":"search","description":"","parameters":null}`} {
		t.Run("refuses an incomplete referenced definition "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			input := developerEvents()
			input[2] = requestWithTools(sf.Arr(j(tool)))
			_, err := developerRestore(input, knownOf(input))
			expectErrorText(t, err, "complete tool definition")
		})
	}

	for i, data := range []sf.Value{nil, request.At("data")} {
		t.Run("does not interpret an unknown ignorable header referenced by a known developer event "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			input := developerEvents()
			input[2] = request.With("ignorable", true, "data", data)
			known := knownOf(input)
			delete(known, "request/header")
			_, err := developerRestore(input, known)
			expectErrorText(t, err, "known request/header")
			input[3] = developer.With("ignorable", true, "data", o(`{"opaque":true,"headerSeq":{"future":true}}`), "surfaceOp", o(`{"future":true}`))
			delete(known, "developer/message")
			expectRestoreSame(t, input, known)
		})
	}

	t.Run("keeps historical schema references when compaction shadows their developer nodes", func(t *testing.T) {
		input := concat(developerEvents()[:4],
			[]sf.Event{o(`{"type":"compaction/prune","seq":4,"time":5,"data":{"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3],"shadowedTokenCount":0}}`)},
			shift(developerEvents()[4:], 1))
		expectRestoreSame(t, input, knownOf(input))
		expectEqual(t, input[2], request)
	})

	for _, data := range []sf.Value{nil, j(`[]`), "invalid"} {
		t.Run("refuses non-object developer data "+sf.Stringify(data)+" before recovery", func(t *testing.T) {
			row := developer.With("data", data)
			expectErrorText(t, encodeErr(row), "developer/message data must be an object")
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "developer/message data must be an object")
		})
	}

	for i, data := range []string{`{"turn":1,"step":1}`, `{"turn":1,"step":1,"message":null}`} {
		t.Run("rejects malformed developer event fields "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			expectErrorText(t, encodeErr(developer.With("data", j(data))), "requires turn, step, and a developer message")
		})
	}

	t.Run("leaves malformed legacy stream chunks to canonical decoding", func(t *testing.T) {
		expectNoError(t, v4.AssertV4RowAdmission(j(`{"type":"assistant/attempt","seq":2,"time":3,"data":{"stream":[{"type":"chunk","chunk":null}]}}`), nil))
	})

	for _, typ := range []string{"agent/inbox/spliced", "session/title-llm-request"} {
		t.Run("leaves malformed ordinary arrays in "+typ+" to canonical decoding", func(t *testing.T) {
			key := "messages"
			if typ == "agent/inbox/spliced" {
				key = "inserted"
			}
			expectNoError(t, v4.AssertV4RowAdmission(sf.NewObject("type", typ, "seq", 2, "time", 3, "data", sf.NewObject(key, nil)), nil))
		})
	}

	for _, mixed := range []bool{false, true} {
		t.Run("preserves ordinary tools alongside deferred tools: "+sf.Stringify(mixed), func(t *testing.T) {
			ordinary := o(`{"name":"ordinary","description":"Ordinary","parameters":{}}`)
			tools := sf.Arr(ordinary)
			if mixed {
				tools = sf.Arr(ordinary, ordinary.With("name", "deferred", "deferLoading", true))
			}
			input := developerEvents()
			input[2] = requestWithTools(tools)
			expectEqual(t, eventsValue(developerRoundTrip(t, input)), eventsValue(input))
		})
	}

	t.Run("does not interpret tool entries without deferred markers", func(t *testing.T) {
		expectNoError(t, v4.AssertV4RowAdmission(requestWithTools(j(`[null]`)), nil))
	})

	t.Run("preserves the historical header while replacing a developer surface node", func(t *testing.T) {
		replacement := developer.With("seq", 4, "time", 5, "surfaceOp", o(`{"op":"replace","startSeq":3,"endSeq":3}`), "sourceEventSeqs", j(`[3]`),
			"data", sf.NewObject("turn", 1, "step", 1, "headerSeq", 2, "message", message.With("id", "developer-2")))
		input := concat(developerEvents()[:4], []sf.Event{replacement}, shift(developerEvents()[4:], 1))
		expectEqual(t, eventsValue(developerRoundTrip(t, input)), eventsValue(input))
		restored := must(developerRestore(input, knownOf(input)))
		expectEqual(t, eventsValue(restored.Events), eventsValue(input))
	})

	for _, deferLoading := range []sf.Value{false, nil, "true", 1} {
		t.Run("rejects invalid deferred marker "+sf.Stringify(deferLoading), func(t *testing.T) {
			row := requestWithTools(sf.Arr(sf.NewObject("name", "search", "description", "", "parameters", sf.NewObject(), "deferLoading", deferLoading)))
			expectErrorText(t, encodeErr(row), "deferLoading")
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "deferLoading")
		})
	}

	for i, invalid := range []*sf.Object{
		message.With("role", "user"), message.With("id", ""), message.With("source", o(`{"kind":"plugin"}`)),
		message.With("content", j(`[{"type":"tool-addition","toolName":""}]`)), message.With("content", j(`[{"type":"tool-removal","toolName":""}]`)),
	} {
		t.Run("rejects malformed developer message "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			row := developer.With("data", sf.NewObject("turn", 1, "step", 1, "message", invalid))
			expectAnyError(t, encodeErr(row))
			expectAnyError(t, v4.AssertV4RowAdmission(row, nil))
		})
	}

	t.Run("preserves developer messages inside an inherited prefix", func(t *testing.T) {
		inheritedHeader := developerHeader.With("isSeeded", true, "parentSession", "parent")
		input := developerEvents()
		inherited := concat(input[:4], []sf.Event{o(`{"type":"session/end-seed","seq":4,"time":5,"data":{"inherited":true}}`)}, shift(input[4:], 1))
		decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(inheritedHeader, 4)), sf.RecoveryStrict))
		output := &sf.EventCollector{}
		for _, event := range inherited {
			expectNoError(t, decoder.DecodeRow(must(codec.EncodeEvent(event)), output))
		}
		if must(decoder.Finish(output)) != 4 {
			t.Fatal("expected cut 4")
		}
		expectEqual(t, eventsValue(output.Values), eventsValue(inherited))
		artifact := &sf.Artifact{Header: inheritedHeader, Events: output.Values, InheritedEventCount: 4}
		if must(v4.RestoreReleasedV4Artifact(artifact, knownOf(inherited))) != artifact {
			t.Fatal("expected the same artifact")
		}
	})

	t.Run("refuses developer history when the reader does not know the event type", func(t *testing.T) {
		input := developerEvents()
		known := knownOf(input)
		delete(known, "developer/message")
		_, err := developerRestore(input, known)
		expectErrorText(t, err, "unknown event type")
	})

	t.Run("checks request coordinates and the open step", func(t *testing.T) {
		input := developerEvents()
		input[3] = developer.With("data", developer.At("data").(*sf.Object).With("step", 2))
		_, err := developerRestore(input, knownOf(input))
		expectError(t, err, `open.*step`)
		expectErrorText(t, encodeErr(developer.With("data", sf.NewObject("turn", 0, "step", 1, "message", message))), "positive")
	})

	for _, role := range []string{"user", "system", "assistant", "tool"} {
		t.Run("rejects tool-change blocks in "+role+" messages", func(t *testing.T) {
			for _, typ := range []string{"tool-addition", "tool-removal"} {
				var source *sf.Object
				switch role {
				case "system":
					source = o(`{"kind":"system-prompt"}`)
				case "assistant":
					source = o(`{"kind":"model","provider":"test","model":"test"}`)
				case "tool":
					source = o(`{"kind":"tool","callId":"call"}`)
				default:
					source = o(`{"kind":"user"}`)
				}
				invalid := message.With("role", role, "source", source, "content", sf.Arr(sf.NewObject("type", typ, "toolName", "search")))
				if role == "tool" {
					invalid = invalid.With("toolCallId", "call", "isError", false)
				}
				eventType := role + "/message"
				if role == "tool" {
					eventType = "tool/result"
				}
				var data sf.Value = sf.NewObject("turn", 1, "step", 1, "message", invalid)
				if role == "user" {
					data = invalid
				}
				row := developer.With("type", eventType, "data", data)
				expectErrorText(t, encodeErr(row), "developer role")
				expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "developer role")
				decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(developerHeader, 0)), sf.RecoveryStrict))
				expectErrorText(t, decoder.DecodeRow(row, &sf.EventCollector{}), "developer role")
				input := developerEvents()
				input[3] = row
				_, err := developerRestore(input, knownOf(input))
				expectErrorText(t, err, "developer role")
			}
		})
	}

	for _, typ := range []string{"user/message", "system/message", "assistant/message", "tool/result"} {
		t.Run("rejects developer role inside "+typ+" before payload recovery", func(t *testing.T) {
			var data sf.Value = sf.NewObject("turn", 1, "step", 1, "message", message)
			if typ == "user/message" {
				data = message
			}
			row := developer.With("type", typ, "data", data)
			expectError(t, encodeErr(row), `must occur together|requires a tool-role message`)
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "must occur together")
			decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(developerHeader, 0)), sf.RecoveryStrict))
			expectErrorText(t, decoder.DecodeRow(row, &sf.EventCollector{}), "must occur together")
		})
	}

	for _, typ := range []string{"agent/inbox/spliced", "session/title-llm-request"} {
		t.Run("rejects developer role in "+typ+" message arrays", func(t *testing.T) {
			key := "messages"
			if typ == "agent/inbox/spliced" {
				key = "inserted"
			}
			row := sf.NewObject("type", typ, "seq", 3, "time", 4, "data", sf.NewObject(key, sf.Arr(nil, message)))
			expectErrorText(t, encodeErr(row), "must occur together")
			expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "must occur together")
			decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(developerHeader, 0)), sf.RecoveryStrict))
			expectErrorText(t, decoder.DecodeRow(row, &sf.EventCollector{}), "must occur together")
			input := developerEvents()
			input[3] = row
			_, err := developerRestore(input, knownOf(input))
			expectErrorText(t, err, "must occur together")
		})
	}

	t.Run("retains unknown ignorable developer records without interpreting their payload or surface", func(t *testing.T) {
		input := developerEvents()
		input[3] = developer.With("ignorable", true, "data", o(`{"future":true}`), "surfaceOp", o(`{"future":true}`))
		known := knownOf(input)
		delete(known, "developer/message")
		expectRestoreSame(t, input, known)
	})

	t.Run("still validates known ignorable developer records", func(t *testing.T) {
		input := developerEvents()
		input[3] = developer.With("ignorable", true, "data", sf.NewObject("turn", 1, "step", 2, "headerSeq", 2, "message", message))
		_, err := developerRestore(input, knownOf(input))
		expectError(t, err, `open.*step`)
	})

	for _, typ := range []string{"tool-addition", "tool-removal"} {
		t.Run("rejects "+typ+" outside developer content, including streamed blocks", func(t *testing.T) {
			block := sf.NewObject("type", typ, "toolName", "search")
			user := message.With("role", "user", "content", sf.Arr(block))
			payloads := []*sf.Object{
				sf.NewObject("type", "compaction/summary", "data", sf.NewObject("summary", sf.Arr(block))),
				sf.NewObject("type", "compaction/summary", "data", sf.NewObject("rawOutput", sf.Arr(block))),
				sf.NewObject("type", "assistant/attempt", "data", sf.NewObject("stream", sf.Arr(sf.NewObject("type", "chunk", "chunk", sf.NewObject("type", "block-end", "block", block))))),
				sf.NewObject("type", "assistant/attempt", "data", sf.NewObject("stream", sf.Arr(sf.NewObject("type", "chunk", "chunk", sf.NewObject("type", "block-start", "blockType", typ))))),
				sf.NewObject("type", "agent/inbox/spliced", "data", sf.NewObject("inserted", sf.Arr(user))),
				sf.NewObject("type", "session/title-llm-request", "data", sf.NewObject("messages", sf.Arr(user))),
			}
			for _, payload := range payloads {
				row := sf.NewObject("seq", 2, "time", 3, "type", payload.At("type"), "data", payload.At("data"))
				expectErrorText(t, v4.AssertV4RowAdmission(row, nil), "developer role")
			}
		})
	}
}
