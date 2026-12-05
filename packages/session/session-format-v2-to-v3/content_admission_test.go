// Port of DSH packages/session/session-format-v2-to-v3/tests/content-admission.spec.ts.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const caHeader = `{"version":2,"id":"content-admission","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const caText = `{"type":"text","text":"input"}`
const caFuture = `{"type":"future-content","seq":987,"content":[{"type":"text","text":"opaque"}]}`
const caUser = `{"id":"user","role":"user","source":{"kind":"user"},"content":[` + caText + `]}`
const caModel = `{"kind":"model","provider":"mock","model":"mock"}`
const caDispatch = `{"rootCallId":"root","parentCallId":"root","subCallId":"sub","name":"read","arguments":{}}`

func caEvent(typ string, d sf.Value, surface bool) sf.Event {
	e := sf.NewObject("type", typ, "seq", 0, "time", 1, "data", d)
	if surface {
		e.Set("surfaceOp", "append")
	}
	return e
}

func caOpening() []sf.Event {
	return []sf.Event{caEvent("turn/start", j(`{"turn":1}`), false), caEvent("step/start", j(`{"turn":1,"step":1}`), false), caEvent("user/message", j(caUser), true)}
}

func caClosing() []sf.Event {
	return []sf.Event{caEvent("step/end", j(`{"turn":1,"step":1}`), false), caEvent("turn/end", j(`{"turn":1,"reason":{"kind":"completed"}}`), false)}
}

func caMigrate(rows []sf.Event) (*sf.Artifact, error) {
	return runStage(o(caHeader), sf.Count(0), "decoded", denseEvents(rows))
}

func caNested(content sf.Value) *sf.Object {
	return sf.NewObject("type", "tool-result", "toolCallId", "nested", "content", content)
}

func caAssistant(typ string, stream sf.Value, content ...sf.Value) sf.Event {
	d := sf.NewObject("turn", 1, "step", 1, "stream", stream)
	if typ == "assistant/message" {
		var c sf.Value = []sf.Value{j(caText)}
		if len(content) > 0 {
			c = content[0]
		}
		d.Set("message", sf.NewObject("id", "assistant", "role", "assistant", "source", j(caModel), "content", c))
	}
	return caEvent(typ, d, typ == "assistant/message")
}

type caCarrier struct {
	typ, path string
	seq       int
	rows      func(content sf.Value) []sf.Event
}

var caMessageCarriers = []caCarrier{
	{"user/message", "data.content", 3, func(content sf.Value) []sf.Event {
		return []sf.Event{caEvent("user/message", o(caUser).With("id", "second", "content", content), true)}
	}},
	{"assistant/message", "data.message.content", 3, func(content sf.Value) []sf.Event {
		return []sf.Event{caEvent("assistant/message", sf.NewObject("turn", 1, "step", 1, "stream", []sf.Value{}, "message", sf.NewObject("id", "assistant", "role", "assistant", "source", j(caModel), "content", content)), true)}
	}},
	{"tool/result", "data.message.content[0].content", 5, func(content sf.Value) []sf.Event {
		return []sf.Event{
			caEvent("assistant/message", j(`{"turn":1,"step":1,"stream":[],"message":{"id":"assistant","role":"assistant","source":`+caModel+`,"content":[{"type":"tool-call","id":"call","name":"read","arguments":"{}"}]}}`), true),
			caEvent("tool/call", j(`{"turn":1,"step":1,"callId":"call","name":"read","arguments":"{}"}`), false),
			caEvent("tool/result", sf.NewObject("turn", 1, "step", 1, "message", sf.NewObject("id", "result", "role", "user", "source", j(`{"kind":"tool","callId":"call"}`), "content", []sf.Value{sf.NewObject("type", "tool-result", "toolCallId", "call", "content", content)})), true),
		}
	}},
	{"agent/inbox/spliced", "data.inserted[0].content", 3, func(content sf.Value) []sf.Event {
		return []sf.Event{caEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{o(caUser).With("id", "inbox", "content", content)}), false)}
	}},
	{"session/title-llm-request", "data.messages[0].content", 3, func(content sf.Value) []sf.Event {
		return []sf.Event{caEvent("session/title-llm-request", sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(2), "route", j(`{"provider":"mock","model":"mock"}`), "system", "title", "maxTokens", 987,
			"messages", []sf.Value{o(caUser).With("id", "title", "source", j(`{"kind":"plugin","plugin":"dsh-session-title-llm"}`), "content", content)}), false)}
	}},
}

