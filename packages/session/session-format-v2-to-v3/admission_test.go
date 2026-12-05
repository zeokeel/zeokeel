// Port of DSH packages/session/session-format-v2-to-v3/tests/admission.spec.ts.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const admissionHeader = `{"version":2,"id":"admission","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const admissionUser = `{"id":"user","role":"user","content":[{"type":"text","text":"input"}],"source":{"kind":"user"}}`
const admissionSystem = `{"turn":1,"step":1,"message":{"id":"user","role":"system","content":[{"type":"text","text":"input"}],"source":{"kind":"plugin","plugin":"context"}}}`

// aev mirrors the spec's event(type, data, extra) with seq 0 and time 1.
func aev(typ string, data sf.Value, extra ...any) sf.Event {
	return sf.NewObject("type", typ, "seq", 0, "time", 1, "data", data).With(extra...)
}

func admissionMigrate(input []sf.Event) (*sf.Artifact, error) {
	return runStage(o(admissionHeader), sf.Count(0), "decoded", denseEvents(input))
}

func admissionOpening() []sf.Event {
	return []sf.Event{aev("turn/start", j(`{"turn":1}`)), aev("step/start", j(`{"turn":1,"step":1}`))}
}

func admissionNative(input []sf.Event) (*sf.Artifact, error) {
	return RestoreReleasedV3Artifact(&sf.Artifact{Header: o(admissionHeader).With("version", 3), InheritedEventCount: 0, Events: denseEvents(input)}, noKnown())
}

func assertEventErr(event sf.Event, version int) (err error) {
	defer catch(&err)
	assertEvent(event, version)
	return nil
}

func remapEventErr(event sf.Event, seq int, mapping []int) (out sf.Event, err error) {
	defer catch(&err)
	return remapEvent(event, seq, mapping), nil
}

