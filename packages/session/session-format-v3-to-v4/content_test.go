// Port of DSH packages/session/session-format-v3-to-v4/tests/content.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	contentImage     = o(`{"type":"image","attachment":{"attachmentId":"image","mediaType":"image/png","bytes":1,"width":1,"height":1}}`)
	contentWrapper   = sf.NewObject("type", "future", "content", sf.Arr(sf.NewObject("type", "tool-result", "toolCallId", "opaque", "content", sf.Arr(contentImage))))
	contentConverted = contentWrapper.With("type", "plugin:future")
	contentUser      = sf.NewObject("id", "user", "role", "user", "source", o(`{"kind":"user"}`), "content", sf.Arr(contentWrapper))
)

func contentEvent(typ string, data sf.Value) sf.Event {
	return sf.NewObject("type", typ, "seq", 0, "time", 1, "data", data)
}

func contentMigrate(row sf.Event) (sf.Event, error) {
	sourceHeader := o(`{"version":3,"id":"content","createdAt":0,"isSeeded":false,"delegationDepth":0}`)
	stage, err := v4.CreateSessionFormatV3ToV4([]sf.Value{}).CreateStage(sf.MigrationStageInput{
		SourceHeader: sourceHeader, TargetHeader: sourceHeader.With("version", 4), SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded",
	})
	if err != nil {
		return nil, err
	}
	collector := &sf.EventCollector{}
	if err := stage.TransformEvent(row, collector); err != nil {
		return nil, err
	}
	if _, err := stage.Finish(collector); err != nil {
		return nil, err
	}
	return collector.Values[0], nil
}

func nativeHeader() *sf.Object {
	return o(`{"type":"session","version":4,"id":"native","createdAt":0,"isSeeded":false,"delegationDepth":0}`)
}