func caQueued(content sf.Value) []sf.Event {
	return []sf.Event{caEvent("team/message/queued", sf.NewObject("version", 1, "teamId", "team", "message", sf.NewObject("id", "queued", "senderId", "lead", "senderName", "lead", "targetId", "worker", "delivery", "quiet", "content", content)), false)}
}

var caCarriers = func() []caCarrier {
	out := append([]caCarrier{}, caMessageCarriers...)
	out = append(out, caCarrier{"team/message/queued", "data.message.content", 3, caQueued})
	for _, field := range []string{"summary", "rawOutput"} {
		field := field
		out = append(out, caCarrier{"compaction/summary", "data." + field, 4, func(content sf.Value) []sf.Event {
			summary := sf.NewObject("compactionId", "compact", "provider", "mock", "model", "mock", "summary", []sf.Value{j(caText)})
			summary.Set(field, content)
			summary.Set("shadowedRange", j(`{"start":2,"end":2}`))
			summary.Set("shadowedSeqs", sf.Arr(2))
			summary.Set("shadowedTokenCount", 987)
			return []sf.Event{
				caEvent("compaction/start", j(`{"compactionId":"compact","turn":1}`), false),
				caEvent("compaction/summary", summary, false),
				caEvent("compaction/end", j(`{"compactionId":"compact","turn":1}`), false),
			}
		}})
	}
	out = append(out, caCarrier{"tool/code-dispatch", "data.content", 4, func(content sf.Value) []sf.Event {
		return []sf.Event{caEvent("tool/code-dispatch-start", j(caDispatch), false), caEvent("tool/code-dispatch", o(caDispatch).With("content", content, "isError", false), false)}
	}})
	return out
}()

var caAdmitted = []*sf.Object{
	o(caText),
	o(`{"type":"reasoning","text":""}`),
	o(`{"type":"image","attachment":{"attachmentId":"image","mediaType":"image/png","bytes":987,"width":1,"height":2,"name":"","originalDimensions":{"width":3,"height":4}}}`),
	o(`{"type":"file","attachment":{"attachmentId":"file","name":"","bytes":987}}`),
	o(`{"type":"tool-call","id":"opaque-call","name":"read","arguments":"{\"type\":\"future-content\",\"seq\":987}"}`),
	caNested(sf.Arr(j(caText))).With("isError", false),
}

var caMalformed = []struct {
	block string
	kind  string
}{
	{`{"type":"text","text":12}`, "text"},
	{`{"type":"reasoning","text":"ok","extra":true}`, "reasoning"},
	{`{"type":"image","attachment":{}}`, "image"},
	{`{"type":"file","attachment":{"attachmentId":"file","name":"file","bytes":-1}}`, "file"},
	{`{"type":"tool-call","id":"","name":"read","arguments":"{}"}`, "tool-call"},
	{`{"type":"tool-result","toolCallId":"","content":[]}`, "tool-result"},
	{`{"type":"tool-result","toolCallId":"call","content":null}`, "tool-result"},
}

func caCatalog(rows []sf.Event, version int, validation sf.Validation) (*sf.Artifact, error) {
	var physicalHeader *sf.Object
	if version == 3 {
		physicalHeader = physical(o(caHeader).With("version", 3))
	} else {
		physicalHeader = sf.NewObject("type", "session", "version", version, "id", "content-admission", "createdAt", 1, "delegationDepth", 0)
	}
	return restoreRows(v3Catalog, physicalHeader, sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: validation}, denseEvents(rows)...)
}

