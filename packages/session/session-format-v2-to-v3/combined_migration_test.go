// Port of DSH packages/session/session-format-v2-to-v3/tests/combined-migration.spec.ts.

package sessionformatv2tov3

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const cmHeader = `{"type":"session","version":2,"id":"combined","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const cmConfig = `{"provider":"mock","model":"mock"}`

var cmMessage = o(`{"id":"tools-code-mode:message","role":"user","source":{"kind":"plugin","plugin":"tools-code-mode"},"content":[{"type":"text","text":"tool/code-dispatch tools-code-mode"}]}`)
var cmOuter = o(`{"rootCallId":"tools-code-mode:root","parentCallId":"tools-code-mode:root","subCallId":"tools-code-mode:child","name":"run_code","arguments":{}}`)
var cmInner = cmOuter.With("parentCallId", cmOuter.At("subCallId"), "subCallId", "tools-ptc:child", "name", "read", "arguments", j(`{"path":"tools-code-mode"}`))

func cmEvent(typ string, seq int, d sf.Value, fields ...any) sf.Event {
	return sf.NewObject("type", typ, "seq", seq, "time", seq+1, "data", d).With(fields...)
}

func cmRequest(reason, system string) *sf.Object {
	return sf.NewObject("reason", reason, "header", sf.NewObject("config", j(cmConfig), "system", system, "tools", []sf.Value{}, "adapterDefaults", sf.NewObject()))
}

var cmSource = []sf.Event{
	cmEvent("turn/start", 0, j(`{"turn":1}`)),
	cmEvent("step/start", 1, j(`{"turn":1,"step":1}`)),
	cmEvent("user/message", 2, cmMessage, "surfaceOp", "append"),
	cmEvent("request/header", 3, cmRequest("initial", "prompt")),
	cmEvent("tool/code-dispatch-start", 4, cmOuter),
	cmEvent("tool/code-dispatch-start", 5, cmInner),
	cmEvent("tool/code-dispatch", 6, cmInner.With("isError", false, "content", cmMessage.At("content"))),
	cmEvent("tool/code-dispatch", 7, cmOuter.With("isError", false, "content", cmMessage.At("content"))),
	cmEvent("compaction/prune", 8, j(`{"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2],"shadowedTokenCount":17}`)),
	cmEvent("user/message", 9, cmMessage.With("id", "tools-ptc:message"), "surfaceOp", j(`{"op":"replace","start":2,"end":2}`), "sourceEventSeqs", sf.Arr(2)),
	cmEvent("request/header", 10, cmRequest("change", "")),
	cmEvent("step/end", 11, j(`{"turn":1,"step":1}`)),
	cmEvent("turn/end", 12, j(`{"turn":1,"reason":{"kind":"completed"}}`)),
}

func assertComposite(t *testing.T, events []sf.Event) {
	t.Helper()
	systems := []sf.Value{}
	for _, row := range filterEvents(events, ofType("system/message")) {
		systems = append(systems, sf.NewObject("seq", row.At("seq"), "surfaceOp", row.At("surfaceOp"), "sourceEventSeqs", row.At("sourceEventSeqs"), "content", data(row).At("message").(*sf.Object).At("content")))
	}
	expectEqual(t, systems, j(`[{"seq":2,"surfaceOp":"append","content":[]},{"seq":4,"surfaceOp":{"op":"replace","startSeq":2,"endSeq":2},"sourceEventSeqs":[2],"content":[{"type":"text","text":"prompt"}]},{"seq":12,"surfaceOp":{"op":"replace","startSeq":4,"endSeq":4},"sourceEventSeqs":[4],"content":[]}]`))
	want := []sf.Value{}
	for _, row := range cmSource {
		seq := int(num(row.At("seq")))
		shift := 3
		switch {
		case seq < 2:
			shift = 0
		case seq < 3:
			shift = 1
		case seq < 10:
			shift = 2
		}
		typ := eventType(row)
		switch typ {
		case "tool/code-dispatch-start":
			typ = "tool/ptc-dispatch-start"
		case "tool/code-dispatch":
			typ = "tool/ptc-dispatch"
		}
		out := row.With("seq", seq+shift, "type", typ)
		switch eventType(row) {
		case "user/message":
			out.Set("data", data(row).With("source", j(`{"kind":"plugin","plugin":"tools-ptc"}`)))
		case "request/header":
			out.Set("data", data(row).With("header", sf.NewObject("config", j(cmConfig))))
		case "compaction/prune":
			out.Set("data", j(`{"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3],"shadowedTokenCount":17}`))
		}
		if seq == 9 {
			out.Set("surfaceOp", j(`{"op":"replace","startSeq":3,"endSeq":3}`))
			out.Set("sourceEventSeqs", sf.Arr(3))
		}
		want = append(want, out)
	}
	kept := filterEvents(events, notType("system/message"))
	if len(kept) > len(cmSource) {
		kept = kept[:len(cmSource)]
	}
	expectEqual(t, eventsValue(kept), want)
}

