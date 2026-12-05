// Port of DSH packages/session/session-format-v1-to-v2/tests/codec.spec.ts.

package sessionformatv1tov2

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const minimalPhysicalHeaderJSON = `{"type":"session","version":2,"id":"codec","createdAt":1,"isSeeded":false,"delegationDepth":0}`
const fullPhysicalHeaderJSON = `{"type":"session","version":2,"id":"codec","createdAt":1,"isSeeded":false,"delegationDepth":0,"cwd":"/work","parentSession":"parent","origin":"subagent","agentPreset":"default"}`

func feedback(seq int) *sf.Object {
	return sf.NewObject("type", "feedback/record", "seq", seq, "time", seq+1, "data", sf.NewObject("text", "feedback-"+sf.FormatNumber(float64(seq))))
}

func codecUserMessage(seq int, sources []sf.Value) *sf.Object {
	e := sf.NewObject("type", "user/message", "seq", seq, "time", seq+1,
		"data", o(`{"id":"user-`+sf.FormatNumber(float64(seq))+`","role":"user","content":[{"type":"text","text":"text"}],"source":{"kind":"user"}}`),
		"surfaceOp", "append")
	if sources != nil {
		e.Set("sourceEventSeqs", sources)
	}
	return e
}

func codecArtifact(events []sf.Event, header *sf.Object, inherited int) *sf.Artifact {
	if header == nil {
		header = o(`{"version":2,"id":"codec","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	}
	if events == nil {
		events = []sf.Event{}
	}
	return &sf.Artifact{Header: header, InheritedEventCount: inherited, Events: events}
}

func decodeV2(header sf.Value, rows []sf.Value, recovery sf.Recovery) (*sf.Artifact, error) {
	if recovery == "" {
		recovery = sf.RecoveryStrict
	}
	decoder, err := ReleasedV2SessionFormatCodec.CreateDecoder(header, recovery)
	if err != nil {
		return nil, err
	}
	context := &sf.EventCollector{}
	for _, row := range rows {
		if err := decoder.DecodeRow(row, context); err != nil {
			return nil, err
		}
	}
	cut, err := decoder.Finish(context)
	if err != nil {
		return nil, err
	}
	events := context.Values
	if events == nil {
		events = []sf.Event{}
	}
	return &sf.Artifact{Header: decoder.Header(), InheritedEventCount: cut, Events: events}, nil
}

func encodeV2(t *testing.T, source *sf.Artifact) (*sf.Object, []sf.Value) {
	t.Helper()
	header, err := ReleasedV2SessionFormatCodec.EncodeHeader(source.Header, source.InheritedEventCount)
	expectNoError(t, err)
	rows := []sf.Value{}
	for _, event := range source.Events {
		row, err := ReleasedV2SessionFormatCodec.EncodeEvent(event)
		expectNoError(t, err)
		rows = append(rows, row)
	}
	return header, rows
}

func TestReleasedV2SessionFormatCodecHeaders(t *testing.T) {
	t.Run("round-trips the minimal and complete optional header images", func(t *testing.T) {
		if ReleasedV2SessionFormatCodec.Version() != 2 {
			t.Fatal("version")
		}
		h, err := ReleasedV2SessionFormatCodec.DecodeHeader(j(minimalPhysicalHeaderJSON))
		expectNoError(t, err)
		if sf.Stringify(h) != `{"version":2,"id":"codec","createdAt":1,"isSeeded":false,"delegationDepth":0}` {
			t.Fatal(sf.Stringify(h))
		}
		h, err = ReleasedV2SessionFormatCodec.DecodeHeader(j(fullPhysicalHeaderJSON))
		expectNoError(t, err)
		if sf.Stringify(h) != `{"version":2,"id":"codec","createdAt":1,"cwd":"/work","parentSession":"parent","isSeeded":false,"origin":"subagent","delegationDepth":0,"agentPreset":"default"}` {
			t.Fatal(sf.Stringify(h))
		}
		header, rows := encodeV2(t, codecArtifact(nil, nil, 0))
		expectEqual(t, header, j(minimalPhysicalHeaderJSON))
		if len(rows) != 0 {
			t.Fatal("rows")
		}
		complete := codecArtifact(nil, o(`{"version":2,"id":"codec","createdAt":1,"cwd":"/work","parentSession":"parent","isSeeded":false,"origin":"subagent","delegationDepth":0,"agentPreset":"default"}`), 0)
		header, _ = encodeV2(t, complete)
		expectEqual(t, header, j(fullPhysicalHeaderJSON))
		if sf.Stringify(header) != `{"type":"session","version":2,"id":"codec","createdAt":1,"cwd":"/work","parentSession":"parent","isSeeded":false,"origin":"subagent","delegationDepth":0,"agentPreset":"default"}` {
			t.Fatal("encoded header key order: " + sf.Stringify(header))
		}
		_, err = ReleasedV2SessionFormatCodec.EncodeHeader(codecArtifact(nil, nil, 0).Header, 1)
		expectError(t, err, `unseeded.*inherited events`)
	})

	minimal := o(minimalPhysicalHeaderJSON)
	cases := []struct {
		name    string
		header  sf.Value
		message string
	}{
		{"null", nil, `must be an object`},
		{"array", []sf.Value{}, `must be an object`},
		{"scalar", "session", `must be an object`},
		{"actually absent required member", minimal.Without("id"), `lacks id`},
		{"unexpected member", minimal.With("seedLength", 0), `unexpected field seedLength`},
		{"wrong type tag", minimal.With("type", "other"), `expected released v2`},
		{"wrong version", minimal.With("version", 1), `expected released v2`},
		{"non-string id", minimal.With("id", 1), `id must be a string`},
		{"negative creation time", minimal.With("createdAt", -1), `createdAt`},
		{"negative delegation depth", minimal.With("delegationDepth", -1), `delegationDepth`},
		{"non-boolean lineage", minimal.With("isSeeded", 0), `isSeeded must be boolean`},
		{"non-string cwd", minimal.With("cwd", 1), `cwd must be a string`},
		{"relative cwd", minimal.With("cwd", "relative"), `cwd must be absolute`},
		{"non-string parent", minimal.With("parentSession", 1), `parentSession must be a string`},
		{"non-string preset", minimal.With("agentPreset", 1), `agentPreset must be a string`},
		{"bad origin", minimal.With("origin", "user"), `origin must be "subagent"`},
	}
	for _, c := range cases {
		t.Run("refuses a malformed physical header: "+c.name, func(t *testing.T) {
			_, err := ReleasedV2SessionFormatCodec.DecodeHeader(c.header)
			expectError(t, err, c.message)
		})
	}
}

func TestReleasedV2SessionFormatCodecRows(t *testing.T) {
	minimal := j(minimalPhysicalHeaderJSON)
	t.Run("stores one event per row and compacts scalar, pair, and long-run source-event references exactly", func(t *testing.T) {
		source := codecArtifact([]sf.Event{
			feedback(0),
			codecUserMessage(1, sf.Arr(0)),
			codecUserMessage(2, sf.Arr(0, 1)),
			codecUserMessage(3, sf.Arr(0, 1, 2)),
		}, nil, 0)
		header, rows := encodeV2(t, source)
		got := []sf.Value{}
		for _, row := range rows {
			got = append(got, row.(*sf.Object).At("sourceEventSeqs"))
		}
		if sf.Stringify(got[1:]) != `[[0],[0,1],[[0,2]]]` || !sf.IsUndefined(got[0]) {
			t.Fatal(sf.Stringify(got[1:]))
		}
		decoded, err := decodeV2(header, rows, "")
		expectNoError(t, err)
		expectEqual(t, artifactValue(decoded), artifactValue(source))
	})

	t.Run("keeps non-monotonic source-event references scalar-only for the current backend reader", func(t *testing.T) {
		sources := sf.Arr(4, 5, 1, 2, 3)
		source := codecArtifact([]sf.Event{
			feedback(0), feedback(1), feedback(2), feedback(3), feedback(4), feedback(5),
			codecUserMessage(6, sources),
		}, nil, 0)
		header, rows := encodeV2(t, source)
		expectEqual(t, rows[6].(*sf.Object).At("sourceEventSeqs"), sources)
		decoded, err := decodeV2(header, rows, "")
		expectNoError(t, err)
		expectEqual(t, artifactValue(decoded), artifactValue(source))
	})

	t.Run("keeps the v2 physical codec vocabulary-neutral for current growth and a future source freeze", func(t *testing.T) {
		source := codecArtifact([]sf.Event{
			o(`{"type":"external/required","seq":0,"time":1,"data":{"retained":true}}`),
			o(`{"type":"external/ignorable","seq":1,"time":2,"data":{"retained":true},"ignorable":true}`),
			o(`{"type":"turn/start","seq":2,"time":3,"data":{"turn":1,"postReleaseMember":true}}`),
		}, nil, 0)
		header, rows := encodeV2(t, source)
		decoded, err := decodeV2(header, rows, "")
		expectNoError(t, err)
		expectEqual(t, artifactValue(decoded), artifactValue(source))
	})

	t.Run("expands mixed stored source-event ranges and preserves unrelated rows", func(t *testing.T) {
		rows := []sf.Value{feedback(0), feedback(1), feedback(2), feedback(3), feedback(4),
			codecUserMessage(5, nil).With("sourceEventSeqs", j(`[[0,2],4]`))}
		decoded, err := decodeV2(minimal, rows, "")
		expectNoError(t, err)
		expectEqual(t, decoded.Events[0], feedback(0))
		expectEqual(t, decoded.Events[5].At("sourceEventSeqs"), sf.Arr(0, 1, 2, 4))
		descending, err := decodeV2(minimal, []sf.Value{feedback(0), feedback(1), codecUserMessage(2, nil).With("sourceEventSeqs", sf.Arr(1, 0))}, "")
		expectNoError(t, err)
		expectEqual(t, descending.Events[2].At("sourceEventSeqs"), sf.Arr(1, 0))
	})

	malformed := []struct{ name, sources, message string }{
		{"not an array", `"bad"`, `must be an array`},
		{"invalid scalar", `[-1]`, `sourceEventSeqs member`},
		{"malformed range", `[[0]]`, `must be a \[start, end\] pair`},
		{"invalid range start", `[[-1,0]]`, `range start`},
		{"invalid range end", `[[0,-1]]`, `range end`},
		{"reversed range", `[[2,1]]`, `range exceeds`},
		{"range ending at the event", `[[0,4]]`, `range exceeds`},
		{"ranges with too many expanded members", `[0,1,2,[0,1]]`, `range exceeds`},
		{"scalar at the event", `[4]`, `unique earlier`},
		{"duplicate scalars", `[0,0]`, `unique earlier`},
		{"overlapping range and scalar", `[[0,1],1]`, `unique earlier`},
		{"non-monotonic range", `[3,[0,2]]`, `strictly increasing`},
	}
	for _, c := range malformed {
		t.Run("refuses malformed stored source-event ranges: "+c.name, func(t *testing.T) {
			rows := []sf.Value{feedback(0), feedback(1), feedback(2), feedback(3), codecUserMessage(4, nil).With("sourceEventSeqs", j(c.sources))}
			_, err := decodeV2(minimal, rows, "")
			expectError(t, err, c.message)
		})
	}

	t.Run("contains ordinary and non-SessionFormatError row failures in a recoverable tail", func(t *testing.T) {
		// DSH also feeds throwing Proxy rows; Go JSON values cannot throw on access.
		decoded, err := decodeV2(minimal, []sf.Value{feedback(0), nil}, sf.RecoveryRecoverable)
		expectNoError(t, err)
		expectEqual(t, eventsValue(decoded.Events), []sf.Value{feedback(0)})
		decoded, err = decodeV2(minimal, []sf.Value{nil, []sf.Value{}, feedback(0)}, sf.RecoveryRecoverable)
		expectNoError(t, err)
		if len(decoded.Events) != 0 {
			t.Fatal("events retained after recoverable issue")
		}
	})

	t.Run("refuses malformed strict rows, strict gaps, and terminal recoverable tails", func(t *testing.T) {
		_, err := decodeV2(minimal, []sf.Value{nil}, "")
		expectError(t, err, `row 0`)
		_, err = decodeV2(minimal, []sf.Value{feedback(1)}, "")
		expectError(t, err, `seq gap`)
		_, err = decodeV2(minimal, []sf.Value{j(`{"type":"turn/end","seq":1,"time":1,"data":{"turn":1,"reason":{"kind":"completed"}}}`)}, sf.RecoveryRecoverable)
		expectError(t, err, `seq gap`)
		_, err = decodeV2(minimal, []sf.Value{nil, j(`{"type":"turn/end","seq":0,"time":1,"data":{"turn":1,"reason":{"kind":"completed"}}}`)}, sf.RecoveryRecoverable)
		expectError(t, err, `row 0`)
		_, err = decodeV2(minimal, []sf.Value{feedback(0).With("extra", true)}, "")
		expectError(t, err, `unexpected field extra`)
		_, err = decodeV2(minimal, []sf.Value{j(`{"type":"feedback/record","seq":0,"time":1}`)}, "")
		expectError(t, err, `lacks required field data`)
		_, err = decodeV2(minimal, []sf.Value{feedback(0).With("type", 1)}, "")
		expectError(t, err, `type must be a string`)
		_, err = decodeV2(minimal, []sf.Value{feedback(0).With("ignorable", false)}, "")
		expectError(t, err, `ignorable must be true`)
	})

	t.Run("keeps the prefix before a recoverable non-terminal seq gap", func(t *testing.T) {
		decoded, err := decodeV2(minimal, []sf.Value{feedback(0), feedback(3), feedback(1)}, sf.RecoveryRecoverable)
		expectNoError(t, err)
		expectEqual(t, eventsValue(decoded.Events), []sf.Value{feedback(0)})
	})

	t.Run("derives the last tagged seed marker and rejects lineage disagreements", func(t *testing.T) {
		seeded := o(minimalPhysicalHeaderJSON).With("id", "seeded", "isSeeded", true)
		markers := []sf.Value{
			j(`{"type":"session/end-seed","seq":0,"time":1,"data":{"inherited":true}}`),
			j(`{"type":"session/end-seed","seq":1,"time":2,"data":{}}`),
			j(`{"type":"session/end-seed","seq":2,"time":3,"data":{"inherited":true}}`),
		}
		decoded, err := decodeV2(seeded, markers, "")
		expectNoError(t, err)
		if decoded.InheritedEventCount != 2 {
			t.Fatal(decoded.InheritedEventCount)
		}
		decoded, err = decodeV2(seeded, markers[:1], "")
		expectNoError(t, err)
		if decoded.InheritedEventCount != 0 {
			t.Fatal(decoded.InheritedEventCount)
		}
		_, err = decodeV2(seeded, nil, "")
		expectError(t, err, `lacks an inherited end-seed marker`)
		_, err = decodeV2(minimal, markers[:1], "")
		expectError(t, err, `unseeded Session contains an inherited end-seed marker`)
		_, err = decodeV2(seeded, []sf.Value{j(`{"type":"session/end-seed","seq":0,"time":1,"data":null}`)}, "")
		expectError(t, err, `must be an object`)
	})
}
