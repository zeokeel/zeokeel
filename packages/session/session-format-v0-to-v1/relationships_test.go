// Port of DSH packages/session/session-format-v0-to-v1/tests/relationships.spec.ts.

package sessionformatv0tov1

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const relHeader = `{ type: 'session', version: 1, id: 'relationships', createdAt: 1, delegationDepth: 0 }`

func relUser(id string, source ...sf.Value) *sf.Object {
	var src sf.Value = obj(`{ kind: 'user' }`)
	if len(source) > 0 {
		src = source[0]
	}
	return sf.NewObject("id", id, "role", "user",
		"content", []sf.Value{sf.NewObject("type", "text", "text", id)}, "source", src)
}

// userEvent builds `{ type: 'user/message', seq, time, data: user(id), surfaceOp: 'append' }`.
func userEvent(seq, time int, data *sf.Object) *sf.Object {
	return sf.NewObject("type", "user/message", "seq", seq, "time", time, "data", data, "surfaceOp", "append")
}

func relDecode(rows []sf.Value, physicalHeader ...sf.Value) (*sf.Artifact, error) {
	var h sf.Value = js(relHeader)
	if len(physicalHeader) > 0 {
		h = physicalHeader[0]
	}
	return RestoreV1(h, rows, "")
}

func relV0Header() *sf.Object { return obj(relHeader).With("version", 0) }

func expectSameEvents(t *testing.T, a *sf.Artifact, err error, rows []sf.Value) {
	t.Helper()
	expectOK(t, err)
	expectEqual(t, eventsValue(a), rows)
	if sf.Stringify(eventsValue(a)) != sf.Stringify(rows) {
		t.Fatal("key order changed")
	}
}

