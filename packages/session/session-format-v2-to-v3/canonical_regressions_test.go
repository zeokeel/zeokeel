// Port of DSH packages/session/session-format-v2-to-v3/tests/canonical-regressions.spec.ts.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const crHeader = `{"version":2,"id":"canonical:code:session","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const crConfig = `{"provider":"mock","model":"mock","stop":[]}`

func crEvent(typ string, seq int, d sf.Value, fields ...any) sf.Event {
	return sf.NewObject("type", typ, "seq", seq, "time", seq-20, "data", d).With(fields...)
}

func crRestore(events []sf.Event, sourceHeader *sf.Object) (*sf.Artifact, error) {
	if sourceHeader == nil {
		sourceHeader = o(crHeader)
	}
	return restoreRows(emptyKnownCatalog, physical(sourceHeader), strictCurrent, events...)
}

func crReopen(t *testing.T, artifact *sf.Artifact) *sf.Artifact {
	t.Helper()
	out, err := reopenV3(emptyKnownCatalog, artifact, strictCurrent)
	expectNoError(t, err)
	return out
}

func crOpening() []sf.Event {
	return []sf.Event{crEvent("turn/start", 0, j(`{"turn":1}`)), crEvent("step/start", 1, j(`{"turn":1,"step":1}`))}
}

var crMessage = o(`{"id":"message:code:1","role":"user","source":{"kind":"plugin","plugin":"tools-code-mode"},"content":[{"type":"text","text":"tools-code-mode tool/code-dispatch code 图片"}]}`)
var crDispatch = o(`{"rootCallId":"root:code:1","parentCallId":"root:code:1","subCallId":"root:code:1:code:2","name":"run_code","arguments":{"code":"return 3","source":{"kind":"plugin","plugin":"tools-code-mode"},"start":4,"end":6}}`)

func crRequest(reason, system string) *sf.Object {
	return sf.NewObject("reason", reason, "header", sf.NewObject("config", j(crConfig), "system", system, "tools", []sf.Value{}, "adapterDefaults", sf.NewObject()))
}

func seededHistory() []sf.Event {
	return []sf.Event{
		crEvent("agent-preset/selected", 0, j(`{"agentPreset":"code"}`)),
		crEvent("turn/start", 1, j(`{"turn":1}`)),
		crEvent("step/start", 2, j(`{"turn":1,"step":1}`)),
		crEvent("request/header", 3, crRequest("initial", "seed prompt")),
		crEvent("user/message", 4, crMessage, "surfaceOp", "append"),
		crEvent("tool/code-dispatch-start", 5, crDispatch),
		crEvent("tool/code-dispatch", 6, crDispatch.With("isError", true, "content", crMessage.At("content"))),
		crEvent("step/end", 7, j(`{"turn":1,"step":1}`)),
		crEvent("turn/end", 8, j(`{"turn":1,"reason":{"kind":"completed"}}`)),
		crEvent("session-log-deepseek/delivery-accepted", 9, j(`{"sessionId":"parent","throughSeq":8,"sessionFormatVersion":2}`)),
		crEvent("session/end-seed", 10, j(`{"inherited":true}`)),
		crEvent("agent-preset/selected", 11, j(`{"agentPreset":"standard"}`)),
		crEvent("agent-preset/selected", 12, j(`{"agentPreset":"code"}`)),
		crEvent("turn/start", 13, j(`{"turn":2}`)),
		crEvent("step/start", 14, j(`{"turn":2,"step":1}`)),
		crEvent("request/header", 15, crRequest("change", "local prompt")),
		crEvent("user/message", 16, crMessage.With("id", "message:code:2"), "surfaceOp", j(`{"op":"replace","start":4,"end":4}`), "sourceEventSeqs", sf.Arr(4, 6)),
		crEvent("step/end", 17, j(`{"turn":2,"step":1}`)),
		crEvent("turn/end", 18, j(`{"turn":2,"reason":{"kind":"completed"}}`)),
	}
}

var crSeededHeader = o(crHeader).With("isSeeded", true, "parentSession", "parent", "agentPreset", "code")

func replaceAt(events []sf.Event, index int, value sf.Event) []sf.Event {
	out := append([]sf.Event{}, events...)
	out[index] = value
	return out
}

