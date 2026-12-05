// Port of DSH packages/session/session-format-v0-to-v1/tests/migration.spec.ts.

package sessionformatv0tov1

import (
	"iter"
	"regexp"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type migrationStage struct{ stage sf.MigrationStage }

func createMigrationStage(t *testing.T, id string) *migrationStage {
	t.Helper()
	sourceHeader := sf.NewObject("version", 0, "id", id, "createdAt", 1, "isSeeded", false, "delegationDepth", 0)
	target := ok(SessionFormatV0ToV1.MigrateHeader(sourceHeader))
	stage := ok(SessionFormatV0ToV1.CreateStage(sf.MigrationStageInput{
		SourceHeader: sourceHeader, TargetHeader: target, SourceInheritedEventCount: sf.Count(0), SourceKind: "decoded",
	}))
	return &migrationStage{stage: stage}
}

func (m *migrationStage) transform(event sf.Value) ([]sf.Event, error) {
	context := &sf.EventCollector{}
	if err := m.stage.TransformEvent(event.(*sf.Object), context); err != nil {
		return nil, err
	}
	return context.Values, nil
}

type testRun struct {
	source sf.Event
}

func (r testRun) RunType() string { return "test-run" }
func (r testRun) FirstSeq() int   { return 0 }
func (r testRun) EventCount() int { return 1 }
func (r testRun) Expand() iter.Seq[sf.Event] {
	return func(yield func(sf.Event) bool) { yield(r.source) }
}

func TestReleasedSessionFormatV0ToV1(t *testing.T) {
	t.Run("changes only the version of a canonical decoded artifact", func(t *testing.T) {
		header := js(`{ type: 'session', version: 0, id: 'identity', createdAt: 1, cwd: '/work', delegationDepth: 0 }`)
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 2, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 3, data: { turn: 1, step: 1 } },
      { type: 'text-chunks', seq0: 2, time0: 4, data: { turn: 1, step: 1, index: 0, dt: [1, 1], texts: ['a', 'b', 'c'] } },
    ]`)
		migrated := ok(RestoreV0ToV1(header, rows, ""))
		want := js(`{
      header: { version: 1, id: 'identity', createdAt: 1, cwd: '/work', isSeeded: false, delegationDepth: 0 },
      inheritedEventCount: 0,
      events: [
        { type: 'turn/start', seq: 0, time: 2, data: { turn: 1 } },
        { type: 'step/start', seq: 1, time: 3, data: { turn: 1, step: 1 } },
        { type: 'assistant/chunk', seq: 2, time: 4, data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'a' } } },
        { type: 'assistant/chunk', seq: 3, time: 5, data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'b' } } },
        { type: 'assistant/chunk', seq: 4, time: 6, data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'c' } } },
      ],
    }`)
		expectEqual(t, artifactValue(migrated), want)
		// Exact key order as DSH writes it.
		if got := sf.Stringify(artifactValue(migrated)); got != sf.Stringify(want) {
			t.Fatalf("key order differs:\n%s\n%s", got, sf.Stringify(want))
		}
	})

	t.Run("expands an unrecognized compact run through the identity stage", func(t *testing.T) {
		sourceHeader := obj(`{ version: 0, id: 'generic-run', createdAt: 1, isSeeded: false, delegationDepth: 0 }`)
		stage := ok(SessionFormatV0ToV1.CreateStage(sf.MigrationStageInput{
			SourceHeader: sourceHeader, TargetHeader: ok(SessionFormatV0ToV1.MigrateHeader(sourceHeader)),
			SourceInheritedEventCount: sf.Count(0), SourceKind: "transformed",
		}))
		source := obj(`{ type: 'feedback/record', seq: 0, time: 2, data: { text: 'retained' } }`)
		output := &sf.EventCollector{}
		expectOK(t, stage.TransformRun(testRun{source: source}, output))
		expectEqual(t, output.Values[0], source)
		if len(output.Values) != 1 {
			t.Fatal(len(output.Values))
		}
	})

	t.Run("accepts an inherited delivery marker for its source generation", func(t *testing.T) {
		sourceHeader := obj(`{ version: 0, id: 'child', createdAt: 1, parentSession: 'parent', isSeeded: true, delegationDepth: 0 }`)
		stage := ok(SessionFormatV0ToV1.CreateStage(sf.MigrationStageInput{
			SourceHeader: sourceHeader, TargetHeader: ok(SessionFormatV0ToV1.MigrateHeader(sourceHeader)),
			SourceInheritedEventCount: sf.Count(2), SourceKind: "decoded",
		}))
		marker := obj(`{ type: 'session-log-deepseek/delivery-accepted', seq: 1, time: 2, data: { sessionId: 'parent', throughSeq: 0 } }`)
		output := &sf.EventCollector{}
		expectOK(t, stage.TransformEvent(marker, output))
		expectEqual(t, output.Values[0], marker)
	})

	t.Run("recovers only the complete row prefix and refuses a later committing turn end", func(t *testing.T) {
		header := js(`{ type: 'session', version: 0, id: 'recoverable', createdAt: 1, delegationDepth: 0 }`)
		prefix := arr(`[
      { type: 'turn/start', seq: 0, time: 2, data: { turn: 1 } },
      { type: 'turn/end', seq: 1, time: 3, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`)
		badRow := js(`{ type: 'text-chunks', seq0: 7, time0: 4, data: { turn: 2, step: 0, index: 0, dt: [1], texts: ['x', 'y'] } }`)
		recovered := ok(RestoreV0ToV1(header, cat(prefix, badRow), sf.RecoveryRecoverable))
		expected := ok(RestoreV0ToV1(header, prefix, ""))
		expectEqual(t, artifactValue(recovered), artifactValue(expected))
		expectThrow(t, errOf(RestoreV0ToV1(header, cat(prefix, badRow,
			js(`{ type: 'turn/end', seq: 2, time: 6, data: { turn: 2, reason: { kind: 'interrupted' } } }`)), sf.RecoveryRecoverable)), `seq gap`)
	})

	t.Run("requires canonical delegation depth and decodes source-event ranges without mutating source rows", func(t *testing.T) {
		incompleteHeader := obj(`{ type: 'session', version: 0, id: 'old', createdAt: 1 }`)
		header := incompleteHeader.With("delegationDepth", 0)
		sourceEventRow := obj(`{
      type: 'assistant/message', seq: 3, time: 5,
      data: { turn: 1, step: 1, message: { id: 'message', role: 'assistant', content: [], source: { kind: 'model', provider: 'test', model: 'test' } } },
      sourceEventSeqs: [[0, 2]], surfaceOp: 'append',
    }`)
		rows := cat(arr(`[
      { type: 'turn/start', seq: 0, time: 2, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 3, data: { turn: 1, step: 1 } },
      { type: 'assistant/chunk', seq: 2, time: 4, data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'x' } } },
    ]`), sourceEventRow)
		migrated := ok(RestoreV0ToV1(header, rows, ""))
		expectThrow(t, errOf(RestoreV0ToV1(incompleteHeader, rows, "")), `delegationDepth`)
		expectEqual(t, migrated.Header.At("delegationDepth"), 0.0)
		expectEqual(t, migrated.Events[3].At("sourceEventSeqs"), js(`[0, 1, 2]`))
		expectEqual(t, sourceEventRow.At("sourceEventSeqs"), js(`[[0, 2]]`))
		expectEqual(t, migrated.Header, js(`{ version: 1, id: 'old', createdAt: 1, isSeeded: false, delegationDepth: 0 }`))
	})

	t.Run("refuses v1-only generation fields in v0 and accepts them in v1", func(t *testing.T) {
		event := js(`{ type: 'session-log-deepseek/delivery-accepted', seq: 1, time: 2, data: { sessionId: 'delivery', throughSeq: 0, sessionFormatVersion: 1 } }`)
		prefix := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		v0 := obj(`{ type: 'session', version: 0, id: 'delivery', createdAt: 1, delegationDepth: 0 }`)
		v1 := v0.With("version", 1)
		expectThrow(t, errOf(RestoreV0ToV1(v0, cat(prefix, event), "")), `unexpected member "sessionFormatVersion"`)
		expectEqual(t, eventsValue(ok(RestoreV1(v1, cat(prefix, event), ""))), cat(prefix, event))
	})

	t.Run("does not synthesize over an explicitly invalid retry id", func(t *testing.T) {
		header := js(`{ type: 'session', version: 0, id: 'retry', createdAt: 1, delegationDepth: 0 }`)
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3, data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } },
      { type: 'llm/retry', seq: 3, time: 4, data: {
        retryId: null, turn: 1, step: 1, provider: 'p', mode: 'normal', policyKey: 'k',
        retry: 1, maxRetries: 1, delayMs: 0, failure: { message: 'retry', code: 'SERVER' },
      } },
    ]`)
		expectThrow(t, errOf(RestoreV0ToV1(header, rows, "")), `retryId`)

		transformer := createMigrationStage(t, "retry")
		retry := func(seq, attempt int) sf.Value {
			return sf.NewObject("type", "llm/retry", "seq", seq, "time", seq+1, "data", obj(`{
        turn: 1, step: 1, provider: 'p', mode: 'normal', policyKey: 'k', retry: 0,
        maxRetries: 2, delayMs: 0, failure: { message: 'retry', code: 'SERVER' } }`).With("retry", attempt))
		}
		out := ok(transformer.transform(retry(0, 1)))
		expectMatch(t, out[0].At("data"), js(`{ retryId: 'legacy-retry:retry:0' }`))
		out = ok(transformer.transform(retry(1, 2)))
		expectMatch(t, out[0].At("data"), js(`{ retryId: 'legacy-retry:retry:0' }`))
	})

	t.Run("normalizes legacy compaction names and assigns one deterministic id to the group", func(t *testing.T) {
		transformer := createMigrationStage(t, "compact")
		rows := arr(`[
      { type: 'compaction/start', seq: 0, time: 1, data: { turn: null } },
      { type: 'compaction/summary', seq: 1, time: 2, data: {
          summary: [{ type: 'text', text: 'summary' }], shadowedRange: { start: 0, end: 0 },
          shadowedSeqs: [0], shadowedTokenCount: 0, provider: 'p', model: 'm' } },
      { type: 'compaction/prune', seq: 2, time: 3, data: { shadowedRange: { start: 0, end: 0 }, shadowedSeqs: [0], shadowedTokenCount: 1 } },
      { type: 'user/message', seq: 3, time: 4,
        data: { id: 'checkpoint', role: 'user', content: [{ type: 'text', text: 'summary' }], source: { kind: 'plugin', plugin: 'compact' } },
        sourceEventSeqs: [0, 1], surfaceOp: { op: 'replace', start: 0, end: 0 } },
      { type: 'compaction/end', seq: 4, time: 5, data: { turn: null } },
    ]`)
		var migrated []sf.Value
		var ids []sf.Value
		for _, row := range rows {
			event := ok(transformer.transform(row))[0]
			migrated = append(migrated, event)
			data := event.At("data").(*sf.Object)
			if sf.EventType(event) == "user/message" {
				ids = append(ids, data.At("source").(*sf.Object).At("compactionId"))
			} else {
				ids = append(ids, data.At("compactionId"))
			}
		}
		id := "legacy-compaction:compact:0"
		if ids[0] != id || ids[1] != id || !sf.IsUndefined(ids[2]) || ids[3] != id || ids[4] != id {
			t.Fatalf("ids: %v", ids)
		}

		historicalTransformer := createMigrationStage(t, "compact")
		var historical []sf.Value
		for _, row := range rows {
			r := row.(*sf.Object)
			h := r.With("type", regexp.MustCompile(`^compaction/`).ReplaceAllString(sf.EventType(r), "compact/"))
			historical = append(historical, ok(historicalTransformer.transform(h))[0])
		}
		expectEqual(t, historical, migrated)

		reset := createMigrationStage(t, "compact")
		expectThrow(t, errOf(reset.transform(rows[0].(*sf.Object).With("data", obj(`{ turn: null, compactionId: null }`)))), `compactionId`)
		ok(reset.transform(rows[0]))
		out := ok(reset.transform(js(`{ type: 'feedback/record', seq: 1, time: 2, data: { text: 'kept' } }`)))
		if sf.EventType(out[0]) != "feedback/record" {
			t.Fatal("type")
		}
		ok(reset.transform(js(`{ type: 'session/end-seed', seq: 2, time: 3, data: {} }`)))
		expectThrow(t, errOf(reset.transform(rows[1].(*sf.Object).With("seq", 3))), `compactionId`)
	})

	t.Run("preserves a complete canonical multi-owner log except for header.version", func(t *testing.T) {
		physicalHeader := js(`{ type: 'session', version: 0, id: 'full-identity', createdAt: 1, cwd: '/work', delegationDepth: 0 }`)
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'user/message', seq: 1, time: 2, data: { id: 'human', role: 'user', content: [{ type: 'text', text: 'hello' }], source: { kind: 'user' } }, surfaceOp: 'append' },
      { type: 'step/start', seq: 2, time: 3, data: { turn: 1, step: 1 } },
      { type: 'assistant/chunk', seq: 3, time: 4, data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'hello' } } },
      { type: 'assistant/message', seq: 4, time: 5, sourceEventSeqs: [3], surfaceOp: 'append',
        data: { turn: 1, step: 1, message: { id: 'assistant', role: 'assistant', content: [
              { type: 'text', text: 'hello' },
              { type: 'tool-call', id: 'call', name: 'read', arguments: '{}' },
            ], source: { kind: 'model', provider: 'mock', model: 'mock' } } } },
      { type: 'tool/call', seq: 5, time: 6, data: { turn: 1, step: 1, callId: 'call', name: 'read', arguments: '{}' } },
      { type: 'tool/result', seq: 6, time: 7, sourceEventSeqs: [5], surfaceOp: 'append',
        data: { turn: 1, step: 1, message: { id: 'result', role: 'user',
            content: [{ type: 'tool-result', toolCallId: 'call', content: [{ type: 'text', text: 'ok' }], isError: false }],
            source: { kind: 'tool', callId: 'call' } }, meta: { opaque: { seq: 999 } } } },
      { type: 'tool/code-dispatch-start', seq: 7, time: 8,
        data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: { opaque: [1] } } },
      { type: 'tool/code-dispatch', seq: 8, time: 9,
        data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: { opaque: [1] }, isError: false, content: [] } },
      { type: 'step/end', seq: 9, time: 10, data: { turn: 1, step: 1 } },
      { type: 'session/title', seq: 10, time: 11, data: { title: 'Title', messageSeqs: [1], source: { kind: 'fallback' } } },
      { type: 'command/run', seq: 11, time: 12, data: { commandId: 'command', name: 'compact', source: { kind: 'user' } } },
      { type: 'feedback/record', seq: 12, time: 13, data: { text: 'feedback' } },
      { type: 'command/done', seq: 13, time: 14, data: { commandId: 'command', kind: 'success', sourceEventSeq: 12 } },
      { type: 'compaction/start', seq: 14, time: 15, data: { compactionId: 'compact', sourceCommandId: 'command', turn: 1 } },
      { type: 'compaction/summary', seq: 15, time: 16,
        data: { compactionId: 'compact', sourceCommandId: 'command', summary: [{ type: 'text', text: 'summary' }],
          shadowedRange: { start: 1, end: 6 }, shadowedSeqs: [1, 4, 6], shadowedTokenCount: 10,
          provider: 'mock', model: 'mock', rawOutput: [{ type: 'text', text: 'summary' }], llmStreamCall: true } },
      { type: 'user/message', seq: 16, time: 17, sourceEventSeqs: [1, 4, 6], surfaceOp: { op: 'replace', start: 1, end: 6 },
        data: { id: 'checkpoint', role: 'user', content: [{ type: 'text', text: 'summary' }],
          source: { kind: 'plugin', plugin: 'compact', compactionId: 'compact', sourceCommandId: 'command' } } },
      { type: 'compaction/end', seq: 17, time: 18, data: { compactionId: 'compact', sourceCommandId: 'command', turn: 1 } },
      { type: 'session-log-deepseek/delivery-accepted', seq: 18, time: 19, data: { sessionId: 'full-identity', throughSeq: 17 } },
      { type: 'turn/end', seq: 19, time: 20, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`)
		migrated := ok(RestoreV0ToV1(physicalHeader, rows, ""))
		want := sf.NewObject(
			"header", js(`{ version: 1, id: 'full-identity', createdAt: 1, cwd: '/work', isSeeded: false, delegationDepth: 0 }`),
			"inheritedEventCount", 0, "events", rows)
		expectEqual(t, artifactValue(migrated), want)
		if sf.Stringify(artifactValue(migrated)) != sf.Stringify(want) {
			t.Fatal("identity edge changed key order")
		}
	})

	t.Run("keeps the v1 physical codec vocabulary-neutral for current growth and a future source freeze", func(t *testing.T) {
		physicalHeader := js(`{ type: 'session', version: 1, id: 'ordinary-growth', createdAt: 1, delegationDepth: 0 }`)
		ordinary := js(`{ type: 'ordinary/post-v1', seq: 0, time: 1, data: { required: true } }`)
		decode := func(row sf.Value) *sf.Artifact {
			decoder := ok(ReleasedV1SessionFormatCodec.CreateDecoder(physicalHeader, sf.RecoveryStrict))
			events := &sf.EventCollector{}
			expectOK(t, decoder.DecodeRow(row, events))
			return &sf.Artifact{Header: decoder.Header(), InheritedEventCount: ok(decoder.Finish(events)), Events: events.Values}
		}
		decoded := decode(ordinary)
		expectEqual(t, eventsValue(decoded), cat(ordinary))
		for _, typ := range ReleasedV0EventTypes {
			if typ == "ordinary/post-v1" {
				t.Fatal("contains")
			}
		}
		generatedCurrentTypes := map[string]bool{"ordinary/post-v1": true}
		for _, typ := range ReleasedV0EventTypes {
			generatedCurrentTypes[typ] = true
		}
		ok(RestoreReleasedV1Artifact(decoded, generatedCurrentTypes))
		frozen := map[string]bool{}
		for k := range generatedCurrentTypes {
			frozen[k] = true
		}
		ok(RestoreReleasedV1Artifact(decoded, frozen))

		extended := decode(js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1, postReleaseMember: true } }`))
		expectEqual(t, eventsValue(extended), arr(`[{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1, postReleaseMember: true } }]`))
		ok(RestoreReleasedV1Artifact(extended, generatedCurrentTypes))
	})
}
