// Port of DSH packages/session/session-format-v0-to-v1/tests/codec.spec.ts.

package sessionformatv0tov1

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const codecFullHeader = `{
  type: 'session', version: 1, id: 'codec', createdAt: 1, cwd: '/work', parentSession: 'parent',
  seedLength: 0, origin: 'subagent', delegationDepth: 1, agentPreset: 'default',
}`

const codecPlainHeader = `{ type: 'session', version: 1, id: 'codec', createdAt: 1, delegationDepth: 0 }`

// decodedItemCollector retains events and compact runs as emitted.
type decodedItemCollector struct{ values []any }

func (c *decodedItemCollector) EmitEvent(event sf.Event) error {
	c.values = append(c.values, event)
	return nil
}

func (c *decodedItemCollector) EmitRun(run sf.EventRun) error {
	c.values = append(c.values, run)
	return nil
}

func decodeRow(decoder sf.ArtifactDecoder, row sf.Value) ([]any, error) {
	output := &decodedItemCollector{}
	err := decoder.DecodeRow(row, output)
	return output.values, err
}

func decodeArtifact(codec sf.Codec, header sf.Value, rows []sf.Value, recovery sf.Recovery) (*sf.Artifact, error) {
	if recovery == "" {
		recovery = sf.RecoveryStrict
	}
	decoder, err := codec.CreateDecoder(header, recovery)
	if err != nil {
		return nil, err
	}
	context := &sf.EventCollector{}
	for _, row := range rows {
		if err := decoder.DecodeRow(row, context); err != nil {
			return nil, err
		}
	}
	inherited, err := decoder.Finish(context)
	if err != nil {
		return nil, err
	}
	return &sf.Artifact{Header: decoder.Header(), InheritedEventCount: inherited, Events: context.Values}, nil
}

func expandRun(t *testing.T, item any) []sf.Value {
	t.Helper()
	run, isRun := item.(sf.EventRun)
	if !isRun {
		t.Fatal("expected a packed Assistant run")
	}
	var out []sf.Value
	for event := range run.Expand() {
		out = append(out, event)
	}
	return out
}