func TestCanonicalPreservationAcrossMigrationAndNativeReload(t *testing.T) {
	t.Run("keeps empty stop arrays and nested tool schema values while omitting only empty header optionals", func(t *testing.T) {
		tools := j(`[{"name":"run_code","description":"","parameters":{"type":"object","properties":{},"required":[],"tools":[],"adapterDefaults":{},"system":"","source":{"kind":"plugin","plugin":"tools-code-mode"}}}]`)
		first := crEvent("request/header", 2, sf.NewObject("reason", "initial", "header", sf.NewObject("config", j(crConfig), "system", " \n", "tools", tools, "adapterDefaults", sf.NewObject())))
		second := crEvent("request/header", 3, sf.NewObject("reason", "series", "header", sf.NewObject("config", j(crConfig), "system", " \n", "tools", []sf.Value{}, "adapterDefaults", sf.NewObject())))
		source := concat(crOpening(), []sf.Event{first, second})
		before := jsonOf(source)
		target, err := crRestore(source, nil)
		expectNoError(t, err)
		expectEqual(t, eventsValue(filterEvents(target.Events, ofType("request/header"))), []sf.Value{
			first.With("seq", 4, "data", sf.NewObject("reason", "initial", "header", sf.NewObject("config", j(crConfig), "tools", tools))),
			second.With("seq", 5, "data", sf.NewObject("reason", "series", "header", sf.NewObject("config", j(crConfig)))),
		})
		contents := []sf.Value{}
		for _, row := range filterEvents(target.Events, ofType("system/message")) {
			contents = append(contents, data(row).At("message").(*sf.Object).At("content"))
		}
		expectEqual(t, contents, j(`[[],[{"type":"text","text":" \n"}]]`))
		expectArtifactEqual(t, crReopen(t, target), target)
		if jsonOf(source) != before {
			t.Fatal("source mutated")
		}
	})

	t.Run("preserves native code presets, attribution and nested canonical-looking extension values", func(t *testing.T) {
		nativeHeader := o(crHeader).With("version", 3, "agentPreset", "code")
		extension := j(`{"tools":[],"adapterDefaults":{},"system":"","surfaceOp":{"op":"replace","start":90,"end":99},"agentPreset":"code"}`)
		rows := []sf.Event{
			crEvent("agent-preset/selected", 0, sf.NewObject("agentPreset", "code", "extension", extension)),
			crEvent("turn/start", 1, j(`{"turn":1}`)),
			crEvent("step/start", 2, j(`{"turn":1,"step":1}`)),
			crEvent("user/message", 3, crMessage.With("source", crMessage.At("source").(*sf.Object).With("extension", extension)), "surfaceOp", "append"),
			crEvent("request/header", 4, sf.NewObject("reason", "initial", "header", sf.NewObject("config", j(crConfig), "extension", extension))),
		}
		before := jsonOf(sf.NewObject("header", nativeHeader, "rows", eventsValue(rows)))
		target, err := crRestore(rows, nativeHeader)
		expectNoError(t, err)
		expectArtifactEqual(t, target, &sf.Artifact{Header: nativeHeader, InheritedEventCount: 0, Events: rows})
		expectArtifactEqual(t, crReopen(t, target), target)
		if jsonOf(sf.NewObject("header", nativeHeader, "rows", eventsValue(rows))) != before {
			t.Fatal("source mutated")
		}
	})

	t.Run("composes inherited and local preset selections with shifted heads, PTC failure, replacement and historical delivery", func(t *testing.T) {
		source := seededHistory()
		before := jsonOf(sf.NewObject("header", crSeededHeader, "source", eventsValue(source)))
		target, err := crRestore(source, crSeededHeader)
		expectNoError(t, err)
		mappedSeqs := []int{0, 1, 2, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 18, 19, 20, 21}
		expectEqual(t, target.Header, crSeededHeader.With("version", 3, "agentPreset", "ptc"))
		if target.InheritedEventCount != 12 {
			t.Fatal(target.InheritedEventCount)
		}
		want := []sf.Value{}
		for index, row := range source {
			out := row.With("seq", mappedSeqs[index])
			switch eventType(row) {
			case "agent-preset/selected":
				if data(row).At("agentPreset") == "code" {
					out.Set("data", j(`{"agentPreset":"ptc"}`))
				}
			case "request/header":
				out.Set("data", data(row).With("header", sf.NewObject("config", j(crConfig))))
			case "user/message":
				out.Set("data", data(row).With("source", j(`{"kind":"plugin","plugin":"tools-ptc"}`)))
			case "tool/code-dispatch-start":
				out.Set("type", "tool/ptc-dispatch-start")
			case "tool/code-dispatch":
				out.Set("type", "tool/ptc-dispatch")
			}
			if num(row.At("seq")) == 16 {
				out.Set("surfaceOp", j(`{"op":"replace","startSeq":6,"endSeq":6}`))
				out.Set("sourceEventSeqs", sf.Arr(6, 8))
			}
			want = append(want, out)
		}
		expectEqual(t, eventsValue(filterEvents(target.Events, notType("system/message"))), want)
		systems := []sf.Value{}
		for _, row := range filterEvents(target.Events, ofType("system/message")) {
			systems = append(systems, sf.NewObject("seq", row.At("seq"), "time", row.At("time"), "surfaceOp", row.At("surfaceOp"), "sourceEventSeqs", row.At("sourceEventSeqs")))
		}
		expectEqual(t, systems, j(`[{"seq":3,"time":-18,"surfaceOp":"append"},{"seq":4,"time":-17,"surfaceOp":{"op":"replace","startSeq":3,"endSeq":3},"sourceEventSeqs":[3]},{"seq":17,"time":-5,"surfaceOp":{"op":"replace","startSeq":4,"endSeq":4},"sourceEventSeqs":[4]}]`))
		expectEqual(t, target.Events[12], source[10].With("seq", 12))
		expectArtifactEqual(t, crReopen(t, target), target)
		if jsonOf(sf.NewObject("header", crSeededHeader, "source", eventsValue(source))) != before {
			t.Fatal("source mutated")
		}
	})
}