func TestCombinedStructuralCanonicalEnvelopeAndPTCCatalogMigration(t *testing.T) {
	header := o(cmHeader)
	t.Run("inserts and clears system prompts while remapping replacement and nested PTC history without rewriting identities", func(t *testing.T) {
		before := jsonOf(cmSource)
		target, err := restoreRows(v3Catalog, header, strictCurrent, cmSource...)
		expectNoError(t, err)
		if target.Header.At("version") != 3.0 {
			t.Fatal(target.Header.At("version"))
		}
		if len(target.Events) != len(cmSource)+3 {
			t.Fatal(len(target.Events))
		}
		assertComposite(t, target.Events)
		expectRestoredSame(t, target)
		if jsonOf(cmSource) != before {
			t.Fatal("source mutated")
		}
		rows := []sf.Event{}
		for _, row := range target.Events {
			encoded, err := ReleasedV3SessionFormatCodec.EncodeEvent(row)
			expectNoError(t, err)
			rows = append(rows, encoded)
		}
		native, err := restoreRows(v3Catalog, header.With("version", 3), strictCurrent, rows...)
		expectNoError(t, err)
		expectArtifactEqual(t, native, target)
		mismatched := make([]sf.Event, len(target.Events))
		for i, row := range target.Events {
			mismatched[i] = row
			if eventType(row) == "tool/ptc-dispatch" && data(row).At("subCallId") == cmInner.At("subCallId") {
				mismatched[i] = row.With("data", cmInner.With("parentCallId", "missing", "isError", false, "content", []sf.Value{}))
			}
		}
		_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: mismatched}, noKnown())
		expectError(t, err, `parentCallId`)
	})

	t.Run("composes header and scalar preset renames with every structural and canonical transformation", func(t *testing.T) {
		selection := cmEvent("agent-preset/selected", len(cmSource), j(`{"agentPreset":"code"}`))
		target, err := restoreRows(v3Catalog, header.With("agentPreset", "code"), strictCurrent, append(append([]sf.Event{}, cmSource...), selection)...)
		expectNoError(t, err)
		expectMatch(t, target.Header, j(`{"version":3,"agentPreset":"ptc"}`))
		expectEqual(t, last(target.Events), selection.With("seq", len(cmSource)+3, "data", j(`{"agentPreset":"ptc"}`)))
		assertComposite(t, target.Events)
		expectRestoredSame(t, target)
	})

	t.Run("refuses unaudited V2 preset extensions but preserves native nested preset data", func(t *testing.T) {
		selection := cmEvent("agent-preset/selected", len(cmSource), j(`{"agentPreset":"code","extension":{"agentPreset":"code"}}`))
		reader, err := v3Catalog.CreateRestore(header, strictCurrent)
		expectNoError(t, err)
		for _, row := range cmSource {
			expectNoError(t, reader.DecodeRow(row))
		}
		expectError(t, reader.DecodeRow(selection), `unexpected field extension`)
		row := selection.With("seq", 0)
		native, err := restoreRows(v3Catalog, header.With("version", 3), strictCurrent, row)
		expectNoError(t, err)
		expectEqual(t, eventsValue(native.Events), []sf.Value{row})
	})

	for _, c := range []struct {
		name    string
		row     sf.Event
		pattern string
	}{
		{"old replacement fields", cmSource[9], `exact replace fields`},
		{"old PTC tag", cmSource[4], `unknown event type`},
	} {
		t.Run("rejects "+c.name+" in native V3 encoding, decoding, and restoration", func(t *testing.T) {
			_, err := ReleasedV3SessionFormatCodec.EncodeEvent(c.row)
			expectError(t, err, c.pattern)
			logicalHeader, err := ReleasedV3SessionFormatCodec.DecodeHeader(header.With("version", 3))
			expectNoError(t, err)
			_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: logicalHeader, InheritedEventCount: 0, Events: []sf.Event{c.row}}, noKnown())
			expectError(t, err, c.pattern)
			reader, err := v3Catalog.CreateRestore(header.With("version", 3), sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed})
			expectNoError(t, err)
			for seq := 0; seq < int(num(c.row.At("seq"))); seq++ {
				expectNoError(t, reader.DecodeRow(cmEvent("external/event", seq, sf.NewObject(), "ignorable", true)))
			}
			expectError(t, reader.DecodeRow(c.row), c.pattern)
		})
	}

	for _, typ := range []string{"tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run("refuses required obsolete "+typ+" during recoverable decoding", func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(header.With("version", 3), sf.RecoveryRecoverable)
			expectNoError(t, err)
			output := &sf.EventCollector{}
			first := cmEvent("turn/start", 0, j(`{"turn":1}`))
			expectNoError(t, decoder.DecodeRow(first, output))
			expectUnsupported(t, decoder.DecodeRow(cmEvent(typ, 1, cmOuter), output))
			expectEqual(t, eventsValue(output.Values), []sf.Value{first})
		})
	}

	t.Run("refuses unsupported admission after a canonical semantic-tail error", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(header.With("version", 3), sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		expectNoError(t, decoder.DecodeRow(cmEvent("turn/start", 0, j(`{"turn":1}`)), output))
		expectNoError(t, decoder.DecodeRow(cmEvent("user/message", 1, cmMessage), output))
		expectUnsupported(t, decoder.DecodeRow(cmEvent("tool/code-dispatch-start", 2, cmOuter), output))
	})

	t.Run("withholds a malformed canonical tail without advancing the accepted inherited cut", func(t *testing.T) {
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(header.With("version", 3, "isSeeded", true), sf.RecoveryRecoverable)
		expectNoError(t, err)
		output := &sf.EventCollector{}
		first := cmEvent("external/event", 0, sf.NewObject(), "ignorable", true)
		marker := cmEvent("session/end-seed", 1, j(`{"inherited":true}`))
		expectNoError(t, decoder.DecodeRow(first, output))
		expectNoError(t, decoder.DecodeRow(marker, output))
		expectNoError(t, decoder.DecodeRow(cmSource[9].With("seq", 2, "sourceEventSeqs", sf.Arr(0), "surfaceOp", j(`{"op":"replace","start":0,"end":0}`)), output))
		expectNoError(t, decoder.DecodeRow(cmEvent("session/end-seed", 3, j(`{"inherited":true}`)), output))
		cut, err := decoder.Finish(output)
		expectNoError(t, err)
		if cut != 1 {
			t.Fatal(cut)
		}
		expectEqual(t, eventsValue(output.Values), []sf.Value{first, marker})
		expectError(t, decoder.DecodeRow(cmEvent("turn/end", 4, j(`{"turn":1,"reason":{"kind":"completed"}}`)), output), `exact replace fields`)
	})

	for _, version := range []sf.Value{sf.Undefined, 0.0, 1.0, 2.0, 4.0} {
		t.Run("preserves historical delivery generation "+jsString(version)+" while remapping its envelope and inherited cut", func(t *testing.T) {
			markerData := sf.NewObject("sessionId", "parent", "throughSeq", len(cmSource)-1)
			if !sf.IsUndefined(version) {
				markerData.Set("sessionFormatVersion", version)
			}
			marker := cmEvent("session-log-deepseek/delivery-accepted", len(cmSource), markerData)
			cut := cmEvent("session/end-seed", len(cmSource)+1, j(`{"inherited":true}`))
			target, err := restoreRows(v3Catalog, header.With("isSeeded", true, "parentSession", "parent"), strictCurrent, append(append([]sf.Event{}, cmSource...), marker, cut)...)
			expectNoError(t, err)
			expectEqual(t, target.Events[len(target.Events)-2], marker.With("seq", len(cmSource)+3))
			expectEqual(t, target.Events[len(target.Events)-2].At("data"), marker.At("data"))
			if target.InheritedEventCount != len(cmSource)+4 {
				t.Fatal(target.InheritedEventCount)
			}
			expectEqual(t, last(target.Events), cut.With("seq", target.InheritedEventCount))
			assertComposite(t, target.Events)
			reopened, err := reopenV3(v3Catalog, target, strictCurrent)
			expectNoError(t, err)
			expectArtifactEqual(t, reopened, target)
		})
	}

	t.Run("refuses target V3 delivery activation after replacement and PTC migration", func(t *testing.T) {
		marker := cmEvent("session-log-deepseek/delivery-accepted", len(cmSource), sf.NewObject("sessionId", "combined", "throughSeq", len(cmSource)-1, "sessionFormatVersion", 3))
		_, err := restoreRows(v3Catalog, header, strictCurrent, append(append([]sf.Event{}, cmSource...), marker)...)
		expectError(t, err, `format v2 delivery marker claims target format v3`)
	})
}