func TestDurableV3AdmissionFailures(t *testing.T) {
	user := j(admissionUser)
	for _, bad := range []sf.Event{
		aev("step/start", nil),
		aev("step/start", j(`{"turn":1}`)),
		aev("step/start", j(`{"turn":1,"step":1}`), "ignorable", false),
		aev("user/message", user),
		aev("session/end-seed", j(`{"inherited":false}`)),
	} {
		t.Run("rejects malformed source records before emitting "+sf.Stringify(bad), func(t *testing.T) {
			_, err := admissionMigrate([]sf.Event{bad})
			expectAnyError(t, err)
		})
	}

	t.Run("retains admitted ignorable markers and does not insert another head on later steps", func(t *testing.T) {
		output, err := admissionMigrate(concat(admissionOpening(), []sf.Event{
			aev("feedback/record", j(`{"text":"audit"}`), "ignorable", true),
			aev("step/end", j(`{"turn":1,"step":1}`)),
			aev("step/start", j(`{"turn":1,"step":2}`)),
		}))
		expectNoError(t, err)
		if n := len(filterEvents(output.Events, ofType("system/message"))); n != 1 {
			t.Fatal(n)
		}
		if output.Events[3].At("ignorable") != true {
			t.Fatal("ignorable dropped")
		}
		_, err = RestoreReleasedV3Artifact(output, noKnown())
		expectNoError(t, err)
	})

	t.Run("rejects non-dense source stage input rather than generating ambiguous identities", func(t *testing.T) {
		header := o(admissionHeader)
		stage, err := SessionFormatV2ToV3.CreateStage(sf.MigrationStageInput{SourceHeader: header, TargetHeader: header.With("version", 3), SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded"})
		expectNoError(t, err)
		expectError(t, stage.TransformEvent(admissionOpening()[0].With("seq", 1), &sf.EventCollector{}), `dense`)
	})

	t.Run("checks native metadata versions before applying released header validation", func(t *testing.T) {
		expectError(t, AssertReleasedV3Header(o(admissionHeader)), `format v3 header`)
		got, err := ReleasedV3SessionFormatCodec.DecodeHeader(physical(o(admissionHeader).With("version", 3)))
		expectNoError(t, err)
		expectEqual(t, got, o(admissionHeader).With("version", 3))
	})

	t.Run("retains native source extensions through payload validation without classifying their references", func(t *testing.T) {
		extension := aev("user/message", o(admissionUser).With("source", j(`{"kind":"custom-source","localRef":77}`)), "surfaceOp", "append")
		expectNoError(t, assertEventErr(extension, 3))
		expectError(t, assertEventErr(extension, 2), `unclassified`)
	})

	for _, step := range []float64{0, -1, 1.5} {
		t.Run("rejects invalid system step coordinates "+sf.FormatNumber(step), func(t *testing.T) {
			_, err := ReleasedV3SessionFormatCodec.EncodeEvent(aev("system/message", o(admissionSystem).With("step", step), "surfaceOp", "append"))
			expectAnyError(t, err)
		})
	}

	t.Run("refuses appending system context after a history with no protected head", func(t *testing.T) {
		_, err := admissionNative(concat(admissionOpening(), []sf.Event{aev("user/message", user, "surfaceOp", "append"), aev("system/message", j(admissionSystem), "surfaceOp", "append")}))
		expectError(t, err, `protected first`)
	})

	t.Run("rejects ordinary replacements that consume the protected head", func(t *testing.T) {
		_, err := admissionNative(concat(admissionOpening(), []sf.Event{
			aev("system/message", j(admissionSystem), "surfaceOp", "append"),
			aev("user/message", user, "surfaceOp", j(`{"op":"replace","startSeq":2,"endSeq":2}`), "sourceEventSeqs", sf.Arr(2)),
		}))
		expectError(t, err, `protected`)
	})

	for _, attachment := range []string{
		`{"attachmentId":"","name":"file","bytes":1}`,
		`{"attachmentId":1,"name":"file","bytes":1}`,
		`{"attachmentId":"sha256:abc","name":false,"bytes":1}`,
	} {
		t.Run("rejects malformed audited file metadata "+attachment, func(t *testing.T) {
			_, err := admissionMigrate(concat(admissionOpening(), []sf.Event{
				aev("user/message", o(admissionUser).With("content", j(`[{"type":"file","attachment":`+attachment+`}]`)), "surfaceOp", "append"),
			}))
			expectError(t, err, `file attachment`)
		})
	}
}

func TestFeedbackPayloadAdmission(t *testing.T) {
	item := o(`{"messageId":"assistant","rating":"negative","version":"opaque","createdAt":1,"updatedAt":2,"note":"reason"}`)
	t.Run("preserves negative ratings, notes, and deletions", func(t *testing.T) {
		put := aev("feedback/message-put", sf.NewObject("sessionId", "admission", "item", item))
		deleted := aev("feedback/message-delete", sf.NewObject("sessionId", "admission", "messageId", item.At("messageId")))
		output, err := admissionMigrate([]sf.Event{put, deleted})
		expectNoError(t, err)
		expectEqual(t, []sf.Value{output.Events[0].At("data"), output.Events[1].At("data")}, []sf.Value{put.At("data"), deleted.At("data")})
	})
	for _, bad := range []sf.Event{
		aev("feedback/message-delete", j(`{"sessionId":1,"messageId":"id"}`)),
		aev("feedback/message-delete", j(`{"sessionId":"session","messageId":1}`)),
		aev("feedback/message-put", sf.NewObject("sessionId", "session", "item", item.With("messageId", false))),
		aev("feedback/message-put", sf.NewObject("sessionId", "session", "item", item.With("version", 0))),
		aev("feedback/message-put", sf.NewObject("sessionId", "session", "item", item.With("rating", "neutral"))),
		aev("feedback/message-put", sf.NewObject("sessionId", "session", "item", item.With("note", 12))),
	} {
		t.Run("rejects malformed feedback "+sf.Stringify(bad), func(t *testing.T) {
			_, err := admissionMigrate([]sf.Event{bad})
			expectError(t, err, `feedback`)
		})
	}
}

func TestToolResultRestoration(t *testing.T) {
	assistant := aev("assistant/message", j(`{"turn":1,"step":1,"stream":[],"message":{"id":"assistant","role":"assistant","source":{"kind":"model","provider":"mock","model":"mock"},"content":[{"type":"tool-call","id":"call","name":"tool","arguments":"{}"}]}}`), "surfaceOp", "append")
	started := aev("tool/call", j(`{"turn":1,"step":1,"callId":"call","name":"tool","arguments":"{}"}`))
	result := o(`{"turn":1,"step":1,"message":{"id":"result","role":"user","source":{"kind":"tool","callId":"call"},"content":[{"type":"tool-result","toolCallId":"call","isError":true,"content":[{"type":"text","text":"result"}]}]}}`)
	for _, errValue := range []sf.Value{sf.Undefined, j(`{"name":"ToolError","code":"TOOL_ERROR"}`)} {
		t.Run("restores started tool results without repair identity projection "+sf.Stringify(errValue), func(t *testing.T) {
			data := result
			if !sf.IsUndefined(errValue) {
				data = result.With("error", errValue)
			}
			output, err := admissionMigrate(concat(admissionOpening(), []sf.Event{assistant, started, aev("tool/result", data, "surfaceOp", "append")}))
			expectNoError(t, err)
			restored, err := RestoreReleasedV3Artifact(output, noKnown())
			expectSame(t, restored, err, output)
		})
	}
	t.Run("rejects untagged repair identities in native restoration instead of projecting arbitrary IDs", func(t *testing.T) {
		repair := aev("tool/result", result.With("error", j(`{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`)), "surfaceOp", "append")
		_, err := admissionNative(concat(admissionOpening(), []sf.Event{assistant, repair}))
		expectError(t, err, `exact TOOL_NOT_STARTED`)
		malformedSource := result.At("message").(*sf.Object).With("source", j(`{"kind":"tool","callId":123}`))
		malformed := aev("tool/result", result.With("message", malformedSource, "error", j(`{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`)), "surfaceOp", "append")
		_, err = admissionNative(concat(admissionOpening(), []sf.Event{assistant, malformed}))
		expectError(t, err, `advertised tool`)
	})
}

func TestCoordinateRemapping(t *testing.T) {
	t.Run("rejects dangling mappings and malformed reference arrays at the mapper boundary", func(t *testing.T) {
		source := aev("command/done", j(`{"sourceEventSeq":1}`)).With("seq", 2)
		_, err := remapEventErr(source, 3, []int{})
		expectError(t, err, `earlier`)
		_, err = remapEventErr(source.With("data", j(`{"sourceEventSeq":2}`)), 3, []int{0, 1, 2})
		expectError(t, err, `earlier`)
		_, err = remapEventErr(source.With("sourceEventSeqs", nil), 3, []int{0, 1})
		expectError(t, err, `array`)
	})

	t.Run("leaves command completions without a source unchanged", func(t *testing.T) {
		output, err := admissionMigrate([]sf.Event{
			aev("command/run", j(`{"commandId":"cmd","name":"test","source":{"kind":"user"}}`)),
			aev("command/done", j(`{"commandId":"cmd","kind":"error","text":"failed"}`)),
		})
		expectNoError(t, err)
		restored, err := RestoreReleasedV3Artifact(output, noKnown())
		expectSame(t, restored, err, output)
	})

	t.Run("remaps a successful compaction summary and preserves its token accounting", func(t *testing.T) {
		summary := aev("compaction/summary", j(`{"compactionId":"compact","summary":[{"type":"text","text":"summary"}],"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2],"shadowedTokenCount":123,"provider":"mock","model":"mock"}`))
		output, err := admissionMigrate(concat(admissionOpening(), []sf.Event{
			aev("user/message", j(admissionUser), "surfaceOp", "append"),
			aev("compaction/start", j(`{"compactionId":"compact","turn":1}`)),
			summary,
			aev("compaction/end", j(`{"compactionId":"compact","turn":1}`)),
		}))
		expectNoError(t, err)
		restored, err := RestoreReleasedV3Artifact(output, noKnown())
		expectSame(t, restored, err, output)
		got := findEvent(output.Events, ofType("compaction/summary"))
		expectEqual(t, got.At("data"), data(summary).With("shadowedRange", j(`{"start":3,"end":3}`), "shadowedSeqs", sf.Arr(3)))
	})
}
