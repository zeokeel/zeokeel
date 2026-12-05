// Port of DSH packages/session/session-format-v3-to-v4/tests/retired-content.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	retiredHeader  = o(`{"version":4,"id":"retired-content","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	retiredWrapper = o(`{"type":"tool-result","toolCallId":"retired-call","content":[{"type":"text","text":"saved result"}]}`)
	retiredContent = sf.Arr(retiredWrapper)
	retiredUser    = sf.NewObject("id", "user", "role", "user", "source", o(`{"kind":"user"}`), "content", retiredContent)
)

func retiredPhysical(version int) *sf.Object {
	return physicalHeader(retiredHeader.With("version", version))
}

func retiredMessage(role string) *sf.Object {
	var source *sf.Object
	switch role {
	case "assistant":
		source = o(`{"kind":"model","provider":"test","model":"test"}`)
	case "tool":
		source = o(`{"kind":"tool","callId":"call"}`)
	default:
		source = sf.NewObject("kind", role+"-prompt")
	}
	message := sf.NewObject("id", role, "role", role, "content", retiredContent, "source", source)
	if role == "tool" {
		message.Set("toolCallId", "call")
	}
	return message
}

func retiredRow(typ string, data sf.Value) sf.Event {
	return sf.NewObject("type", typ, "data", data, "seq", 0, "time", 1)
}

