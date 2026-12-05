// Port of DSH packages/session/session-format-v0-to-v1/tests/legacy.spec.ts.

package sessionformatv0tov1

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const legacyHeader = `{ type: 'session', version: 0, id: 'legacy', createdAt: 1, delegationDepth: 0 }`

func migrateLegacy(rows []sf.Value) (*sf.Artifact, error) {
	return RestoreV0ToV1(js(legacyHeader), rows, "")
}

func eventsOfType(events []sf.Event, typ string) []sf.Value {
	var out []sf.Value
	for _, e := range events {
		if sf.EventType(e) == typ {
			out = append(out, e.At("data"))
		}
	}
	return out
}

func TestReleasedV0LegacyNormalization(t *testing.T) {
	t.Run("restores pre-identity user, assistant, and replacement tool-result identities", func(t *testing.T) {
		assistant := obj(`{
      type: 'assistant/message', seq: 3, time: 4,
      data: { turn: 1, step: 1, content: [{ type: 'tool-call', id: 'call-1', name: 'read', arguments: '{}' }] },
      surfaceOp: 'append',
    }`)
		assistant = assistant.With("data", assistant.At("data").(*sf.Object).With(legacyAssistantSourceKey, obj(`{ provider: 'mock', model: 'mock' }`)))
		rows := cat(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'user/message', seq: 1, time: 2,
        data: { content: [{ type: 'text', text: 'hi' }], source: { kind: 'user' } }, surfaceOp: 'append' },
      { type: 'step/start', seq: 2, time: 3, data: { turn: 1, step: 1 } },
    ]`), assistant, arr(`[
      { type: 'tool/call', seq: 4, time: 5, data: { turn: 1, step: 1, callId: 'call-1', name: 'read', arguments: '{}' } },
      { type: 'tool/result', seq: 5, time: 6,
        data: { turn: 1, step: 1, callId: 'call-1', content: [{ type: 'text', text: 'full' }], isError: false },
        sourceEventSeqs: [4], surfaceOp: 'append' },
      { type: 'tool/result', seq: 6, time: 7,
        data: { turn: 1, step: 1, callId: 'call-1', content: [{ type: 'text', text: 'pruned' }], isError: false },
        sourceEventSeqs: [5], surfaceOp: { op: 'replace', start: 5, end: 5 } },
      { type: 'step/end', seq: 7, time: 8, data: { turn: 1, step: 1 } },
      { type: 'turn/end', seq: 8, time: 9, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`))
		events := ok(migrateLegacy(rows)).Events
		expectMatch(t, events[1].At("data"), js(`{ id: 'legacy-message:legacy:1', role: 'user' }`))
		expectMatch(t, events[3].At("data"), js(`{ message: { id: 'legacy-message:legacy:3', role: 'assistant' } }`))
		expectMatch(t, events[5].At("data"), js(`{ message: { id: 'legacy-message:legacy:5', role: 'user' } }`))
		expectMatch(t, events[6].At("data"), js(`{ message: { id: 'legacy-message:legacy:5', role: 'user' } }`))
	})

	t.Run("normalizes wrapped and flat steering plus every accepted old turn ending", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1, trigger: { kind: 'message' } } },
      { type: 'steering/message', seq: 1, time: 2, data: { turn: 1, message: {
        id: 'wrapped', role: 'user', content: [{ type: 'text', text: 'wrapped' }], source: { kind: 'user' },
      } }, surfaceOp: 'append' },
      { type: 'steering/message', seq: 2, time: 3,
        data: { turn: 1, content: [{ type: 'text', text: 'flat' }], source: { kind: 'user' } }, surfaceOp: 'append' },
      { type: 'turn/end', seq: 3, time: 4, data: { turn: 1, reason: { kind: 'completed' } } },
      { type: 'turn/start', seq: 4, time: 5, data: { turn: 2, trigger: { kind: 'retry' } } },
      { type: 'turn/end', seq: 5, time: 6,
        data: { turn: 2, reason: { kind: 'error', step: 1, failure: { message: 'provider', code: 'SERVER' } } } },
      { type: 'turn/start', seq: 6, time: 7, data: { turn: 3, trigger: { kind: 'message' } } },
      { type: 'turn/end', seq: 7, time: 8, data: { turn: 3, reason: { kind: 'aborted' } } },
      { type: 'turn/start', seq: 8, time: 9, data: { turn: 4, trigger: { kind: 'message' } } },
      { type: 'turn/end', seq: 9, time: 10, data: { turn: 4, reason: { kind: 'disposed' } } },
      { type: 'turn/start', seq: 10, time: 11, data: { turn: 5, trigger: { kind: 'message' } } },
      { type: 'turn/end', seq: 11, time: 12, data: { turn: 5, reason: { kind: 'error', step: 1, message: 'thrown' } } },
      { type: 'turn/start', seq: 12, time: 13, data: { turn: 6, trigger: { kind: 'message' } } },
      { type: 'turn/end', seq: 13, time: 14, data: { turn: 6, reason: { kind: 'error', step: 0, failure: {
        message: 'detailed', code: 'RATE_LIMIT', status: 429, providerRetryAfterMs: 1000, requestId: 'request-1',
      } } } },
      { type: 'turn/start', seq: 14, time: 15, data: { turn: 7, trigger: { kind: 'message' } } },
      { type: 'turn/end', seq: 15, time: 16,
        data: { turn: 7, reason: { kind: 'error', step: 0, message: 'coded', code: 'CODED' } } },
    ]`)
		events := ok(migrateLegacy(rows)).Events
		var starts []sf.Value
		for i := range 7 {
			starts = append(starts, sf.NewObject("turn", i+1))
		}
		expectEqual(t, eventsOfType(events, "turn/start"), starts)
		expectMatch(t, events[1], js(`{ type: 'user/message', data: { id: 'wrapped' } }`))
		expectMatch(t, events[2], js(`{ type: 'user/message', data: { id: 'legacy-message:legacy:2', role: 'user' } }`))
		wantEnds := arr(`[
      { turn: 1, reason: { kind: 'completed' } },
      { turn: 2, reason: { kind: 'error', error: { message: 'provider', code: 'SERVER' } } },
      { turn: 3, reason: { kind: 'aborted', reason: { kind: 'legacy' } } },
      { turn: 4, reason: { kind: 'aborted', reason: { kind: 'disposed' } } },
      { turn: 5, reason: { kind: 'error', error: { message: 'thrown', code: 'UNKNOWN' } } },
      { turn: 6, reason: { kind: 'error', error: {
        message: 'detailed', code: 'RATE_LIMIT', status: 429, providerRetryAfterMs: 1000, requestId: 'request-1',
      } } },
      { turn: 7, reason: { kind: 'error', error: { message: 'coded', code: 'CODED' } } },
    ]`)
		gotEnds := eventsOfType(events, "turn/end")
		expectEqual(t, gotEnds, wantEnds)
		// Normalized payloads are persisted by the v1 writer: exact key order.
		if sf.Stringify(gotEnds) != sf.Stringify(wantEnds) {
			t.Fatalf("key order:\n%s\n%s", sf.Stringify(gotEnds), sf.Stringify(wantEnds))
		}
	})

	for _, c := range []struct{ name, event string }{
		{"turn/start trigger", `{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1, trigger: null } }`},
		{"flat steering extra", `{ type: 'steering/message', seq: 0, time: 1, surfaceOp: 'append',
      data: { turn: 1, content: [], source: { kind: 'user' }, extra: true } }`},
		{"steering null", `{ type: 'steering/message', seq: 0, time: 1, surfaceOp: 'append', data: null }`},
		{"turn/end extra", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'completed', extra: true } } }`},
		{"turn/end null reason", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: null } }`},
		{"turn/end intermediate step", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, step: 1, reason: { kind: 'completed' } } }`},
		{"turn/end aborted extra", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'aborted', extra: true } } }`},
		{"turn/end disposed extra", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'disposed', extra: true } } }`},
		{"turn/end error negative step", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'error', step: -1, message: 'bad' } } }`},
		{"turn/end error numeric code", `{ type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'error', step: 0, message: 'bad', code: 1 } } }`},
	} {
		t.Run("refuses malformed legacy "+c.name, func(t *testing.T) {
			expectThrow(t, errOf(migrateLegacy(cat(js(c.event)))), `malformed|must be a JSON object|unexpected member|non-negative`)
		})
	}

	for _, c := range []struct{ typ, data string }{
		{"request/header-delta", `{ config: { model: 'legacy' } }`},
		{"mode/set", `{ mode: 'plan' }`},
	} {
		t.Run("classifies retired "+c.typ+" as unsupported migration", func(t *testing.T) {
			expectUnsupported(t, errOf(migrateLegacy(cat(sf.NewObject("type", c.typ, "seq", 0, "time", 1, "data", js(c.data))))))
		})
	}

	t.Run("classifies the retired request/header fallback reason as unsupported migration", func(t *testing.T) {
		expectUnsupported(t, errOf(migrateLegacy(arr(`[{
      type: 'request/header', seq: 0, time: 1,
      data: { header: { config: { model: 'legacy' } }, reason: 'fallback' },
    }]`))))
	})

	t.Run("leaves current message and turn-end variants unchanged inside the identity edge", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'user/message', seq: 1, time: 2, surfaceOp: 'append',
        data: { id: 'current', role: 'user', content: [{ type: 'text', text: 'x' }], source: { kind: 'user' } } },
      { type: 'turn/end', seq: 2, time: 3, data: { turn: 1, reason: { kind: 'aborted', reason: { kind: 'user' } } } },
      { type: 'turn/start', seq: 3, time: 4, data: { turn: 2 } },
      { type: 'turn/end', seq: 4, time: 5, data: { turn: 2, reason: { kind: 'error', error: { message: 'x', code: 'X' } } } },
    ]`)
		got := eventsValue(ok(migrateLegacy(rows)))
		expectEqual(t, got, rows)
		if sf.Stringify(got) != sf.Stringify(rows) {
			t.Fatal("identity edge changed key order")
		}
	})

	t.Run("refuses wrong-version headers and additional malformed legacy branches", func(t *testing.T) {
		expectThrow(t, errOf(SessionFormatV0ToV1.MigrateHeader(obj(`{
      version: 1, id: 'x', createdAt: 1, isSeeded: false, delegationDepth: 0,
    }`))), `expected format v0`)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'turn/start', seq: 0, time: 1, data: { turn: 0, trigger: { kind: 'message' } },
    }]`))), `malformed`)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'turn/end', seq: 0, time: 1,
      data: { turn: 1, reason: { kind: 'error', step: 0, failure: { message: 1, code: 'X' } } },
    }]`))), `malformed`)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'tool/result', seq: 0, time: 1, surfaceOp: 'append',
      data: { turn: 1, step: 0, callId: 1, content: [], isError: false },
    }]`))), ``)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'tool/result', seq: 0, time: 1, surfaceOp: 'append',
      data: { turn: 1, step: 0, callId: 'call', content: [] },
    }]`))), ``)
		events := ok(migrateLegacy(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'turn/end', seq: 1, time: 2, data: { turn: 1, reason: { kind: 'future-reason' } } },
    ]`))).Events
		expectMatch(t, events[1], js(`{ data: { reason: { kind: 'future-reason' } } }`))
	})

	t.Run("refuses a legacy replacement whose cited message has no imported identity", func(t *testing.T) {
		expectThrow(t, errOf(migrateLegacy(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'tool/result', seq: 1, time: 2,
        data: { turn: 1, step: 0, callId: 'call', content: [], isError: false },
        sourceEventSeqs: [0], surfaceOp: { op: 'replace', start: 0, end: 0 } },
    ]`))), `without identity`)
	})

	t.Run("normalizes the legacy request-header message prefix", func(t *testing.T) {
		events := ok(migrateLegacy(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'request/header', seq: 1, time: 2, data: {
        header: {
          config: { provider: 'mock', model: 'mock' },
          messagePrefix: [{ role: 'user', content: [{ type: 'text', text: 'obsolete' }] }],
        },
        reason: 'initial',
      } },
      { type: 'turn/end', seq: 2, time: 3, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`))).Events
		if events[1].At("data").(*sf.Object).At("header").(*sf.Object).Has("messagePrefix") {
			t.Fatal("header.messagePrefix retained")
		}
		expectThrow(t, errOf(migrateLegacy(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'request/header', seq: 1, time: 2, data: {
        header: { config: { provider: 'mock', model: 'mock' }, messagePrefix: 'bad' }, reason: 'initial',
      } },
    ]`))), `messagePrefix`)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'turn/end', seq: 0, time: 1, data: { turn: 0, reason: { kind: 'completed' } },
    }]`))), `malformed`)
		expectThrow(t, errOf(migrateLegacy(arr(`[{
      type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 1 } },
    }]`))), `malformed`)
	})

	t.Run("refuses invalid legacy relationship facts instead of rewriting them", func(t *testing.T) {
		turn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		human := js(`{ type: 'user/message', seq: 1, time: 2, surfaceOp: 'append', data: {
      id: 'human', role: 'user', content: [{ type: 'text', text: 'human' }], source: { kind: 'user' },
    } }`)
		expectThrow(t, errOf(migrateLegacy(cat(turn, human, js(`{
      type: 'user/message', seq: 2, time: 3, sourceEventSeqs: [1], surfaceOp: { op: 'replace', start: 1, end: 1 }, data: {
        id: 'compact', role: 'user', content: [{ type: 'text', text: 'summary' }],
        source: { kind: 'plugin', plugin: 'compact', compactionId: 'orphan' },
      },
    }`)))), `compaction checkpoint`)
		expectThrow(t, errOf(migrateLegacy(cat(turn, human, js(`{
      type: 'session/title', seq: 2, time: 3,
      data: { title: 'Pinned', messageSeqs: [1], source: { kind: 'user' } },
    }`)))), `empty exactly`)
	})
}