func TestReleasedV1WholeArtifactRelationships(t *testing.T) {
	for _, c := range []struct {
		name string
		rows []sf.Value
	}{
		{"lone turn/end", arr(`[
      { type: 'turn/end', seq: 0, time: 1, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`)},
		{"orphan retry-started", arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'llm/retry-started', seq: 2, time: 3, data: { retryId: 'retry', turn: 1, step: 1, retry: 1 } },
    ]`)},
		{"title citing a turn marker", arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'session/title', seq: 1, time: 2, data: { title: 'Bad', messageSeqs: [0], source: { kind: 'fallback' } } },
    ]`)},
		{"compaction/end without start", arr(`[
      { type: 'compaction/end', seq: 0, time: 1, data: { compactionId: 'c', turn: null } },
    ]`)},
		{"PTC dispatch outside a turn", arr(`[
      { type: 'tool/code-dispatch-start', seq: 0, time: 1,
        data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: {} } },
    ]`)},
		{"surface replace without source-event references", cat(
			userEvent(0, 1, relUser("one")),
			sf.NewObject("type", "user/message", "seq", 1, "time", 2, "data", relUser("two"),
				"surfaceOp", obj(`{ op: 'replace', start: 0, end: 0 }`)),
		)},
		{"impossible session-reference statistics", cat(
			userEvent(0, 1, relUser("reference", obj(`{
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 'source', label: 'Source', capturedThroughSeq: null, compacted: false,
          originalMessages: 1, retainedMessages: 2, omittedMessages: 0, omittedBytes: 0,
          truncated: false, inputIndex: 0,
        }],
      }`))),
		)},
	} {
		t.Run("refuses "+c.name, func(t *testing.T) {
			expectThrow(t, errOf(relDecode(c.rows)), "")
		})
	}

	t.Run("refuses a relative restored cwd", func(t *testing.T) {
		expectThrow(t, errOf(relDecode(nil, obj(relHeader).With("cwd", "relative"))), `cwd must be absolute`)
	})

	t.Run("accepts complete core, retry, title, compaction, PTC, and replacement relationships", func(t *testing.T) {
		rows := cat(
			js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`),
			userEvent(1, 2, relUser("one")),
			arr(`[
      { type: 'step/start', seq: 2, time: 3, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 3, time: 4,
        data: { header: { config: { provider: 'mock', model: 'mock' } }, reason: 'initial' } },
      { type: 'llm/retry', seq: 4, time: 5, data: {
        retryId: 'retry', turn: 1, step: 1, provider: 'mock', mode: 'normal', policyKey: 'default',
        retry: 1, maxRetries: 2, delayMs: 1, failure: { message: 'retry', code: 'SERVER' } } },
      { type: 'llm/retry-started', seq: 5, time: 6, data: { retryId: 'retry', turn: 1, step: 1, retry: 1 } },
      { type: 'tool/code-dispatch-start', seq: 6, time: 7,
        data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: {} } },
      { type: 'tool/code-dispatch', seq: 7, time: 8, data: {
        rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: {},
        isError: false, content: [] } },
      { type: 'step/end', seq: 8, time: 9, data: { turn: 1, step: 1 } },
      { type: 'session/title', seq: 9, time: 10, data: { title: 'Title', messageSeqs: [1], source: { kind: 'fallback' } } },
      { type: 'compaction/start', seq: 10, time: 11, data: { compactionId: 'c', turn: 1 } },
      { type: 'compaction/end', seq: 11, time: 12, data: { compactionId: 'c', turn: 1, error: 'skipped' } },
    ]`),
			sf.NewObject("type", "user/message", "seq", 12, "time", 13, "data", relUser("replacement"),
				"sourceEventSeqs", js(`[1]`), "surfaceOp", obj(`{ op: 'replace', start: 1, end: 1 }`)),
			js(`{ type: 'turn/end', seq: 13, time: 14, data: { turn: 1, reason: { kind: 'completed' } } }`),
		)
		a, err := relDecode(rows)
		expectSameEvents(t, a, err, rows)
	})

	t.Run("accepts a compaction surface span whose sequence values descend", func(t *testing.T) {
		rows := cat(
			js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`),
			userEvent(1, 2, relUser("zero")),
			userEvent(2, 3, relUser("one")),
			userEvent(3, 4, relUser("two")),
			sf.NewObject("type", "user/message", "seq", 4, "time", 5, "data", relUser("prior checkpoint"),
				"sourceEventSeqs", js(`[1, 2]`), "surfaceOp", obj(`{ op: 'replace', start: 1, end: 2 }`)),
			arr(`[
      { type: 'compaction/start', seq: 5, time: 6, data: { compactionId: 'c', turn: 1 } },
      { type: 'compaction/summary', seq: 6, time: 7, data: {
        compactionId: 'c', summary: [{ type: 'text', text: 'summary' }],
        shadowedRange: { start: 4, end: 3 }, shadowedSeqs: [4, 3], shadowedTokenCount: 2,
        provider: 'p', model: 'm' } },
    ]`),
			sf.NewObject("type", "user/message", "seq", 7, "time", 8,
				"data", relUser("checkpoint", obj(`{ kind: 'plugin', plugin: 'compact', compactionId: 'c' }`)),
				"sourceEventSeqs", js(`[5, 6, 4, 3]`), "surfaceOp", obj(`{ op: 'replace', start: 4, end: 3 }`)),
			arr(`[
      { type: 'compaction/end', seq: 8, time: 9, data: { compactionId: 'c', turn: 1 } },
      { type: 'turn/end', seq: 9, time: 10, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`),
		)
		a, err := relDecode(rows)
		expectSameEvents(t, a, err, rows)
	})

	t.Run("keeps the latest request provider across later steps and turns", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3,
        data: { header: { config: { provider: 'mock', model: 'mock' } }, reason: 'initial' } },
      { type: 'step/end', seq: 3, time: 4, data: { turn: 1, step: 1 } },
      { type: 'turn/end', seq: 4, time: 5, data: { turn: 1, reason: { kind: 'completed' } } },
      { type: 'turn/start', seq: 5, time: 6, data: { turn: 2 } },
      { type: 'step/start', seq: 6, time: 7, data: { turn: 2, step: 1 } },
      { type: 'llm/retry', seq: 7, time: 8, data: {
        retryId: 'retry', turn: 2, step: 1, provider: 'mock', mode: 'normal', policyKey: 'default',
        retry: 1, maxRetries: 2, delayMs: 1, failure: { message: 'retry', code: 'SERVER' } } },
      { type: 'llm/retry-started', seq: 8, time: 9, data: { retryId: 'retry', turn: 2, step: 1, retry: 1 } },
      { type: 'step/end', seq: 9, time: 10, data: { turn: 2, step: 1 } },
      { type: 'turn/end', seq: 10, time: 11, data: { turn: 2, reason: { kind: 'completed' } } },
    ]`)
		a, err := relDecode(rows)
		expectSameEvents(t, a, err, rows)
	})

	t.Run("preserves merge-extensible nested union variants and ignorable current events", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'user/message', seq: 1, time: 2, surfaceOp: 'append', data: {
        id: 'plugin-message', role: 'user',
        content: [{ type: 'plugin/block', value: { nested: true } }],
        source: { kind: 'plugin/source', detail: 'opaque' } } },
      { type: 'step/start', seq: 2, time: 3, data: { turn: 1, step: 1 } },
      { type: 'assistant/chunk', seq: 3, time: 4,
        data: { turn: 1, step: 1, chunk: { type: 'finish', reason: { kind: 'plugin-finish', detail: 1 } } } },
      { type: 'step/end', seq: 4, time: 5, data: { turn: 1, step: 1 } },
      { type: 'turn/end', seq: 5, time: 6, data: { turn: 1, reason: { kind: 'plugin-turn', detail: 1 } } },
      { type: 'plugin/informational', seq: 6, time: 7, data: { value: 1 }, ignorable: true },
    ]`)
		a, err := relDecode(rows)
		expectSameEvents(t, a, err, rows)
		expectUnsupported(t, errOf(relDecode(arr(`[{ type: 'plugin/required', seq: 0, time: 1, data: {} }]`))))
		for _, data := range []sf.Value{"value", js(`[1]`), nil} {
			a := ok(relDecode(cat(sf.NewObject("type", "plugin/scalar", "seq", 0, "time", 1, "data", data, "ignorable", true))))
			expectEqual(t, a.Events[0].At("data"), data)
		}
	})

	t.Run("binds advertised, started, repaired, and resolved tool lifecycles", func(t *testing.T) {
		turnAndStep := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
    ]`)
		advertised := obj(`{
      type: 'assistant/message', seq: 2, time: 3, surfaceOp: 'append',
      data: { turn: 1, step: 1, message: {
        id: 'assistant-tools', role: 'assistant',
        content: [{ type: 'tool-call', id: 'a', name: 'read', arguments: '{}' }],
        source: { kind: 'model', provider: 'mock', model: 'mock' } } },
    }`)
		started := obj(`{ type: 'tool/call', seq: 3, time: 4, data: { turn: 1, step: 1, callId: 'a', name: 'read', arguments: '{}' } }`)
		result := func(seq int, ids ...string) *sf.Object {
			sourceID, blockID := "a", "a"
			if len(ids) > 0 {
				sourceID = ids[0]
			}
			if len(ids) > 1 {
				blockID = ids[1]
			}
			return sf.NewObject("type", "tool/result", "seq", seq, "time", seq+1, "surfaceOp", "append",
				"data", sf.NewObject("turn", 1, "step", 1, "message", sf.NewObject(
					"id", "result", "role", "user",
					"content", []sf.Value{sf.NewObject("type", "tool-result", "toolCallId", blockID, "content", []sf.Value{}, "isError", false)},
					"source", sf.NewObject("kind", "tool", "callId", sourceID))))
		}

		expectThrow(t, errOf(relDecode(cat(turnAndStep, advertised, withData(started, `{ name: 'write' }`)))), `advertised tool call`)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, started.With("seq", 2, "time", 3)))), `advertised tool call`)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, result(2)))), `no advertised tool lifecycle`)
		advData := advertised.At("data").(*sf.Object)
		advMessage := advData.At("message").(*sf.Object)
		repeated := advertised.With("data", advData.With("message", advMessage.With("content",
			cat(advMessage.At("content").([]sf.Value), js(`{ type: 'tool-call', id: 'a', name: 'read', arguments: '{}' }`)))))
		expectThrow(t, errOf(relDecode(cat(turnAndStep, repeated))), `repeats advertised tool call`)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, advertised, started, result(4, "b")))), `tool-result block|tool lifecycle`)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, advertised,
			js(`{ type: 'step/end', seq: 3, time: 4, data: { turn: 1, step: 1 } }`)))), `unresolved tool call`)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, advertised, started,
			js(`{ type: 'turn/end', seq: 4, time: 5, data: { turn: 1, reason: { kind: 'completed' } } }`)))), `open step|unresolved tool call`)
		a, err := relDecode(cat(turnAndStep, advertised))
		expectLen(t, a, err, 3)
		a, err = relDecode(cat(turnAndStep, advertised, started))
		expectLen(t, a, err, 4)
		a, err = relDecode(cat(turnAndStep, advertised, started, result(4)))
		expectLen(t, a, err, 5)

		synthetic := result(3).With("data", obj(`{
      turn: 1, step: 1,
      message: {
        id: 'interrupted-tool-result-a-3', role: 'user', content: [{
          type: 'tool-result', toolCallId: 'a', isError: true,
          content: [{
            type: 'text',
            text: 'The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed.',
          }],
        }],
        source: { kind: 'tool', callId: 'a' },
      },
      error: { name: 'ToolNotStartedError', code: 'TOOL_NOT_STARTED' },
    }`))
		a, err = relDecode(cat(turnAndStep, advertised, synthetic))
		expectLen(t, a, err, 4)
		expectThrow(t, errOf(relDecode(cat(turnAndStep, advertised,
			withData(synthetic, `{ error: { name: 'Other', code: 'TOOL_NOT_STARTED' } }`)))), `TOOL_NOT_STARTED repair`)
	})

	t.Run("enforces retry mode, failure, route, and policy-chain relationships", func(t *testing.T) {
		prefix := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3, data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } },
    ]`)
		base := obj(`{ type: 'llm/retry', seq: 3, time: 4, data: {
      retryId: 'r', turn: 1, step: 1, provider: 'p', mode: 'normal', policyKey: 'k', retry: 1,
      maxRetries: 2, delayMs: 1, failure: { message: 'x', code: 'X' } } }`)
		retry := func(overrides string) *sf.Object { return withData(base, overrides) }
		withoutMax := base.With("data", base.At("data").(*sf.Object).Without("maxRetries"))
		expectThrow(t, errOf(relDecode(cat(prefix, withoutMax))), "")
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ retry: 2, maxRetries: 1 }`)))), "")
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ turn: 2 }`)))), `current turn`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ provider: 'q' }`)))), `provider`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ failure: { message: 'x', code: 'X', status: 99 } }`)))), `status`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ delayMs: -0.5 }`)))), `non-negative`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ delayMs: 2_147_483_648 }`)))), `timer`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(`{ failure: { message: 'x', code: 'X', providerRetryAfterMs: 0 } }`)))), `positive`)
		a, err := relDecode(cat(prefix, retry(`{ delayMs: 1.5 }`)))
		expectLen(t, a, err, 4)
		a, err = relDecode(cat(prefix, retry(`{ failure: { message: 'x', code: 'X', providerRetryAfterMs: 1.5 } }`)))
		expectLen(t, a, err, 4)
	})

	t.Run("accepts a legacy retry scheduled immediately after its step closes", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3, data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } },
      { type: 'step/end', seq: 3, time: 4, data: { turn: 1, step: 1 } },
      { type: 'llm/retry', seq: 4, time: 5, data: {
        retryId: 'r', turn: 1, step: 1, provider: 'p', mode: 'normal', policyKey: 'k', retry: 1,
        maxRetries: 2, delayMs: 1, failure: { message: 'retry', code: 'SERVER' } } },
      { type: 'turn/end', seq: 5, time: 6, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`)
		a, err := relDecode(rows)
		expectLen(t, a, err, len(rows))
	})

	t.Run("enforces command pairing and authoritative source-event rules", func(t *testing.T) {
		expectThrow(t, errOf(relDecode(arr(`[{
      type: 'command/done', seq: 0, time: 1, data: { commandId: 'c', kind: 'success' } }]`))), `no prior command/run`)
		run := js(`{ type: 'command/run', seq: 0, time: 1, data: { commandId: 'c', name: 'x', source: { kind: 'user' } } }`)
		expectThrow(t, errOf(relDecode(cat(run, js(`{
      type: 'command/done', seq: 1, time: 2,
      data: { commandId: 'c', kind: 'error', text: 'x', sourceEventSeq: 0 } }`)))), `sourceEventSeq`)
		a, err := relDecode(cat(run, js(`{ type: 'command/done', seq: 1, time: 2, data: { commandId: 'c', kind: 'success' } }`)))
		expectLen(t, a, err, 2)
		expectThrow(t, errOf(relDecode(cat(run, js(`{
      type: 'command/done', seq: 1, time: 2,
      data: { commandId: 'c', kind: 'success', sourceEventSeq: 0 } }`)))), `sourceEventSeq`)
	})

	t.Run("enforces title source cardinality and exact auxiliary framing", func(t *testing.T) {
		prefix := cat(js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`), userEvent(1, 2, relUser("human")))
		expectThrow(t, errOf(relDecode(cat(prefix, js(`{
      type: 'session/title', seq: 2, time: 3,
      data: { title: 'bad', messageSeqs: [], source: { kind: 'fallback' } } }`)))), `empty exactly`)
		expectThrow(t, errOf(relDecode(cat(prefix, js(`{
      type: 'session/title', seq: 2, time: 3,
      data: { title: 'bad', messageSeqs: [1], source: { kind: 'user' } } }`)))), `empty exactly`)
		request := obj(`{ type: 'session/title-llm-request', seq: 2, time: 3, data: {
      titleProvider: 'p', messageSeqs: [1], route: { provider: 'p', model: 'm' }, system: 's',
      messages: null, maxTokens: 1 } }`)
		request = withData(request, `{ messages: [] }`)
		request = request.With("data", request.At("data").(*sf.Object).With("messages",
			[]sf.Value{relUser("unrelated", obj(`{ kind: 'plugin', plugin: 'dsh-session-title-llm' }`))}))
		expectThrow(t, errOf(relDecode(cat(prefix, request))), `do not represent`)
	})

	t.Run("validates own delivery ids while preserving inherited ancestor markers", func(t *testing.T) {
		marker := func(sessionID string, version int, seq int) *sf.Object {
			data := sf.NewObject("sessionId", sessionID)
			if version >= 0 {
				data.Set("sessionFormatVersion", version)
			}
			data.Set("throughSeq", 0)
			return sf.NewObject("type", "session-log-deepseek/delivery-accepted", "seq", seq, "time", seq+1, "data", data)
		}
		prefix := arr(`[{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }]`)
		expectThrow(t, errOf(relDecode(cat(prefix, marker("wrong", 1, 1)))), `wrong Session`)
		seeded := js(`{
      type: 'session', version: 1, id: 'child', createdAt: 1, parentSession: 'parent',
      seedLength: 2, delegationDepth: 1 }`)
		a, err := relDecode(cat(prefix, marker("ancestor-of-parent", 1, 1)), seeded)
		expectLen(t, a, err, 2)

		inertV0 := js(`{
      type: 'session-log-deepseek/delivery-accepted', seq: 1, time: 2,
      data: { sessionId: 9, sessionFormatVersion: 0, throughSeq: { futureCoordinate: true } } }`)
		decoded := ok(relDecode(cat(prefix, inertV0)))
		expectEqual(t, decoded.Events[1], inertV0)
		expectOK(t, AssertReleasedArtifactRelationships(decoded, ReleasedRelationshipExtensions{LegacyInterruptedTurnRestart: true}))
	})

	t.Run("validates versioned subagent descriptors by source/current policy", func(t *testing.T) {
		future := js(`{ type: 'subagent/descriptor', seq: 0, time: 1, data: { version: 4, future: true } }`)
		a, err := relDecode(cat(future))
		expectSameEvents(t, a, err, cat(future))
		expectUnsupported(t, errOf(RestoreV0ToV1(relV0Header(), cat(future), "")))
	})

	t.Run("enforces compaction ownership, summaries, turn boundaries, and surface spans", func(t *testing.T) {
		startTurn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		start := func(seq int, turn sf.Value) *sf.Object {
			return sf.NewObject("type", "compaction/start", "seq", seq, "time", seq+1,
				"data", sf.NewObject("compactionId", "c", "turn", turn))
		}
		end := func(seq int, data string) *sf.Object {
			return sf.NewObject("type", "compaction/end", "seq", seq, "time", seq+1,
				"data", merge(obj(`{ compactionId: 'c', turn: 1 }`), obj(data)))
		}
		summary := func(seq int) *sf.Object {
			return sf.NewObject("type", "compaction/summary", "seq", seq, "time", seq+1, "data", obj(`{
        compactionId: 'c', summary: [{ type: 'text', text: 'summary' }],
        shadowedRange: { start: 1, end: 1 }, shadowedSeqs: [1], shadowedTokenCount: 1,
        provider: 'p', model: 'm' }`))
		}
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, nil)))), `open turn`)
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, 1), start(2, 1)))), `overlaps`)
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, 1), end(2, `{ turn: 2, error: 'x' }`)))), `owner turn`)
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, 1), end(2, `{}`)))), `requires one summary`)
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, 1),
			js(`{ type: 'turn/end', seq: 2, time: 3, data: { turn: 1, reason: { kind: 'completed' } } }`)))), `crosses`)
		expectThrow(t, errOf(relDecode(cat(startTurn, start(1, 1),
			withData(summary(2), `{ shadowedRange: { start: 0, end: 0 }, shadowedSeqs: [0] }`)))), `surface span`)
		user1 := userEvent(1, 2, relUser("one"))
		expectThrow(t, errOf(relDecode(cat(startTurn, user1, start(2, 1), summary(3), summary(4)))), `repeats`)
		expectThrow(t, errOf(relDecode(cat(startTurn, js(`{
      type: 'compaction/prune', seq: 1, time: 2,
      data: { shadowedRange: { start: 0, end: 0 }, shadowedSeqs: [0], shadowedTokenCount: 1 } }`)))), `surface span`)
		expectThrow(t, errOf(relDecode(cat(startTurn, userEvent(1, 2, relUser("base")),
			sf.NewObject("type", "user/message", "seq", 2, "time", 3,
				"data", relUser("checkpoint").With("source", obj(`{ kind: 'plugin', plugin: 'compact', compactionId: 'missing' }`)),
				"sourceEventSeqs", js(`[1]`), "surfaceOp", obj(`{ op: 'replace', start: 1, end: 1 }`))))), "")
	})

	t.Run("requires each PTC settle to match exactly one start", func(t *testing.T) {
		turn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		start := obj(`{ type: 'tool/code-dispatch-start', seq: 1, time: 2,
      data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'a', arguments: { x: 1 } } }`)
		settle := func(seq int, overrides string) *sf.Object {
			return sf.NewObject("type", "tool/code-dispatch", "seq", seq, "time", seq+1, "data", merge(obj(`{
        rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'a', arguments: { x: 1 },
        isError: false, content: [] }`), obj(overrides)))
		}
		expectThrow(t, errOf(relDecode(cat(turn, start, settle(2, `{ name: 'b' }`)))), `does not match`)
		expectThrow(t, errOf(relDecode(cat(turn, start, settle(2, `{ arguments: { x: 2 } }`)))), `does not match`)
		expectThrow(t, errOf(relDecode(cat(turn, start, settle(2, `{}`), settle(3, `{}`)))), `unique start`)
		a, err := relDecode(cat(turn, start))
		expectLen(t, a, err, 2)
		arrayStart := withData(start, `{ subCallId: 'array', arguments: [1, { x: 2 }] }`)
		arraySettle := withData(settle(2, `{}`), `{ subCallId: 'array', arguments: [1, { x: 2 }] }`)
		a, err = relDecode(cat(turn, arrayStart, arraySettle))
		expectLen(t, a, err, 3)
		expectThrow(t, errOf(relDecode(cat(turn, arrayStart, withData(arraySettle, `{ arguments: [1, { x: 2 }, 3] }`)))), `does not match`)
	})

	t.Run("refuses a wrong own-session v0 delivery marker before the header bump", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'session-log-deepseek/delivery-accepted', seq: 1, time: 2, data: { sessionId: 'wrong', throughSeq: 0 } },
    ]`)
		expectThrow(t, errOf(RestoreV0ToV1(relV0Header(), rows, "")), `wrong Session`)
	})

	t.Run("accepts the released interrupted-turn restart sequence during v0 migration", func(t *testing.T) {
		rows := cat(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'step/end', seq: 2, time: 3, data: { turn: 1, step: 1 } },
    ]`), sf.NewObject("type", "agent/inbox/spliced", "seq", 3, "time", 4,
			"data", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{relUser("queued")})),
			arr(`[
      { type: 'turn/start', seq: 4, time: 5, data: { turn: 2 } },
      { type: 'turn/end', seq: 5, time: 6, data: { turn: 2, reason: { kind: 'completed' } } },
    ]`))
		a, err := RestoreV0ToV1(relV0Header(), rows, "")
		expectSameEvents(t, a, err, rows)
		mutated := make([]sf.Value, len(rows))
		for i, row := range rows {
			mutated[i] = row
			if sf.EventSeq(row.(*sf.Object)) == 3 {
				mutated[i] = withData(row, `{ inserted: [] }`)
			}
		}
		expectThrow(t, errOf(RestoreV0ToV1(relV0Header(), mutated, "")), `does not open expected turn`)
	})

	t.Run("accepts recoverable open tails for later interrupted-turn repair", func(t *testing.T) {
		rows := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3, data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } },
      { type: 'llm/retry', seq: 3, time: 4, data: {
        retryId: 'r', turn: 1, step: 1, provider: 'p', mode: 'normal', policyKey: 'k', retry: 1,
        maxRetries: 2, delayMs: 1, failure: { message: 'x', code: 'X' } } },
      { type: 'assistant/message', seq: 4, time: 5, surfaceOp: 'append', data: {
        turn: 1, step: 1, message: {
          id: 'tail-assistant', role: 'assistant',
          content: [{ type: 'tool-call', id: 'call', name: 'read', arguments: '{}' }],
          source: { kind: 'model', provider: 'p', model: 'm' } } } },
      { type: 'tool/call', seq: 5, time: 6, data: { turn: 1, step: 1, callId: 'call', name: 'read', arguments: '{}' } },
      { type: 'tool/code-dispatch-start', seq: 6, time: 7,
        data: { rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'read', arguments: {} } },
      { type: 'compaction/start', seq: 7, time: 8, data: { compactionId: 'c', turn: 1 } },
    ]`)
		a, err := RestoreV0ToV1(relV0Header(), rows, sf.RecoveryRecoverable)
		expectLen(t, a, err, len(rows))
	})

	t.Run("refuses invalid core openings, request placement, and replacement placement", func(t *testing.T) {
		expectThrow(t, errOf(relDecode(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'turn/start', seq: 1, time: 2, data: { turn: 2 } },
    ]`))), `expected turn`)
		expectThrow(t, errOf(relDecode(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 2 } },
    ]`))), `next step`)
		expectThrow(t, errOf(relDecode(arr(`[{
      type: 'request/header', seq: 0, time: 1,
      data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } }]`))), `outside an open turn`)
		expectThrow(t, errOf(relDecode(arr(`[{
      type: 'request/context', seq: 0, time: 1, data: { provider: 'p', model: 'm' } }]`))), `outside an open turn`)
		expectThrow(t, errOf(relDecode(arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'turn/end', seq: 2, time: 3, data: { turn: 1, reason: { kind: 'completed' } } },
    ]`))), `crosses an open step`)
		base := userEvent(0, 1, relUser("base"))
		replacement := js(`{
      type: 'tool/result', seq: 1, time: 2, sourceEventSeqs: [0],
      surfaceOp: { op: 'replace', start: 0, end: 0 },
      data: { turn: 1, step: 1, message: {
        id: 'r', role: 'user', content: [{ type: 'tool-result', toolCallId: 'c', content: [] }],
        source: { kind: 'tool', callId: 'c' } } } }`)
		expectThrow(t, errOf(relDecode(cat(base, replacement))), `outside an open turn`)
		expectThrow(t, errOf(relDecode(cat(base.Without("surfaceOp")))), `surfaceOp`)
		expectThrow(t, errOf(relDecode(cat(base,
			js(`{ type: 'feedback/record', seq: 1, time: 2, data: { text: 'log-only' } }`),
			sf.NewObject("type", "user/message", "seq", 2, "time", 3, "data", relUser("missing"),
				"sourceEventSeqs", js(`[1]`), "surfaceOp", obj(`{ op: 'replace', start: 1, end: 1 }`))))), `not on the current surface`)
	})

	t.Run("rejects PTC ancestry/root/start violations", func(t *testing.T) {
		turn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		start := func(seq int, overrides string) *sf.Object {
			return sf.NewObject("type", "tool/code-dispatch-start", "seq", seq, "time", seq+1, "data", merge(obj(
				`{ rootCallId: 'root', parentCallId: 'root', subCallId: 'sub', name: 'a', arguments: {} }`), obj(overrides)))
		}
		expectThrow(t, errOf(relDecode(cat(turn, start(1, `{ parentCallId: 'missing' }`)))), `parentCallId`)
		expectThrow(t, errOf(relDecode(cat(turn, start(1, `{}`), start(2, `{ rootCallId: 'other' }`)))), `rootCallId`)
		expectThrow(t, errOf(relDecode(cat(turn, start(1, `{}`), start(2, `{}`)))), `repeats subCallId`)
	})

	t.Run("rejects repeated retry starts and invalid retry chains", func(t *testing.T) {
		prefix := arr(`[
      { type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } },
      { type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 1 } },
      { type: 'request/header', seq: 2, time: 3, data: { header: { config: { provider: 'p', model: 'm' } }, reason: 'initial' } },
    ]`)
		retry := func(seq, attempt int, ids ...string) *sf.Object {
			retryID, policyKey := "r", "k"
			if len(ids) > 0 {
				retryID = ids[0]
			}
			if len(ids) > 1 {
				policyKey = ids[1]
			}
			return sf.NewObject("type", "llm/retry", "seq", seq, "time", seq+1, "data", sf.NewObject(
				"retryId", retryID, "turn", 1, "step", 1, "provider", "p", "mode", "normal", "policyKey", policyKey,
				"retry", attempt, "maxRetries", 3, "delayMs", 1, "failure", obj(`{ message: 'x', code: 'X' }`)))
		}
		started := func(seq int, step int) *sf.Object {
			return sf.NewObject("type", "llm/retry-started", "seq", seq, "time", seq+1,
				"data", sf.NewObject("retryId", "r", "turn", 1, "step", step, "retry", 1))
		}
		expectThrow(t, errOf(relDecode(cat(prefix, retry(3, 1), started(4, 2)))), `scheduled turn`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(3, 1), started(4, 1), started(5, 1)))), `repeats`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(3, 2)))), `retry 1`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(3, 1), retry(4, 2, "other")))), `preserve retryId`)
		expectThrow(t, errOf(relDecode(cat(prefix, retry(3, 1), retry(4, 1, "r", "other")))), `reuses retryId`)
		a, err := relDecode(cat(prefix, retry(3, 1), retry(4, 2)))
		expectLen(t, a, err, 5)
	})

	t.Run("rejects duplicate commands and clears inherited orphan compactions at end-seed", func(t *testing.T) {
		run := func(seq int) *sf.Object {
			return sf.NewObject("type", "command/run", "seq", seq, "time", seq+1,
				"data", obj(`{ commandId: 'c', name: 'x', source: { kind: 'user' } }`))
		}
		expectThrow(t, errOf(relDecode(cat(run(0), run(1)))), `repeats commandId`)
		rows := arr(`[
      { type: 'compaction/start', seq: 0, time: 1, data: { compactionId: 'c', turn: null } },
      { type: 'session/end-seed', seq: 1, time: 2, data: {} },
      { type: 'turn/start', seq: 2, time: 3, data: { turn: 1 } },
    ]`)
		a, err := relDecode(rows)
		expectSameEvents(t, a, err, rows)
		a, err = relDecode(arr(`[{ type: 'session/end-seed', seq: 0, time: 1, data: {} }]`))
		expectLen(t, a, err, 1)
	})

	t.Run("accepts exact title-LLM framing and rejects non-human citations", func(t *testing.T) {
		direct := userEvent(1, 2, relUser("human"))
		framed := "Generate the session title from this JSON array of human messages:\n" +
			sf.Stringify(arr(`[{ seq: 1, text: 'human' }]`))
		frame := func(id, text string) sf.Value {
			return sf.NewObject("id", id, "role", "user",
				"content", []sf.Value{sf.NewObject("type", "text", "text", text)},
				"source", obj(`{ kind: 'plugin', plugin: 'dsh-session-title-llm' }`))
		}
		request := obj(`{ type: 'session/title-llm-request', seq: 2, time: 3, data: {
      titleProvider: 'p', messageSeqs: [1], route: { provider: 'p', model: 'm' }, system: 's', maxTokens: 1,
      messages: [] } }`)
		request = request.With("data", request.At("data").(*sf.Object).With("messages", []sf.Value{frame("framed", framed)}))
		turn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		a, err := relDecode(cat(turn, direct, request))
		expectLen(t, a, err, 3)
		mixedHuman := js(`{ type: 'user/message', seq: 1, time: 2, surfaceOp: 'append', data: {
      id: 'mixed', role: 'user',
      content: [{ type: 'reasoning', text: 'hidden' }, { type: 'text', text: 'visible' }],
      source: { kind: 'user' } } }`)
		mixedFramed := "Generate the session title from this JSON array of human messages:\n" +
			sf.Stringify(arr(`[{ seq: 1, text: 'visible' }]`))
		mixedRequest := request.With("data", request.At("data").(*sf.Object).With("messages", []sf.Value{frame("mixed-frame", mixedFramed)}))
		a, err = relDecode(cat(turn, mixedHuman, mixedRequest))
		expectLen(t, a, err, 3)
		expectThrow(t, errOf(relDecode(cat(turn,
			userEvent(1, 2, relUser("plugin", obj(`{ kind: 'plugin', plugin: 'x' }`))),
			js(`{ type: 'session/title', seq: 2, time: 3, data: { title: 'x', messageSeqs: [1], source: { kind: 'fallback' } } }`)))), `human user`)
		expectThrow(t, errOf(relDecode(cat(turn, direct, withData(request, `{ messages: [] }`)))), `do not represent`)
	})

	t.Run("accepts turn-enclosed request context and refuses step work without an open step", func(t *testing.T) {
		turn := js(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`)
		a, err := relDecode(cat(turn, js(`{ type: 'request/context', seq: 1, time: 2, data: { provider: 'p', model: 'm' } }`)))
		expectLen(t, a, err, 2)
		expectThrow(t, errOf(relDecode(cat(turn, js(`{
      type: 'assistant/chunk', seq: 1, time: 2,
      data: { turn: 1, step: 1, chunk: { type: 'text-delta', index: 0, text: 'x' } } }`)))), `open turn and step`)
	})
}
