// Port of DSH packages/session/session-format-v3-to-v4/tests/tool-role.spec.ts.
//
// The current-writer-order case inlines the key order of
// @deepseek-ai/dsh-llm createToolResultMessage (role, source, toolCallId,
// content, isError, then createMessage's id) because dsh-llm has no Go port.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var toolRoleHeader = o(`{"version":4,"id":"tool-role","createdAt":1,"isSeeded":false,"delegationDepth":0}`)

func trEvent(seq int, typ string, data sf.Value) sf.Event {
	return sf.NewObject("type", typ, "seq", seq, "time", seq+1, "data", data)
}

// wrapperMessage is a released V3 canonical user-role wrapper tool/result message.
func wrapperMessage(callID, text string) *sf.Object {
	return sf.NewObject("id", "tool-result-"+callID, "role", "user", "source", sf.NewObject("kind", "tool", "callId", callID),
		"content", sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", callID, "isError", false, "content", sf.Arr(sf.NewObject("type", "text", "text", text)))))
}

// firstClassMessage is a native V4 first-class tool-role message.
func firstClassMessage(callID, text string, isError sf.Value) *sf.Object {
	return sf.NewObject("id", "tool-result-"+callID, "role", "tool", "source", sf.NewObject("kind", "tool", "callId", callID),
		"toolCallId", callID, "content", sf.Arr(sf.NewObject("type", "text", "text", text)), "isError", isError)
}

func trData(message sf.Value) *sf.Object {
	return sf.NewObject("turn", 1, "step", 1, "message", message)
}

func liftedMessage(t *testing.T, row sf.Event) *sf.Object {
	t.Helper()
	return must(v4.LiftToolResult(row)).At("data").(*sf.Object).At("message").(*sf.Object)
}

func TestV4ToolRoleViewAndLift(t *testing.T) {
	for _, isError := range []bool{false, true} {
		t.Run("serializes lifted result fields in current writer order with isError="+sf.Stringify(isError), func(t *testing.T) {
			content := j(`[{"type":"text","text":"result"}]`)
			current := sf.NewObject("role", "tool", "source", o(`{"kind":"tool","callId":"call-1"}`), "toolCallId", "call-1",
				"content", content, "isError", isError, "id", "tool-result-call-1")
			row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content",
				sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", "call-1", "content", content, "isError", isError)))))
			if got := sf.Stringify(liftedMessage(t, row)); got != sf.Stringify(current) {
				t.Fatalf("got %s\nwant %s", got, sf.Stringify(current))
			}
		})
	}

	for _, isError := range []sf.Value{sf.Undefined, false, true} {
		t.Run("preserves outer fields without activating their target names with isError="+jsLabel(isError), func(t *testing.T) {
			metadata := o(`{"__proto__":{"saved":"prototype"},"constructor":{"saved":"constructor"},"extension":{"saved":true}}`)
			content := j(`[{"type":"text","text":"result"}]`)
			message := metadata.Clone()
			wrapperMessage("call-1", "result").Range(func(k string, v sf.Value) bool { message.Set(k, v); return true })
			message.Set("toolCallId", "call-1")
			if !sf.IsUndefined(isError) {
				message.Set("isError", isError)
			}
			message.Set("content", sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", "call-1", "content", content, "isError", isError)))
			row := trEvent(0, "tool/result", trData(message)).With("surfaceOp", "append")
			before := rt(row)
			lifted := must(v4.LiftToolResult(row))
			target := lifted.At("data").(*sf.Object).At("message").(*sf.Object)
			expected := sf.NewObject("id", message.At("id"), "role", "tool", "source", message.At("source"), "toolCallId", "call-1", "content", content)
			if !sf.IsUndefined(isError) {
				expected.Set("isError", isError)
				expected.Set("plugin:message:isError", isError)
			}
			expected.Set("plugin:message:toolCallId", "call-1")
			expected.Set("plugin:message:__proto__", metadata.At("__proto__"))
			expected.Set("plugin:message:constructor", metadata.At("constructor"))
			expected.Set("plugin:message:extension", metadata.At("extension"))
			expectEqual(t, target, expected)
			if !target.Has("plugin:message:__proto__") || !target.Has("plugin:message:constructor") {
				t.Fatal("prefixed keys must be own keys")
			}
			expectEqual(t, row, before)
			expectEqual(t, rt(must(v4.ReleasedV4SessionFormatCodec.EncodeEvent(lifted))), lifted)
		})
	}

	for _, c := range []struct {
		field          string
		value, isError sf.Value
	}{
		{"toolCallId", "other-call", false},
		{"isError", true, false},
		{"isError", true, sf.Undefined},
		{"isError", "false", false},
	} {
		t.Run("keeps outer "+c.field+" data separate from the interpreted result", func(t *testing.T) {
			row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With(c.field, c.value,
				"content", sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", "call-1", "content", sf.Arr(), "isError", c.isError)))))
			before := rt(row)
			target := liftedMessage(t, row)
			expectEqual(t, target.At("plugin:message:"+c.field), c.value)
			if target.At("toolCallId") != "call-1" {
				t.Fatal("toolCallId changed")
			}
			if sf.IsUndefined(c.isError) != sf.IsUndefined(target.At("isError")) || (!sf.IsUndefined(c.isError) && !sf.StrictEqual(target.At("isError"), c.isError)) {
				t.Fatalf("isError %v", target.At("isError"))
			}
			expectEqual(t, row, before)
		})
	}

	t.Run("preserves an outer flag without adding an absent result flag", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("isError", false, "content", j(`[{"type":"tool-result","toolCallId":"call-1","content":[]}]`))))
		expectMatch(t, must(v4.LiftToolResult(row)).At("data"), j(`{"message":{"role":"tool","plugin:message:isError":false}}`))
		if liftedMessage(t, row).Has("isError") {
			t.Fatal("isError must stay absent")
		}
	})

	for _, field := range []string{"extension", "__proto__", "constructor"} {
		t.Run("preserves result-owned "+field+" without adding a core field", func(t *testing.T) {
			wrapper := sf.NewObject("type", "tool-result", "toolCallId", "call-1", "content", sf.Arr(), field, o(`{"saved":true}`))
			row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content", sf.Arr(wrapper))))
			before := rt(row)
			target := liftedMessage(t, row)
			expectJSON(t, target.At("plugin:result:"+field), `{"saved":true}`)
			if !target.Has("plugin:result:" + field) {
				t.Fatal("expected an own key")
			}
			expectEqual(t, row, before)
		})
	}

	t.Run("keeps repeated owner names and already-prefixed field names distinct", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("note", "outer", "plugin:result:note", "outer prefixed",
			"content", j(`[{"type":"tool-result","toolCallId":"call-1","content":[],"note":"inner","plugin:message:note":"inner prefixed"}]`))))
		expectMatch(t, must(v4.LiftToolResult(row)).At("data"), j(`{"message":{
			"plugin:message:note":"outer","plugin:message:plugin:result:note":"outer prefixed",
			"plugin:result:note":"inner","plugin:result:plugin:message:note":"inner prefixed"}}`))
	})

	t.Run("lifts a released wrapper into the native tool-role message", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result"))).With("surfaceOp", "append")
		expectEqual(t, must(v4.LiftToolResult(row)).At("data"), trData(firstClassMessage("call-1", "result", false)))
	})

	t.Run("omits isError when a released wrapper did not persist the flag", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content",
			j(`[{"type":"tool-result","toolCallId":"call-1","content":[{"type":"text","text":"result"}]}]`))))
		expectMatch(t, must(v4.LiftToolResult(row)).At("data"), j(`{"message":{"role":"tool","content":[{"type":"text","text":"result"}]}}`))
		if liftedMessage(t, row).Has("isError") {
			t.Fatal("isError must stay absent")
		}
	})

	t.Run("rejects a released wrapper with a non-boolean isError flag", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content", j(`[{"type":"tool-result","toolCallId":"call-1","isError":"yes","content":[]}]`))))
		_, err := v4.LiftToolResult(row)
		expectError(t, err, `tool-result isError must be boolean`)
	})

	t.Run("passes non-tool rows through the wrapper conversion", func(t *testing.T) {
		row := trEvent(0, "user/message", o(`{"content":[],"source":{"kind":"user"},"role":"user","id":"u"}`))
		if must(v4.LiftToolResult(row)) != row {
			t.Fatal("expected identity")
		}
	})

	t.Run("preserves isError and repair identity across the lift", func(t *testing.T) {
		repair := trEvent(0, "tool/result", o(`{"turn":1,"step":1,"message":{"id":"interrupted-tool-result-call-1-0","role":"user","source":{"kind":"tool","callId":"call-1"},
			"content":[{"type":"tool-result","toolCallId":"call-1","isError":true,"content":[{"type":"text","text":"The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed."}]}]},
			"error":{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}}`))
		lifted := must(v4.LiftToolResult(repair)).At("data").(*sf.Object)
		expectMatch(t, lifted.At("message"), j(`{"role":"tool","toolCallId":"call-1","isError":true,"id":"interrupted-tool-result-call-1-0"}`))
		expectJSON(t, lifted.At("error"), `{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`)
	})

	t.Run("refuses nested released results without discarding their identity or error status", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content", j(`[{"type":"tool-result","toolCallId":"call-1","isError":false,
			"content":[{"type":"tool-result","toolCallId":"nested-call","isError":true,"content":[{"type":"text","text":"hidden"}]}]}]`))))
		before := rt(row)
		_, err := v4.LiftToolResult(row)
		if !sf.IsUnsupportedMigration(err) {
			t.Fatalf("expected an unsupported migration error, got %v", err)
		}
		expectErrorText(t, err, "unsupported by this converter")
		expectEqual(t, row, before)
	})

	t.Run("rejects a released wrapper with extra top-level content blocks", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content", j(`[
			{"type":"tool-result","toolCallId":"call-1","isError":false,"content":[{"type":"text","text":"result"}]},
			{"type":"text","text":"extra"}]`))))
		_, err := v4.LiftToolResult(row)
		expectError(t, err, `exactly one tool-result wrapper`)
	})
}

func jsLabel(v sf.Value) string {
	if sf.IsUndefined(v) {
		return "undefined"
	}
	return sf.Stringify(v)
}

func TestReleasedV4CodecWithNativeToolRoleRows(t *testing.T) {
	codec := v4.ReleasedV4SessionFormatCodec
	physical := physicalHeader(toolRoleHeader)

	t.Run("encodes and decodes a first-class tool result unchanged", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(firstClassMessage("call-1", "result", false))).With("surfaceOp", "append")
		expectEqual(t, must(codec.EncodeEvent(row)), row)
		collector := &sf.EventCollector{}
		expectNoError(t, must(codec.CreateDecoder(physical, sf.RecoveryStrict)).DecodeRow(row, collector))
		expectEqual(t, eventsValue(collector.Values), sf.Arr(row))
	})

	t.Run("rejects a released-wrapper row in the current V4 decoder", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result"))).With("surfaceOp", "append")
		expectError(t, must(codec.CreateDecoder(physical, sf.RecoveryStrict)).DecodeRow(row, &sf.EventCollector{}), `requires a tool-role message`)
	})

	t.Run("keeps native semantic failures hard even in recoverable mode", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(firstClassMessage("call-1", "result", "yes"))).With("surfaceOp", "append")
		expectError(t, must(codec.CreateDecoder(physical, sf.RecoveryRecoverable)).DecodeRow(row, &sf.EventCollector{}), `isError must be boolean`)
	})

	t.Run("refuses a native row whose error metadata lacks the message isError flag", func(t *testing.T) {
		bad := trEvent(0, "tool/result", trData(firstClassMessage("call-1", "result", false)).With("error", o(`{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`)))
		_, err := codec.EncodeEvent(bad)
		expectError(t, err, `error metadata for a non-error tool result`)
	})

	t.Run("restores a first-class artifact through the released V3 relationship rules", func(t *testing.T) {
		artifact := &sf.Artifact{Header: toolRoleHeader, Events: []sf.Event{
			trEvent(0, "turn/start", o(`{"turn":1}`)),
			trEvent(1, "step/start", o(`{"turn":1,"step":1}`)),
			o(`{"type":"assistant/message","seq":2,"time":3,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"id":"a-1","role":"assistant",
				"content":[{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}},"stream":[]}}`),
			o(`{"type":"tool/call","seq":3,"time":4,"data":{"turn":1,"step":1,"callId":"call-1","name":"bash","arguments":"{}"}}`),
			sf.NewObject("type", "tool/result", "seq", 4, "time", 5, "surfaceOp", "append", "data", trData(firstClassMessage("call-1", "result", false))),
			trEvent(5, "step/end", o(`{"turn":1,"step":1}`)),
			trEvent(6, "turn/end", o(`{"turn":1,"reason":{"kind":"completed"}}`)),
		}}
		if must(v4.RestoreReleasedV4Artifact(artifact, knownOf(artifact.Events))) != artifact {
			t.Fatal("expected the same artifact")
		}
		expectMatch(t, artifact.Events[4], j(`{"data":{"message":{"role":"tool","toolCallId":"call-1"}}}`))
	})
}

func TestV3ToV4EdgeLiftsReleasedToolResults(t *testing.T) {
	source := toolRoleHeader.With("version", 3)

	t.Run("lifts a released wrapper tool result into the native message", func(t *testing.T) {
		target := must(v4.SessionFormatV3ToV4.MigrateHeader(source))
		stage := must(v4.CreateSessionFormatV3ToV4([]sf.Value{}).CreateStage(sf.MigrationStageInput{
			SourceHeader: source, TargetHeader: target, SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded",
		}))
		collector := &sf.EventCollector{}
		input := []sf.Event{
			trEvent(0, "turn/start", o(`{"turn":1}`)),
			trEvent(1, "step/start", o(`{"turn":1,"step":1}`)),
			sf.NewObject("type", "tool/result", "seq", 2, "time", 3, "surfaceOp", "append", "data", trData(wrapperMessage("call-1", "result"))),
		}
		for seq, row := range input {
			expectNoError(t, stage.TransformEvent(row.With("seq", seq), collector))
		}
		must(stage.Finish(collector))
		expectEqual(t, collector.Values[2].At("data"), trData(firstClassMessage("call-1", "result", false)))
	})

	t.Run("keeps non-tool rows intact and expands runs through the same transform", func(t *testing.T) {
		row := trEvent(0, "turn/start", o(`{"turn":1}`))
		stage := must(v4.CreateSessionFormatV3ToV4([]sf.Value{}).CreateStage(sf.MigrationStageInput{
			SourceHeader: source, TargetHeader: toolRoleHeader, SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded",
		}))
		emitted := &collectingContext{}
		expectNoError(t, stage.TransformRun(testRun{[]sf.Event{row}}, emitted))
		expectEqual(t, eventsValue(emitted.events), sf.Arr(row.With("seq", 0)))
	})
}

func TestNativeToolResultValidation(t *testing.T) {
	native := func(overrides string) sf.Event {
		message := firstClassMessage("call-1", "result", false)
		if overrides != "" {
			o(overrides).Range(func(k string, v sf.Value) bool { message.Set(k, v); return true })
		}
		return trEvent(0, "tool/result", trData(message))
	}
	raw := func(data sf.Value) sf.Event {
		return sf.NewObject("type", "tool/result", "seq", 0, "time", 1, "data", data)
	}
	check := v4.AssertV4ToolResultMessage

	t.Run("accepts a native message and ignores rows of other event types", func(t *testing.T) {
		expectNoError(t, check(native("")))
		expectNoError(t, check(trEvent(0, "user/message", o(`{"role":"user","content":[]}`))))
	})

	t.Run("refuses data and messages that are not objects", func(t *testing.T) {
		expectError(t, check(raw("nope")), `data must be an object`)
		expectError(t, check(raw(o(`{"message":"nope"}`))), `message must be an object`)
	})

	t.Run("refuses ids that are not non-empty strings", func(t *testing.T) {
		expectError(t, check(native(`{"id":""}`)), `string id`)
		expectError(t, check(native(`{"id":7}`)), `string id`)
	})

	t.Run("refuses a message that is not the tool role", func(t *testing.T) {
		expectError(t, check(native(`{"role":"user"}`)), `tool-role message`)
	})

	t.Run("refuses a tool call id that does not match the tool source", func(t *testing.T) {
		for _, overrides := range []string{`{"toolCallId":"other"}`, `{"toolCallId":""}`, `{"source":{"kind":"tool","callId":"other"}}`, `{"source":"nope"}`} {
			expectError(t, check(native(overrides)), `matching its tool source`)
		}
	})

	t.Run("refuses a source that is not the tool source", func(t *testing.T) {
		expectError(t, check(native(`{"source":{"kind":"model","callId":"call-1"}}`)), `requires a tool source`)
	})

	t.Run("refuses content that is not an array", func(t *testing.T) {
		expectError(t, check(native(`{"content":"nope"}`)), `array content`)
	})

	t.Run("refuses an isError flag that is not boolean", func(t *testing.T) {
		expectError(t, check(native(`{"isError":"yes"}`)), `isError must be boolean`)
	})

	t.Run("round trips a native message without an isError flag", func(t *testing.T) {
		row := trEvent(0, "tool/result", trData(firstClassMessage("call-1", "result", sf.Undefined))).With("surfaceOp", "append")
		if must(v4.LiftToolResult(row)) != row {
			t.Fatal("expected identity")
		}
	})

	t.Run("refuses a released wrapper without its wrapper block", func(t *testing.T) {
		_, err := v4.LiftToolResult(trEvent(0, "tool/result", trData(o(`{"id":"x","role":"user","source":{"kind":"tool","callId":"call-1"},"content":[]}`))))
		expectError(t, err, `exactly one tool-result wrapper`)
	})

	t.Run("refuses wrapper rows with invalid source or content fields", func(t *testing.T) {
		_, err := v4.LiftToolResult(trEvent(0, "tool/result", trData(o(`{"id":"x","role":"user","source":"nope","content":[]}`))))
		expectError(t, err, `exactly one tool-result wrapper`)
		_, err = v4.LiftToolResult(trEvent(0, "tool/result", trData(o(`{"id":"x","role":"user","source":{"kind":"tool","callId":"call-1"},"content":"nope"}`))))
		expectError(t, err, `exactly one tool-result wrapper`)
		_, err = v4.LiftToolResult(trEvent(0, "tool/result", trData(wrapperMessage("call-1", "result").With("content", j(`[{"type":"tool-result","toolCallId":"call-1","content":"nope"}]`)))))
		expectError(t, err, `tool-result content must be an array`)
	})

	t.Run("refuses a native message that still contains a released wrapper", func(t *testing.T) {
		expectError(t, check(native(`{"content":[{"type":"tool-result","toolCallId":"call-1","content":[]}]}`)), `must not contain a released tool-result wrapper`)
	})
}