func TestReleasedV0V1PhysicalCodecs(t *testing.T) {
	fullHeader := obj(codecFullHeader)

	t.Run("decodes every physical header field and seeded zero cut", func(t *testing.T) {
		decoded := ok(decodeArtifact(ReleasedV1SessionFormatCodec, fullHeader, nil, ""))
		want := js(`{
      header: {
        version: 1, id: 'codec', createdAt: 1, cwd: '/work', parentSession: 'parent',
        isSeeded: true, origin: 'subagent', delegationDepth: 1, agentPreset: 'default',
      },
      inheritedEventCount: 0,
      events: [],
    }`)
		expectEqual(t, artifactValue(decoded), want)
		if sf.Stringify(decoded.Header) != sf.Stringify(want.(*sf.Object).At("header")) {
			t.Fatalf("header key order: %s", sf.Stringify(decoded.Header))
		}
		expectEqual(t, ok(ReleasedV0SessionFormatCodec.DecodeHeader(fullHeader.With("version", 0))),
			decoded.Header.With("version", 0))
	})

	for _, c := range []struct {
		name   string
		header sf.Value
	}{
		{"non-object", nil},
		{"extra member", fullHeader.With("extra", true)},
		{"wrong type", fullHeader.With("type", "other")},
		{"wrong version", fullHeader.With("version", 0)},
		{"non-string id", fullHeader.With("id", 1)},
		{"negative creation", fullHeader.With("createdAt", -1)},
		{"negative depth", fullHeader.With("delegationDepth", -1)},
		{"bad cwd", fullHeader.With("cwd", 1)},
		{"bad parent", fullHeader.With("parentSession", 1)},
		{"bad preset", fullHeader.With("agentPreset", 1)},
		{"bad origin", fullHeader.With("origin", "other")},
	} {
		t.Run("refuses malformed physical header: "+c.name, func(t *testing.T) {
			_, err := ReleasedV1SessionFormatCodec.DecodeHeader(c.header)
			expectThrow(t, err, "")
			if !sf.IsSessionFormatError(err) {
				t.Fatalf("expected SessionFormatError, got %T", err)
			}
		})
	}

	t.Run("expands valid text, reasoning, and named or unnamed tool-call rows exactly", func(t *testing.T) {
		cases := arr(`[
      [{
        type: 'text-chunks', seq0: 0, time0: 1,
        data: { turn: 1, step: 2, index: 3, dt: [2], texts: ['a', 'b'] },
      }, [
        { type: 'assistant/chunk', seq: 0, time: 1, data: {
          turn: 1, step: 2, chunk: { type: 'text-delta', index: 3, text: 'a' },
        } },
        { type: 'assistant/chunk', seq: 1, time: 3, data: {
          turn: 1, step: 2, chunk: { type: 'text-delta', index: 3, text: 'b' },
        } },
      ]],
      [{
        type: 'reasoning-chunks', seq0: 0, time0: 4,
        data: { turn: 2, step: 3, index: 1, dt: [1], texts: ['c', 'd'] },
      }, [
        { type: 'assistant/chunk', seq: 0, time: 4, data: {
          turn: 2, step: 3, chunk: { type: 'reasoning-delta', index: 1, text: 'c' },
        } },
        { type: 'assistant/chunk', seq: 1, time: 5, data: {
          turn: 2, step: 3, chunk: { type: 'reasoning-delta', index: 1, text: 'd' },
        } },
      ]],
      [{
        type: 'tool-call-chunks', seq0: 0, time0: 6,
        data: { turn: 3, step: 4, index: 2, id: 'call', name: 'read', dt: [1], args: ['{', '}'] },
      }, [
        { type: 'assistant/chunk', seq: 0, time: 6, data: {
          turn: 3, step: 4,
          chunk: { type: 'tool-call-delta', index: 2, id: 'call', name: 'read', argumentsDelta: '{' },
        } },
        { type: 'assistant/chunk', seq: 1, time: 7, data: {
          turn: 3, step: 4,
          chunk: { type: 'tool-call-delta', index: 2, id: 'call', name: 'read', argumentsDelta: '}' },
        } },
      ]],
      [{
        type: 'tool-call-chunks', seq0: 0, time0: 8,
        data: { turn: 4, step: 5, index: 0, id: 'call', dt: [], args: ['x'] },
      }, [
        { type: 'assistant/chunk', seq: 0, time: 8, data: {
          turn: 4, step: 5,
          chunk: { type: 'tool-call-delta', index: 0, id: 'call', argumentsDelta: 'x' },
        } },
      ]],
    ]`)
		for _, c := range cases {
			pair := c.([]sf.Value)
			decoder := ok(ReleasedV1SessionFormatCodec.CreateDecoder(fullHeader, sf.RecoveryStrict))
			items := ok(decodeRow(decoder, pair[0]))
			if len(items) == 0 {
				t.Fatal("expected a packed Assistant run")
			}
			got := expandRun(t, items[0])
			expectEqual(t, got, pair[1])
			// Expanded events are written to disk by later generations: exact key order.
			if sf.Stringify(got) != sf.Stringify(pair[1]) {
				t.Fatalf("key order:\n%s\n%s", sf.Stringify(got), sf.Stringify(pair[1]))
			}
		}
	})

	for _, c := range []struct{ name, row string }{
		{"row envelope", `{ type: 'text-chunks', seq0: 0, time0: 1, data: {}, extra: true }`},
		{"empty payload", `{ type: 'text-chunks', seq0: 0, time0: 1, data: { turn: 1, step: 0, index: 0, dt: [], texts: [] } }`},
		{"non-string payload", `{ type: 'text-chunks', seq0: 0, time0: 1, data: { turn: 1, step: 0, index: 0, dt: [], texts: [1] } }`},
		{"gap arity", `{ type: 'reasoning-chunks', seq0: 0, time0: 1, data: { turn: 1, step: 0, index: 0, dt: [], texts: ['a', 'b'] } }`},
		{"coordinates", `{ type: 'text-chunks', seq0: 0, time0: 1, data: { turn: '1', step: 0, index: 0, dt: [], texts: ['a'] } }`},
		{"tool id", `{ type: 'tool-call-chunks', seq0: 0, time0: 1, data: { turn: 1, step: 0, index: 0, id: 1, dt: [], args: ['a'] } }`},
		{"tool name", `{ type: 'tool-call-chunks', seq0: 0, time0: 1, data: { turn: 1, step: 0, index: 0, id: 'id', name: 1, dt: [], args: ['a'] } }`},
		{"unsafe time sum", `{ type: 'text-chunks', seq0: 0, time0: Number.MAX_SAFE_INTEGER, data: { turn: 1, step: 0, index: 0, dt: [1], texts: ['a', 'b'] } }`},
	} {
		t.Run("refuses malformed packed row: "+c.name, func(t *testing.T) {
			expectThrow(t, errOf(decodeArtifact(ReleasedV1SessionFormatCodec, fullHeader, cat(js(c.row)), "")), "")
		})
	}

	for _, c := range []struct{ name, seqs string }{
		{"not array", `'bad'`},
		{"too many scalar entries", `[0, 0]`},
		{"malformed range", `[[0]]`},
		{"reversed range", `[[2, 1]]`},
		{"range past event", `[[0, 3]]`},
		{"overlapping ranges", `[[0, 1], [1, 2]]`},
	} {
		t.Run("refuses malformed stored source-event ranges: "+c.name, func(t *testing.T) {
			rows := cat(js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`),
				obj(`{ type: 'user/message', seq: 1, time: 2, data: {
          id: 'u', role: 'user', content: [{ type: 'text', text: 'x' }], source: { kind: 'user' },
        }, sourceEventSeqs: null, surfaceOp: 'append' }`).With("sourceEventSeqs", js(c.seqs)))
			expectThrow(t, errOf(decodeArtifact(ReleasedV1SessionFormatCodec, js(codecPlainHeader), rows, "")), "")
		})
	}

	// "contains non-SessionFormatError row failures during recoverable scans" is
	// not ported: it needs a JS Proxy whose property reads throw a foreign error;
	// Go JSON values have no throwing accessors (see PARITY.md).

	t.Run("streams the same row-atomic recoverable prefix", func(t *testing.T) {
		create := func(header sf.Value) sf.ArtifactDecoder {
			return ok(ReleasedV1SessionFormatCodec.CreateDecoder(header, sf.RecoveryRecoverable))
		}
		header := obj(codecPlainHeader)

		malformed := create(header)
		if items := ok(decodeRow(malformed, nil)); len(items) != 0 {
			t.Fatal(items)
		}
		// The Proxy-specific half is replaced by a second malformed (null) row,
		// which exercises the same latched issue and terminal refusal.
		malformedLatched := create(header)
		if items := ok(decodeRow(malformedLatched, nil)); len(items) != 0 {
			t.Fatal(items)
		}
		if items := ok(decodeRow(malformedLatched, js(`{ type: 'step/start', seq: 0, time: 1, data: { turn: 1, step: 1 } }`))); len(items) != 0 {
			t.Fatal(items)
		}
		expectThrow(t, errOf(decodeRow(malformedLatched, js(`{
      type: 'turn/end', seq: 0, time: 2, data: { turn: 1, reason: { kind: 'completed' } },
    }`))), `released Session row 0`)

		gap := create(header)
		if items := ok(decodeRow(gap, js(`{ type: 'step/start', seq: 1, time: 1, data: { turn: 1, step: 1 } }`))); len(items) != 0 {
			t.Fatal(items)
		}
		terminalGap := create(header)
		expectThrow(t, errOf(decodeRow(terminalGap, js(`{
      type: 'turn/end', seq: 1, time: 2, data: { turn: 1, reason: { kind: 'completed' } },
    }`))), `seq gap`)

		seeded := create(header.With("seedLength", 1))
		expectThrow(t, errOf(seeded.Finish(&decodedItemCollector{})), `inheritedEventCount exceeds`)

		packed := create(header)
		runs := ok(decodeRow(packed, js(`{
      type: 'text-chunks', seq0: 0, time0: 1,
      data: { turn: 1, step: 1, index: 0, dt: [1], texts: ['a', 'b'] },
    }`)))
		if len(runs) != 1 {
			t.Fatal(len(runs))
		}
		if n := len(expandRun(t, runs[0])); n != 2 {
			t.Fatal(n)
		}
		codec := create(header)
		ok(decodeRow(codec, js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)))
		items := ok(decodeRow(codec, js(`{
      type: 'user/message', seq: 1, time: 2,
      data: { id: 'm', role: 'user', content: [], source: { kind: 'user' } },
      sourceEventSeqs: [0], surfaceOp: 'append',
    }`)))
		event, isEvent := items[0].(sf.Event)
		if !isEvent {
			t.Fatal("expected an event")
		}
		expectEqual(t, event.At("sourceEventSeqs"), js(`[0]`))
	})

	t.Run("ignores decodable non-terminal rows after the first recoverable issue", func(t *testing.T) {
		recovered := ok(decodeArtifact(ReleasedV1SessionFormatCodec, js(codecPlainHeader), arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'turn/start', seq: 4, time: 2, data: { turn: 2 } },
      { type: 'step/start', seq: 1, time: 3, data: { turn: 1, step: 0 } },
    ]`), sf.RecoveryRecoverable))
		expectMatch(t, artifactValue(recovered), js(`{ events: [{ seq: 0 }] }`))
	})

	t.Run("rejects strict gaps and a recoverable gap row that itself closes a turn", func(t *testing.T) {
		expectThrow(t, errOf(decodeArtifact(ReleasedV1SessionFormatCodec, js(codecPlainHeader), arr(`[
      { type: 'turn/start', seq: 1, time: 1, data: { turn: 1 } },
    ]`), "")), `seq gap`)
		expectThrow(t, errOf(decodeArtifact(ReleasedV1SessionFormatCodec, js(codecPlainHeader), arr(`[
      { type: 'turn/end', seq: 1, time: 1, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`), sf.RecoveryRecoverable)), `seq gap`)
	})

	t.Run("refuses overlapping ranges after a valid first range", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'step/end', seq: 2, time: 3, data: { turn: 1, step: 1 } },
      { type: 'turn/end', seq: 3, time: 4, data: { turn: 1, reason: { kind: 'completed' } } },
      {
        type: 'user/message', seq: 4, time: 5, surfaceOp: 'append', sourceEventSeqs: [[0, 1], [1, 2]],
        data: { id: 'u', role: 'user', content: [{ type: 'text', text: 'text' }], source: { kind: 'user' } },
      },
    ]`)
		expectThrow(t, errOf(decodeArtifact(ReleasedV1SessionFormatCodec, js(codecPlainHeader), rows, "")), `strictly increasing`)
	})
}