func TestV3ContentConversion(t *testing.T) {
	image, wrapper, convertedBlock, user := contentImage, contentWrapper, contentConverted, contentUser

	t.Run("preserves own extension keys without changing opaque values or source content", func(t *testing.T) {
		old := o(`{"type":"vendor","metadata":{"tag":"old"},"__proto__":{"saved":true},"constructor":{"saved":false}}`)
		actual, _, err := v4.MigrateV3Content(sf.Arr(old, image), "sample")
		expectNoError(t, err)
		expectEqual(t, actual, sf.Arr(old.With("type", "plugin:vendor"), image))
		if !actual[0].(*sf.Object).Has("__proto__") {
			t.Fatal("__proto__ must remain an own key")
		}
		// Object.getPrototypeOf has no Go counterpart: *sf.Object has no prototype chain.
		if actual[1] != image || old.At("type") != "vendor" {
			t.Fatal("unchanged leaves must be shared and the source untouched")
		}
	})

	for _, typ := range []string{"message", "extension", "tool-addition", "tool-removal", "", "future", "plugin:future"} {
		t.Run("keeps the unknown V3 tag "+sf.Stringify(typ)+" opaque", func(t *testing.T) {
			block := sf.NewObject("type", typ, "content", sf.Arr(wrapper), "message", sf.NewObject("role", "tool", "content", sf.Arr(wrapper)), "data", wrapper)
			actual, _, err := v4.MigrateV3Content(sf.Arr(block), "sample")
			expectNoError(t, err)
			expectEqual(t, actual, sf.Arr(block.With("type", "plugin:"+typ)))
		})
	}

	t.Run("shares unchanged leaves and ignores JSON that is not a declared content slot", func(t *testing.T) {
		content := sf.Arr(sf.NewObject("type", "text", "text", "saved", "metadata", wrapper),
			sf.NewObject("type", "tool-call", "id", "call", "name", "echo", "arguments", sf.Stringify(wrapper)), image)
		if _, changed, err := v4.MigrateV3Content(content, "sample"); err != nil || changed {
			t.Fatalf("expected the same content (changed %v, err %v)", changed, err)
		}
		row := contentEvent("user/message", user.With("content", content, "replayState", wrapper, "schema", sf.NewObject("examples", sf.Arr(wrapper))))
		for _, r := range []sf.Event{row, contentEvent("future", sf.NewObject("content", sf.Arr(wrapper))), contentEvent("future", nil)} {
			if must(v4.MigrateV3EventContent(r)) != r {
				t.Fatalf("expected identity for %s", sf.Stringify(r))
			}
		}
	})

	userConverted := user.With("content", sf.Arr(convertedBlock))
	for _, c := range []struct {
		typ            string
		data, expected sf.Value
	}{
		{"user/message", user, userConverted},
		{"system/message", sf.NewObject("message", user), sf.NewObject("message", userConverted)},
		{"assistant/message", sf.NewObject("message", user), sf.NewObject("message", userConverted)},
		{"agent/inbox/spliced", sf.NewObject("inserted", sf.Arr(user)), sf.NewObject("inserted", sf.Arr(userConverted))},
		{"session/title-llm-request", sf.NewObject("messages", sf.Arr(user)), sf.NewObject("messages", sf.Arr(userConverted))},
		{"compaction/summary", sf.NewObject("summary", sf.Arr(wrapper), "rawOutput", sf.Arr(wrapper)), sf.NewObject("summary", sf.Arr(convertedBlock), "rawOutput", sf.Arr(convertedBlock))},
		{"compaction/summary", j(`{"summary":[]}`), j(`{"summary":[]}`)},
		{"tool/ptc-dispatch", sf.NewObject("content", sf.Arr(wrapper)), sf.NewObject("content", sf.Arr(convertedBlock))},
		{"team/message/queued", sf.NewObject("message", user), sf.NewObject("message", userConverted)},
		{"team/message/queued", sf.NewObject("message", user.With("content", sf.Arr())), sf.NewObject("message", user.With("content", sf.Arr()))},
		{"team/message/queued", j(`{"message":null}`), j(`{"message":null}`)},
	} {
		t.Run("converts declared "+c.typ+" content without changing envelope coordinates", func(t *testing.T) {
			row := contentEvent(c.typ, c.data).With("seq", 3, "sourceEventSeqs", j(`[0,2]`), "surfaceOp", o(`{"op":"replace","startSeq":0,"endSeq":2}`),
				"extra", sf.NewObject("content", sf.Arr(wrapper)))
			before := rt(row)
			expectEqual(t, must(v4.MigrateV3EventContent(row)), row.With("data", c.expected))
			expectEqual(t, row, before)
		})
	}

	for _, typ := range []string{"assistant/message", "assistant/attempt"} {
		t.Run("converts raw "+typ+" start/end blocks and preserves start-owned fields", func(t *testing.T) {
			chunk := func(value sf.Value) *sf.Object { return sf.NewObject("type", "chunk", "chunk", value, "time", 7) }
			stream := sf.Arr(
				chunk(sf.NewObject("type", "block-start", "index", 0, "blockType", "future", "extensionName", "old", "metadata", o(`{"old":true}`), "custom", wrapper)),
				chunk(sf.NewObject("type", "block-end", "index", 0, "block", wrapper)),
				chunk(o(`{"type":"block-start","index":1,"blockType":"message"}`)),
				chunk(sf.NewObject("type", "block-end", "index", 1, "block", sf.NewObject("type", "message", "content", sf.Arr(wrapper)))),
				chunk(o(`{"type":"block-start","index":2,"blockType":"text"}`)),
				chunk(o(`{"type":"block-start","index":3,"blockType":"text","metadata":{"original":true}}`)),
				chunk(o(`{"type":"block-end","index":2,"block":{"type":"text","text":"after"}}`)),
				chunk(o(`{"type":"text-delta","index":2,"text":"after"}`)),
				chunk(nil), nil, sf.NewObject("type", "annotation", "data", wrapper),
			)
			message := user.With("content", sf.Arr())
			actual := must(v4.MigrateV3EventContent(contentEvent(typ, sf.NewObject("message", message, "stream", stream))))
			expected := append(sf.Arr(
				chunk(sf.NewObject("type", "block-start", "index", 0, "blockType", "plugin:future", "extensionName", "old", "metadata", o(`{"old":true}`), "custom", wrapper)),
				chunk(sf.NewObject("type", "block-end", "index", 0, "block", convertedBlock)),
				chunk(o(`{"type":"block-start","index":1,"blockType":"plugin:message"}`)),
				chunk(sf.NewObject("type", "block-end", "index", 1, "block", sf.NewObject("type", "plugin:message", "content", sf.Arr(wrapper)))),
				stream[4], stream[5],
			), stream[6:]...)
			expectEqual(t, actual.At("data"), sf.NewObject("message", message, "stream", expected))
			unchanged := contentEvent(typ, sf.NewObject("message", message, "stream", stream[6:]))
			if must(v4.MigrateV3EventContent(unchanged)) != unchanged {
				t.Fatal("expected identity")
			}
		})
	}

	t.Run("preserves V3 request-tool metadata keys and values", func(t *testing.T) {
		parameters := sf.NewObject("type", "object", "properties", sf.NewObject(), "examples", sf.Arr(wrapper), "deferLoading", true)
		tool := sf.NewObject("name", "echo", "description", "Echo", "parameters", parameters)
		o(`{"vendor":{"saved":true},"plugin:vendor":{"saved":false},"plugin:deferLoading":false,"__proto__":{"saved":"prototype"},"constructor":{"saved":"constructor"}}`).
			Range(func(k string, v sf.Value) bool { tool.Set(k, v); return true })
		row := contentEvent("request/header", sf.NewObject("reason", "initial", "header", sf.NewObject("config", o(`{"provider":"mock","model":"mock"}`), "tools", sf.Arr(tool))))
		before := rt(row)
		converted := must(contentMigrate(row))
		if converted != row {
			t.Fatal("expected identity")
		}
		expectEqual(t, converted, before)
		_, err := v4.ReleasedV4SessionFormatCodec.EncodeEvent(converted)
		expectNoError(t, err)
		if !tool.Has("__proto__") || parameters.At("deferLoading") != true || tool.At("plugin:deferLoading") != false {
			t.Fatal("tool metadata changed")
		}
	})

	for _, deferLoading := range []sf.Value{true, false, nil, "custom"} {
		t.Run("refuses an unsupported V3 top-level deferLoading value "+sf.Stringify(deferLoading)+" without altering the source", func(t *testing.T) {
			tool := sf.NewObject("name", "echo", "description", "Echo", "parameters", sf.NewObject(), "deferLoading", deferLoading)
			row := contentEvent("request/header", sf.NewObject("reason", "initial", "header", sf.NewObject(
				"config", o(`{"provider":"mock","model":"mock"}`),
				"tools", sf.Arr(o(`{"name":"first","description":"First","parameters":{}}`), tool),
			)))
			before := rt(row)
			_, err := contentMigrate(row)
			expectError(t, err, `request/header at seq 0.*tools\[1\].*deferLoading`)
			expectEqual(t, row, before)
		})
	}

	t.Run("preserves stream-start extra keys while converting its unknown block type", func(t *testing.T) {
		extra := o(`{"deferLoading":true,"plugin:deferLoading":false,"metadata":{"saved":1},"plugin:metadata":{"saved":2},"__proto__":{"saved":3}}`)
		start := sf.NewObject("type", "block-start", "index", 7, "blockType", "plugin:text")
		extra.Range(func(k string, v sf.Value) bool { start.Set(k, v); return true })
		stream := must(v4.MigrateV3EventContent(contentEvent("assistant/attempt", sf.NewObject("stream", sf.Arr(sf.NewObject("type", "chunk", "chunk", start))))))
		expectEqual(t, stream.At("data"), sf.NewObject("stream", sf.Arr(sf.NewObject("type", "chunk", "chunk", start.With("blockType", "plugin:plugin:text")))))
		if extra.At("deferLoading") != true || !extra.Has("__proto__") {
			t.Fatal("source changed")
		}
	})

	t.Run("retains native V4 deferred-loading declaration validation", func(t *testing.T) {
		tool := o(`{"name":"echo","description":"Echo","parameters":{},"deferLoading":true}`)
		header := sf.NewObject("config", o(`{"provider":"mock","model":"mock"}`), "tools", sf.Arr(tool))
		row := contentEvent("request/header", sf.NewObject("header", header))
		physical := must(v4.ReleasedV4SessionFormatCodec.EncodeEvent(row))
		collector := &sf.EventCollector{}
		expectNoError(t, must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(nativeHeader(), sf.RecoveryStrict)).DecodeRow(physical, collector))
		expectEqual(t, eventsValue(collector.Values), sf.Arr(row))
		_, err := v4.ReleasedV4SessionFormatCodec.EncodeEvent(contentEvent("request/header", sf.NewObject("header", header.With("tools", sf.Arr(tool.With("deferLoading", false))))))
		expectError(t, err, `deferLoading must be true`)
	})

	t.Run("shares V3 request tools with no extension fields and leaves malformed tools decoder-owned", func(t *testing.T) {
		for _, header := range []sf.Value{nil, j(`{}`), j(`{"tools":null}`), j(`{"tools":[{"name":"echo","description":"Echo","parameters":{}},null]}`)} {
			row := contentEvent("request/header", sf.NewObject("header", header))
			if must(v4.MigrateV3EventContent(row)) != row {
				t.Fatal("expected identity")
			}
		}
	})

	t.Run("leaves missing message sources for native admission to reject", func(t *testing.T) {
		row := contentEvent("user/message", o(`{"id":"missing-source","role":"user","content":[]}`))
		converted := must(contentMigrate(row))
		if converted != row {
			t.Fatal("expected identity")
		}
		expectError(t, v4.AssertV4MessageSources(converted), `producer-owned source kind`)
	})

	t.Run("rejects non-array content at the durable conversion boundary", func(t *testing.T) {
		_, _, err := v4.MigrateV3Content(sf.NewObject(), "sample")
		expectError(t, err, `content must be an array`)
	})

	for _, block := range []sf.Value{nil, j(`{}`), j(`{"type":4}`)} {
		t.Run("rejects type-invalid content "+sf.Stringify(block), func(t *testing.T) {
			_, _, err := v4.MigrateV3Content(sf.Arr(block), "sample")
			expectError(t, err, `string type tags`)
		})
	}

	t.Run("rejects a stream start without a string blockType", func(t *testing.T) {
		_, err := v4.MigrateV3EventContent(contentEvent("assistant/attempt", j(`{"stream":[{"type":"chunk","chunk":{"type":"block-start","index":0}}]}`)))
		expectError(t, err, `blockType must be a string`)
	})
}