func admittedValues(filter func(*sf.Object) bool) []sf.Value {
	out := []sf.Value{}
	for _, b := range caAdmitted {
		if filter == nil || filter(b) {
			out = append(out, b)
		}
	}
	return out
}

func expectRestoredSame(t *testing.T, output *sf.Artifact) {
	t.Helper()
	restored, err := RestoreReleasedV3Artifact(output, noKnown())
	expectSame(t, restored, err, output)
}

func TestV2ContentAdmission(t *testing.T) {
	text := j(caText)
	future := j(caFuture)
	t.Run("preserves opaque JSON, serialized arguments, compact runs and non-content counters exactly", func(t *testing.T) {
		opaque := o(caFuture).With("blockType", "future-content", "block", future, "blocks", []sf.Value{future}, "summary", []sf.Value{future}, "message", sf.NewObject("content", []sf.Value{future}))
		replayState := sf.NewObject("response", opaque, "blocks", []sf.Value{opaque, opaque})
		opaqueJSON := sf.Stringify(opaque)
		stream := []sf.Value{
			sf.NewObject("type", "text-chunks", "time0", 1, "index", 0, "dt", sf.Arr(0), "texts", sf.Arr(opaqueJSON, "")),
			sf.NewObject("type", "tool-call-chunks", "time0", 1, "index", 1, "id", "opaque-call", "name", "read", "dt", []sf.Value{}, "args", sf.Arr(opaqueJSON)),
			sf.NewObject("type", "chunk", "time", 1, "chunk", sf.NewObject("type", "finish", "reason", j(`{"kind":"tool-calls"}`), "replayState", replayState)),
		}
		nestedDispatch := o(caDispatch).With("arguments", opaque)
		input := concat(caOpening(), []sf.Event{
			caEvent("tool/code-dispatch-start", nestedDispatch, false),
			caEvent("tool/code-dispatch", nestedDispatch.With("content", []sf.Value{text}, "isError", false), false),
			caEvent("assistant/message", sf.NewObject("turn", 1, "step", 1, "stream", stream, "message", sf.NewObject("id", "assistant", "role", "assistant",
				"source", o(caModel).With("replayState", replayState),
				"content", []sf.Value{sf.NewObject("type", "text", "text", opaqueJSON), sf.NewObject("type", "tool-call", "id", "opaque-call", "name", "read", "arguments", opaqueJSON)})), true),
			caEvent("tool/call", sf.NewObject("turn", 1, "step", 1, "callId", "opaque-call", "name", "read", "arguments", opaqueJSON), false),
			caEvent("tool/result", j(`{"turn":1,"step":1,"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"opaque-call"},"content":[{"type":"tool-result","toolCallId":"opaque-call","content":[`+caText+`]}]}}`), true),
		}, caClosing())
		before := jsonOf(input)
		output, err := caMigrate(input)
		expectNoError(t, err)
		expectRestoredSame(t, output)
		got, want := []sf.Value{}, []sf.Value{}
		for _, row := range filterEvents(output.Events, ofType("tool/ptc-dispatch-start", "tool/ptc-dispatch", "assistant/message")) {
			got = append(got, row.At("data"))
		}
		for _, row := range input[3:6] {
			want = append(want, row.At("data"))
		}
		expectEqual(t, got, want)
		if jsonOf(input) != before {
			t.Fatal("input mutated")
		}
	})

	for _, version := range []int{0, 1} {
		v := sf.FormatNumber(float64(version))
		t.Run("routes historical V"+v+" queued content through V2 admission", func(t *testing.T) {
			output, err := caCatalog(concat(caOpening(), caQueued(sf.Arr(text)), caClosing()), version, sf.ValidationCurrent)
			expectNoError(t, err)
			if output.Header.At("version") != 3.0 {
				t.Fatal(output.Header.At("version"))
			}
			_, err = caCatalog(concat(caOpening(), caQueued([]sf.Value{caNested([]sf.Value{future})}), caClosing()), version, sf.ValidationCurrent)
			expectErrorContains(t, err, "format v2 team/message/queued at seq 3 data.message.content[0].content[0]")
		})

		t.Run("routes historical V"+v+" chunk starts and ends through V2 admission", func(t *testing.T) {
			for _, chunk := range []sf.Value{j(`{"type":"block-start","index":987,"blockType":"text"}`), sf.NewObject("type", "block-end", "index", 987, "block", text)} {
				output, err := caCatalog(concat(caOpening(), []sf.Event{caEvent("assistant/chunk", sf.NewObject("turn", 1, "step", 1, "chunk", chunk), false)}), version, sf.ValidationCurrent)
				expectNoError(t, err)
				if output.Header.At("version") != 3.0 {
					t.Fatal(output.Header.At("version"))
				}
			}
			for _, chunk := range []sf.Value{j(`{"type":"block-start","index":987,"blockType":"future-content"}`), sf.NewObject("type", "block-end", "index", 987, "block", caNested([]sf.Value{future}))} {
				_, err := caCatalog(concat(caOpening(), []sf.Event{caEvent("assistant/chunk", sf.NewObject("turn", 1, "step", 1, "chunk", chunk), false)}), version, sf.ValidationCurrent)
				expectErrorContains(t, err, "format v2 assistant/attempt at seq 3 data.stream[0].chunk")
			}
		})
	}

	for _, validation := range []sf.Validation{sf.ValidationCurrent, sf.ValidationTransformed} {
		t.Run("keeps native V3 extension acceptance in content and raw stream records ("+string(validation)+")", func(t *testing.T) {
			base, err := caMigrate(concat(caOpening(), caClosing()))
			expectNoError(t, err)
			body := base.Events[:len(base.Events)-2]
			extensionRows := concat([]sf.Event{
				caEvent("user/message", o(caUser).With("id", "extension", "content", []sf.Value{future, caNested([]sf.Value{future})}), true),
			}, caQueued(sf.Arr(future)), []sf.Event{
				caAssistant("assistant/message", []sf.Value{sf.NewObject("type", "chunk", "time", 987, "chunk", sf.NewObject("type", "block-end", "index", 987, "block", future))}),
				caAssistant("assistant/attempt", j(`[{"type":"chunk","time":987,"chunk":{"type":"block-start","index":987,"blockType":"future-content"}}]`)),
			})
			output, err := caCatalog(concat(body, extensionRows, caClosing()), 3, validation)
			expectNoError(t, err)
			got, want := []sf.Value{}, []sf.Value{}
			for _, row := range output.Events[len(body) : len(output.Events)-2] {
				got = append(got, row.At("data"))
			}
			for _, row := range extensionRows {
				want = append(want, row.At("data"))
			}
			expectEqual(t, got, want)
		})
	}

	for _, c := range caCarriers {
		if c.typ == "session/title-llm-request" {
			continue
		}
		t.Run("accepts empty "+c.typ+" "+c.path+" arrays", func(t *testing.T) {
			output, err := caMigrate(concat(caOpening(), c.rows([]sf.Value{}), caClosing()))
			expectNoError(t, err)
			expectRestoredSame(t, output)
		})
	}

	for _, c := range caCarriers {
		c := c
		t.Run("accepts valid historical "+c.path+" in "+c.typ, func(t *testing.T) {
			output, err := caMigrate(concat(caOpening(), c.rows(sf.Arr(text)), caClosing()))
			expectNoError(t, err)
			expectRestoredSame(t, output)
		})
		t.Run("preserves valid content without mutating "+c.typ+" "+c.path, func(t *testing.T) {
			// Title request relationships require a single text block; assistant tool advertisements require results.
			var content []sf.Value
			if c.typ == "session/title-llm-request" {
				content = sf.Arr(text)
			} else {
				content = append([]sf.Value{caNested(admittedValues(nil))}, admittedValues(func(b *sf.Object) bool { return b.At("type") != "tool-call" })...)
			}
			input := concat(caOpening(), c.rows(content), caClosing())
			before := jsonOf(input)
			output, err := caMigrate(input)
			expectNoError(t, err)
			expectRestoredSame(t, output)
			if jsonOf(input) != before {
				t.Fatal("input mutated")
			}
			typ := c.typ
			if typ == "tool/code-dispatch" {
				typ = "tool/ptc-dispatch"
			}
			migrated := findEvent(output.Events, func(e sf.Event) bool { return eventType(e) == typ && num(e.At("seq")) == float64(c.seq+1) })
			if migrated == nil {
				t.Fatal("migrated event missing")
			}
			switch c.typ {
			case "compaction/summary":
				expectEqual(t, migrated.At("data"), data(input[c.seq]).With("shadowedRange", j(`{"start":3,"end":3}`), "shadowedSeqs", sf.Arr(3)))
			case "session/title-llm-request":
				expectEqual(t, migrated.At("data"), data(input[c.seq]).With("messageSeqs", sf.Arr(3)))
			default:
				expectEqual(t, migrated.At("data"), input[c.seq].At("data"))
			}
		})
		prefix := "format v2 " + c.typ + " at seq " + sf.FormatNumber(float64(c.seq)) + " "
		for _, m := range caMalformed {
			t.Run("rejects malformed "+m.kind+" in "+c.typ+" "+c.path, func(t *testing.T) {
				input := concat(caOpening(), c.rows([]sf.Value{caNested([]sf.Value{j(m.block)})}), caClosing())
				before := jsonOf(input)
				_, err := caMigrate(input)
				expectErrorContains(t, err, prefix+c.path+"[0].content[0]")
				expectErrorContains(t, err, `kind "`+m.kind+`"`)
				if jsonOf(input) != before {
					t.Fatal("input mutated")
				}
			})
		}
		for _, content := range []sf.Value{nil, false, sf.NewObject(), []sf.Value{nil}, []sf.Value{caNested(nil)}} {
			t.Run("rejects malformed content arrays in "+c.typ+" "+sf.Stringify(content), func(t *testing.T) {
				_, err := caMigrate(concat(caOpening(), c.rows(content), caClosing()))
				expectErrorContains(t, err, prefix+c.path)
			})
		}
		for _, deep := range []bool{false, true} {
			name := "false"
			if deep {
				name = "true"
			}
			t.Run("rejects unknown kind in "+c.typ+" nested="+name, func(t *testing.T) {
				content := []sf.Value{future}
				path := c.path + "[0]"
				if deep {
					content = []sf.Value{text, caNested([]sf.Value{text, caNested([]sf.Value{future})})}
					path = c.path + "[1].content[1].content[0]"
				}
				_, err := caMigrate(concat(caOpening(), c.rows(content), caClosing()))
				expectErrorContains(t, err, prefix+path+`: cannot safely transform unclassified message content kind "future-content"`)
			})
		}
	}

	for _, typ := range []string{"assistant/message", "assistant/attempt"} {
		typ := typ
		prefix := "format v2 " + typ + " at seq 3 "
		for _, m := range caMalformed {
			t.Run("rejects malformed raw block-end "+m.kind+" in "+typ, func(t *testing.T) {
				stream := []sf.Value{sf.NewObject("type", "chunk", "time", 4, "chunk", sf.NewObject("type", "block-end", "index", 987, "block", caNested([]sf.Value{j(m.block)})))}
				_, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, stream)}))
				expectErrorContains(t, err, prefix+"data.stream[0].chunk.block.content[0]")
				expectErrorContains(t, err, `kind "`+m.kind+`"`)
			})
		}
		for _, fields := range []string{`{}`, `{"blockType":null}`, `{"blockType":1}`, `{"blockType":""}`} {
			t.Run("rejects missing or malformed block-start kind in "+typ+" "+fields, func(t *testing.T) {
				chunk := sf.NewObject("type", "block-start", "index", 987).With(objectPairs(o(fields))...)
				stream := []sf.Value{sf.NewObject("type", "chunk", "time", 4, "chunk", chunk)}
				_, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, stream)}))
				expectErrorContains(t, err, prefix+"data.stream[0].chunk.blockType: cannot safely transform unclassified message content kind")
			})
		}
		for _, stream := range []string{`null`, `{}`, `[null]`, `[{"type":"chunk"}]`, `[{"type":"chunk","chunk":[]}]`, `[{"type":"chunk","chunk":{"type":"block-end"}}]`} {
			t.Run("narrows owned durable stream containers in "+typ+" "+stream, func(t *testing.T) {
				_, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, j(stream))}))
				expectErrorContains(t, err, prefix+"data.stream")
			})
		}
		for _, block := range caAdmitted {
			block := block
			t.Run("preserves admitted raw block kind "+block.At("type").(string)+" in "+typ, func(t *testing.T) {
				stream := []sf.Value{
					sf.NewObject("type", "chunk", "time", 4, "chunk", sf.NewObject("type", "block-start", "index", 987, "blockType", block.At("type"))),
					sf.NewObject("type", "chunk", "time", 5, "chunk", sf.NewObject("type", "block-end", "index", 987, "block", block)),
				}
				var settled []sf.Event
				if typ == "assistant/message" && block.At("type") == "tool-call" {
					settled = []sf.Event{
						caEvent("tool/call", j(`{"turn":1,"step":1,"callId":"opaque-call","name":"read","arguments":"{\"type\":\"future-content\",\"seq\":987}"}`), false),
						caEvent("tool/result", j(`{"turn":1,"step":1,"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"opaque-call"},"content":[{"type":"tool-result","toolCallId":"opaque-call","content":[`+caText+`]}]}}`), true),
					}
				}
				input := concat(caOpening(), []sf.Event{caAssistant(typ, stream, []sf.Value{block})}, settled, caClosing())
				before := jsonOf(input)
				output, err := caMigrate(input)
				expectNoError(t, err)
				expectRestoredSame(t, output)
				expectEqual(t, findEvent(output.Events, ofType(typ)).At("data"), input[3].At("data"))
				if jsonOf(input) != before {
					t.Fatal("input mutated")
				}
			})
		}
		t.Run("accepts historical raw block chunks in "+typ, func(t *testing.T) {
			stream := j(`[{"type":"chunk","time":4,"chunk":{"type":"block-start","index":987,"blockType":"text"}},{"type":"chunk","time":5,"chunk":{"type":"block-end","index":987,"block":` + caText + `}}]`)
			output, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, stream)}, caClosing()))
			expectNoError(t, err)
			expectRestoredSame(t, output)
		})
		for _, deep := range []bool{false, true} {
			name := "false"
			if deep {
				name = "true"
			}
			t.Run("rejects raw block-end unknown kind in "+typ+" nested="+name, func(t *testing.T) {
				block := future
				path := "data.stream[0].chunk.block"
				if deep {
					block = caNested([]sf.Value{future})
					path += ".content[0]"
				}
				stream := []sf.Value{sf.NewObject("type", "chunk", "time", 4, "chunk", sf.NewObject("type", "block-end", "index", 987, "block", block))}
				_, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, stream)}, caClosing()))
				expectErrorContains(t, err, prefix+path+`: cannot safely transform unclassified message content kind "future-content"`)
			})
		}
		t.Run("rejects raw block-start unknown kind without an end in "+typ, func(t *testing.T) {
			_, err := caMigrate(concat(caOpening(), []sf.Event{caAssistant(typ, j(`[{"type":"chunk","time":4,"chunk":{"type":"block-start","index":987,"blockType":"future-content"}}]`))}))
			expectErrorContains(t, err, prefix+`data.stream[0].chunk.blockType: cannot safely transform unclassified message content kind "future-content"`)
		})
	}
}
