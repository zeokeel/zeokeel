// Port of DSH packages/session/session-format-v3-to-v4/tests/developer-relationships.spec.ts.
//
// Developer surface positions and admission remain distinct from unknown
// ignorable records, both at the format level and after adoption into a
// detached Session (surface nodes, deriveMessages).

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	relBegin  = []*sf.Object{o(`{"type":"turn/start","data":{"turn":1}}`), o(`{"type":"step/start","data":{"turn":1,"step":1}}`)}
	relSystem = o(`{"type":"system/message","surfaceOp":"append","data":{"turn":1,"step":1,
		"message":{"id":"system","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"System"}]}}}`)
	relEmptyDeveloper = o(`{"type":"developer/message","surfaceOp":"append","data":{"turn":1,"step":1,
		"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[]}}}`)
)

// rowsArtifact assigns `{ ...row, seq, time: seq + 1 }` to every row.
func rowsArtifact(header *sf.Object, rows []*sf.Object) *sf.Artifact {
	evs := make([]sf.Event, len(rows))
	for seq, row := range rows {
		evs[seq] = row.With("seq", seq, "time", seq+1)
	}
	return &sf.Artifact{Header: header, Events: evs}
}

func relArtifact(rows ...*sf.Object) *sf.Artifact {
	return rowsArtifact(o(`{"version":4,"id":"developer-relations","createdAt":1,"isSeeded":false,"delegationDepth":0}`), rows)
}

func relRestore(rows ...*sf.Object) (*sf.Artifact, error) {
	input := relArtifact(rows...)
	return v4.RestoreReleasedV4Artifact(input, knownOf(input.Events))
}

func rows(parts ...any) []*sf.Object {
	var out []*sf.Object
	for _, p := range parts {
		switch v := p.(type) {
		case *sf.Object:
			out = append(out, v)
		case []*sf.Object:
			out = append(out, v...)
		}
	}
	return out
}

func TestV4DeveloperRelationshipAdmission(t *testing.T) {
	t.Run("retains an empty developer position while replacing the protected system head", func(t *testing.T) {
		replacement := relSystem.With("surfaceOp", o(`{"op":"replace","startSeq":2,"endSeq":2}`), "sourceEventSeqs", j(`[2]`), "data", o(`{"turn":1,"step":1,
			"message":{"id":"replacement","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"Updated"}]}}`))
		input := must(relRestore(rows(relBegin, relSystem, relEmptyDeveloper, replacement)...))
		adopted := adoptDetached(t, input)
		if nodes := adopted.Surface().Nodes(); len(nodes) != 2 || nodes[0] != 4 || nodes[1] != 3 {
			t.Fatalf("surface nodes %v", nodes)
		}
		expectEqual(t, derivedMessagesValue(t, adopted), j(`[{"id":"replacement","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"Updated"}]}]`))
		expectEqual(t, input.Events[3].At("data"), relEmptyDeveloper.At("data"))
	})

	t.Run("rejects an empty developer replacement of the protected system head", func(t *testing.T) {
		replacement := relEmptyDeveloper.With("surfaceOp", o(`{"op":"replace","startSeq":2,"endSeq":2}`), "sourceEventSeqs", j(`[2]`))
		_, err := relRestore(rows(relBegin, relSystem, replacement)...)
		expectError(t, err, `protected system head`)
	})

	t.Run("includes empty developer nodes in compaction spans and protects the system head", func(t *testing.T) {
		prune := o(`{"type":"compaction/prune","data":{"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3],"shadowedTokenCount":0}}`)
		_, err := relRestore(rows(relBegin, relSystem, relEmptyDeveloper, prune)...)
		expectNoError(t, err)
		_, err = relRestore(rows(relBegin, relSystem, relEmptyDeveloper, prune.With("data", o(`{"shadowedRange":{"start":2,"end":3},"shadowedSeqs":[2,3],"shadowedTokenCount":0}`)))...)
		expectError(t, err, `protected system head`)
	})

	for i, input := range [][]*sf.Object{
		rows(relBegin[0], relEmptyDeveloper),
		rows(relBegin, relEmptyDeveloper.With("data", o(`{"turn":1,"step":2,"message":{"id":"developer","role":"developer","source":{"kind":"tool-registry"},"content":[]}}`))),
	} {
		t.Run("requires known developer messages to match the current open step "+sf.FormatNumber(float64(i)), func(t *testing.T) {
			_, err := relRestore(input...)
			expectError(t, err, `open.*step`)
		})
	}

	t.Run("defers ignorable developer payloads during physical decoding while keeping encoder validation", func(t *testing.T) {
		codec := v4.ReleasedV4SessionFormatCodec
		opaque := o(`{"type":"developer/message","ignorable":true,"data":{"message":{"role":"developer","source":{"kind":"plugin"}},"future":true},"surfaceOp":{"future":true}}`)
		input := relArtifact(rows(opaque, relBegin, relSystem)...)
		decoded := &sf.EventCollector{}
		decoder := must(codec.CreateDecoder(must(codec.EncodeHeader(input.Header, 0)), sf.RecoveryStrict))
		for _, event := range input.Events {
			expectNoError(t, decoder.DecodeRow(event, decoded))
		}
		must(decoder.Finish(decoded))
		expectEqual(t, eventsValue(decoded.Values), eventsValue(input.Events))
		_, err := codec.EncodeEvent(input.Events[0])
		expectAnyError(t, err)
		expectNoError(t, v4.AssertV4RowAdmission(input.Events[0], set()))
		expectAnyError(t, v4.AssertV4RowAdmission(input.Events[0], set("developer/message")))
		known := input.Events[0].With("data", relEmptyDeveloper.At("data"))
		expectMatch(t, must(codec.EncodeEvent(known)), o(`{"type":"developer/message","ignorable":true}`))
	})

	t.Run("keeps unknown ignorable developer fields and coordinates opaque before an ordinary step", func(t *testing.T) {
		opaque := o(`{"type":"developer/message","ignorable":true,"data":{"message":{"role":"developer","source":{"kind":"plugin"}},"future":true},"surfaceOp":{"future":true},"sourceEventSeqs":{"future":true}}`)
		input := relArtifact(rows(opaque, relBegin, relSystem)...)
		before := sf.Stringify(artifactValue(input))
		known := knownOf(input.Events)
		delete(known, "developer/message")
		if must(v4.RestoreReleasedV4Artifact(input, known)) != input {
			t.Fatal("expected the same artifact")
		}
		if sf.Stringify(artifactValue(input)) != before {
			t.Fatal("artifact mutated")
		}
		for i, e := range input.Events {
			if sf.EventSeq(e) != i {
				t.Fatal("seq changed")
			}
		}
		known["developer/message"] = true
		_, err := v4.RestoreReleasedV4Artifact(input, known)
		expectAnyError(t, err)
	})
}