func TestNativeV4OpaqueContent(t *testing.T) {
	for _, role := range []string{"system", "user"} {
		t.Run("round trips "+role+" extension content", func(t *testing.T) {
			kind := "user"
			if role == "system" {
				kind = "system-prompt"
			}
			message := contentUser.With("role", role, "source", sf.NewObject("kind", kind),
				"content", sf.Arr(contentConverted, sf.NewObject("type", "plugin:future", "content", sf.Arr(contentWrapper))))
			var data sf.Value = message
			if role != "user" {
				data = sf.NewObject("turn", 1, "step", 1, "message", message)
			}
			row := contentEvent(role+"/message", data)
			physical := must(v4.ReleasedV4SessionFormatCodec.EncodeEvent(row))
			collector := &sf.EventCollector{}
			expectNoError(t, must(v4.ReleasedV4SessionFormatCodec.CreateDecoder(nativeHeader(), sf.RecoveryStrict)).DecodeRow(physical, collector))
			expectEqual(t, eventsValue(collector.Values), sf.Arr(row))
		})
	}
}

func TestUnknownV3EventIdentities(t *testing.T) {
	for _, typ := range []string{"developer/message", "plugin:developer/message", "future", loneSurrogate} {
		t.Run("namespaces "+sf.Stringify(typ)+" while retaining opaque data and envelope fields", func(t *testing.T) {
			row := contentEvent(typ, sf.NewObject("message", contentUser, "content", sf.Arr(contentWrapper))).
				With("ignorable", true, "sourceEventSeqs", j(`[0]`), "surfaceOp", "append", "extra", o(`{"saved":true}`))
			expected := row.With("type", "plugin:"+typ)
			actual := must(contentMigrate(row))
			expectEqual(t, actual, expected)
			if actual.At("data") != row.At("data") {
				t.Fatal("expected shared data")
			}
			if sf.EventType(v4.NamespaceV3OpaqueEvent(expected)) == sf.EventType(expected) {
				t.Fatal("expected a further namespace")
			}
		})
	}

	t.Run("leaves incomplete delivery payloads for generation validation", func(t *testing.T) {
		for _, data := range []sf.Value{nil, j(`{}`), j(`{"sessionFormatVersion":"4"}`)} {
			row := contentEvent("session-log-deepseek/delivery-accepted", data)
			if v4.NamespaceV3OpaqueEvent(row) != row {
				t.Fatal("expected identity")
			}
		}
	})

	t.Run("leaves required unknown event identities for the migration stage to reject", func(t *testing.T) {
		unknown := contentEvent("future", sf.NewObject())
		known := contentEvent("turn/start", o(`{"turn":1}`))
		if v4.NamespaceV3OpaqueEvent(unknown) != unknown || v4.NamespaceV3OpaqueEvent(known) != known {
			t.Fatal("expected identity")
		}
	})
}