func TestRetiredToolResultContentAdmission(t *testing.T) {
	type retiredCase struct {
		name, typ string
		data      *sf.Object
		error     string
	}
	cases := []retiredCase{{name: "user message", typ: "user/message", data: retiredUser}}
	for _, role := range []string{"system", "developer", "assistant"} {
		c := retiredCase{name: role + " message", typ: role + "/message", data: sf.NewObject("turn", 1, "step", 1, "message", retiredMessage(role))}
		if role == "system" {
			c.error = `rejects retired tool-result`
		}
		cases = append(cases, c)
	}
	cases = append(cases,
		retiredCase{name: "native tool message", typ: "tool/result", data: sf.NewObject("turn", 1, "step", 1, "message", retiredMessage("tool"))},
		retiredCase{name: "queued input", typ: "agent/inbox/spliced", data: sf.NewObject("target", "next-turn", "start", 0, "inserted", sf.Arr(retiredUser))},
		retiredCase{name: "title request", typ: "session/title-llm-request", data: sf.NewObject("messages", sf.Arr(retiredUser))},
		retiredCase{name: "compaction summary", typ: "compaction/summary", data: sf.NewObject("summary", retiredContent)},
		retiredCase{name: "compaction raw output", typ: "compaction/summary", data: sf.NewObject("summary", sf.Arr(), "rawOutput", retiredContent)},
		retiredCase{name: "PTC result", typ: "tool/ptc-dispatch", data: sf.NewObject("content", retiredContent)},
		retiredCase{name: "team message", typ: "team/message/queued", data: sf.NewObject("message", retiredUser)},
	)
	for _, typ := range []string{"assistant/message", "assistant/attempt"} {
		for _, kind := range []string{"block-start", "block-end"} {
			chunk := sf.NewObject("type", kind, "index", 0, "block", retiredWrapper)
			if kind == "block-start" {
				chunk = sf.NewObject("type", kind, "index", 0, "blockType", "tool-result")
			}
			cases = append(cases, retiredCase{name: typ + " stream " + kind, typ: typ, data: sf.NewObject(
				"turn", 1, "step", 1, "message", retiredMessage("assistant").With("content", sf.Arr()),
				"stream", sf.Arr(sf.NewObject("type", "chunk", "elapsedMs", 0, "chunk", chunk)),
			)})
		}
	}
	for _, c := range cases {
		t.Run("refuses "+c.name+" in native encoding, restoration and recoverable suffixes", func(t *testing.T) {
			pattern := c.error
			if pattern == "" {
				pattern = `released tool-result wrapper`
			}
			event := retiredRow(c.typ, c.data)
			before := rt(event)
			_, err := v4.ReleasedV4SessionFormatCodec.EncodeEvent(event)
			expectError(t, err, pattern)
			_, err = v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: retiredHeader, Events: []sf.Event{event}}, set(c.typ))
			expectError(t, err, pattern)
			for _, recovery := range []sf.Recovery{sf.RecoveryStrict, sf.RecoveryRecoverable} {
				decoder := must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(retiredPhysical(4), recovery))
				collector := &sf.EventCollector{}
				if recovery == sf.RecoveryRecoverable {
					expectNoError(t, decoder.DecodeRow(nil, collector))
				}
				expectError(t, decoder.DecodeRow(event, collector), pattern)
			}
			expectEqual(t, event, before)
		})
	}

	t.Run("refuses a V3 user wrapper at the V4 target while leaving the released reader and source intact", func(t *testing.T) {
		event := retiredRow("user/message", retiredUser).With("surfaceOp", "append")
		before := rt(event)
		physical := retiredPhysical(3)
		historical := must(restoreRows(historicalSessionFormatCatalog, physical, strictCurrent, event))
		expectEqual(t, eventsValue(historical.Events), sf.Arr(event))
		_, err := restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), physical, strictCurrent, event)
		expectError(t, err, `released tool-result wrapper`)
		expectEqual(t, event, before)
	})

	t.Run("interprets ignorable developer content only for a reader that knows the event, or for encoding", func(t *testing.T) {
		event := retiredRow("developer/message", sf.NewObject("turn", 1, "step", 1, "message", retiredMessage("developer"))).With("ignorable", true)
		collector := &sf.EventCollector{}
		decoder := must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(retiredPhysical(4), sf.RecoveryStrict))
		expectNoError(t, decoder.DecodeRow(event, collector))
		expectEqual(t, eventsValue(collector.Values), sf.Arr(event))
		expectNoError(t, v4.AssertV4RowAdmission(event, set()))
		expectError(t, v4.AssertV4RowAdmission(event, set("developer/message")), `released tool-result wrapper`)
		_, err := v4.ReleasedV4SessionFormatCodec.EncodeEvent(event)
		expectError(t, err, `released tool-result wrapper`)
		artifact := &sf.Artifact{Header: retiredHeader, Events: []sf.Event{event}}
		if must(v4.RestoreReleasedV4Artifact(artifact, set())) != artifact {
			t.Fatal("expected the same artifact")
		}
	})

	t.Run("keeps tool arguments, replay state, schemas, nested metadata, and unknown ignorable payloads opaque", func(t *testing.T) {
		rows := []sf.Event{
			retiredRow("user/message", retiredUser.With("content", sf.Arr(sf.NewObject("type", "text", "text", "text", "metadata", retiredWrapper)), "replayState", sf.NewObject("content", retiredContent))),
			retiredRow("tool/call", sf.NewObject("arguments", sf.Stringify(retiredWrapper), "metadata", sf.NewObject("content", retiredContent))),
			retiredRow("tool/ptc-dispatch", sf.NewObject("content", j(`[{"type":"text","text":"result"}]`), "arguments", retiredWrapper)),
			retiredRow("request/header", sf.NewObject("header", sf.NewObject("config", o(`{"provider":"test","model":"test"}`), "tools", sf.Arr(sf.NewObject(
				"name", "example", "description", "", "parameters", sf.NewObject("type", "object", "examples", sf.Arr(retiredWrapper)),
			))))),
			retiredRow("future/opaque", sf.NewObject("content", retiredContent, "message", retiredUser,
				"stream", sf.Arr(sf.NewObject("type", "chunk", "chunk", sf.NewObject("type", "block-end", "block", retiredWrapper))))).With("ignorable", true),
		}
		for _, event := range rows {
			before := rt(event)
			encoded := must(v4.ReleasedV4SessionFormatCodec.EncodeEvent(event))
			collector := &sf.EventCollector{}
			decoder := must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(retiredPhysical(4), sf.RecoveryStrict))
			expectNoError(t, decoder.DecodeRow(encoded, collector))
			expectEqual(t, eventsValue(collector.Values), sf.Arr(before))
			expectEqual(t, event, before)
		}
		opaque := rows[len(rows)-1]
		migrated := must(restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), retiredPhysical(3), strictCurrent, opaque))
		expectEqual(t, eventsValue(migrated.Events), sf.Arr(opaque.With("type", "plugin:future/opaque")))
	})
}