func TestCanonicalRefusalInComposedCatalogPaths(t *testing.T) {
	for _, typ := range []string{"tool/ptc-dispatch-start", "tool/ptc-dispatch", "agent-preset/selected", "session-log-deepseek/delivery-accepted"} {
		t.Run("does not treat ignorable known "+typ+" as an opaque envelope", func(t *testing.T) {
			target, err := crRestore(seededHistory(), crSeededHeader)
			expectNoError(t, err)
			index := -1
			for i, row := range target.Events {
				if eventType(row) == typ {
					index = i
				}
			}
			original := target.Events[index]
			for _, metadata := range []*sf.Object{j(`{"surfaceOp":"append"}`).(*sf.Object), j(`{"sourceEventSeqs":[0]}`).(*sf.Object)} {
				invalid := original.With("ignorable", true).With(objectPairs(metadata)...)
				_, err := ReleasedV3SessionFormatCodec.EncodeEvent(invalid)
				expectError(t, err, `unexpected field`)
				_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: replaceAt(target.Events, index, invalid)}, noKnown())
				expectError(t, err, `unexpected field`)
				reader, err := emptyKnownCatalog.CreateRestore(physical(target.Header), sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed})
				expectNoError(t, err)
				for _, row := range target.Events[:index] {
					encoded, err := ReleasedV3SessionFormatCodec.EncodeEvent(row)
					expectNoError(t, err)
					expectNoError(t, reader.DecodeRow(encoded))
				}
				expectError(t, reader.DecodeRow(invalid), `unexpected field`)
			}
		})
	}

	for _, validation := range []sf.Validation{sf.ValidationCurrent, sf.ValidationTransformed} {
		t.Run("refuses target-generation delivery before and after the inherited cut under "+string(validation)+" recovery", func(t *testing.T) {
			for _, recovery := range []sf.Recovery{sf.RecoveryStrict, sf.RecoveryRecoverable} {
				for _, inherited := range []bool{true, false} {
					source := seededHistory()
					seq := len(source)
					sessionID := "canonical:code:session"
					if inherited {
						seq = 9
						sessionID = "parent"
					}
					marker := crEvent("session-log-deepseek/delivery-accepted", seq, sf.NewObject("sessionId", sessionID, "throughSeq", 8, "sessionFormatVersion", 3), "ignorable", true)
					var rows []sf.Event
					if inherited {
						rows = replaceAt(source, seq, marker)
					} else {
						rows = append(append([]sf.Event{}, source...), marker)
					}
					before := jsonOf(rows)
					_, err := restoreRows(emptyKnownCatalog, physical(crSeededHeader), sf.RestoreOptions{Recovery: recovery, Validation: validation}, rows...)
					expectErrorContains(t, err, "format v2 delivery marker claims target format v3")
					if jsonOf(rows) != before {
						t.Fatal("rows mutated")
					}
				}
			}
		})
	}

	t.Run("refuses a local foreign V2 watermark even when an earlier inherited watermark has the same owner", func(t *testing.T) {
		source := seededHistory()
		local := crEvent("session-log-deepseek/delivery-accepted", len(source), j(`{"sessionId":"parent","throughSeq":8,"sessionFormatVersion":2}`))
		_, err := crRestore(append(append([]sf.Event{}, source...), local), crSeededHeader)
		expectErrorContains(t, err, "current-generation delivery marker names the wrong Session")
		target, err := crRestore(source, crSeededHeader)
		expectNoError(t, err)
		expectEqual(t, findEvent(target.Events, ofType("session-log-deepseek/delivery-accepted")).At("data"), source[9].At("data"))
	})
}
