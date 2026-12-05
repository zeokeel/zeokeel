// Port of DSH packages/session/session-format-v0-to-v1/tests/validation.spec.ts.

package sessionformatv0tov1

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const (
	valV0Header       = `{ type: 'session', version: 0, id: 'validation', createdAt: 1, delegationDepth: 0 }`
	valV1Header       = `{ type: 'session', version: 1, id: 'validation', createdAt: 1, delegationDepth: 0 }`
	valTextBlock      = `{ type: 'text', text: 'text' }`
	valUserMessage    = `{ id: 'user-1', role: 'user', content: [{ type: 'text', text: 'text' }], source: { kind: 'user' } }`
	valAssistantMsg   = `{ id: 'assistant-1', role: 'assistant', content: [{ type: 'text', text: 'text' }], source: { kind: 'model', provider: 'mock', model: 'mock' } }`
	valToolMessage    = `{ id: 'tool-1', role: 'user', content: [{ type: 'tool-result', toolCallId: 'call-1', content: [{ type: 'text', text: 'text' }], isError: false }], source: { kind: 'tool', callId: 'call-1' } }`
	valPayloadsSource = `{
  'agent-preset/selected': { agentPreset: 'default' },
  'agent/inbox/spliced': { target: 'next-turn', start: 0, inserted: [USER] },
  'approval/asked': { id: 'approval-1', toolName: 'bash', callId: 'call-1', reason: 'needed' },
  'approval/decided': { id: 'approval-1', outcome: 'allowed-once' },
  'approval/policy': { policy: 'ask', source: 'delegation' },
  'assistant/chunk': { turn: 1, step: 0, chunk: { type: 'text-delta', index: 0, text: 'x' } },
  'assistant/message': { turn: 1, step: 0, message: ASSISTANT, usage: { inputTokens: 1, outputTokens: 1 } },
  'command/done': { commandId: 'command-1', kind: 'success', sourceEventSeq: 0 },
  'command/run': { commandId: 'command-1', name: 'compact', args: ' now', source: { kind: 'user' } },
  'compaction/end': { compactionId: 'compact-1', turn: null },
  'compaction/prune': { shadowedRange: { start: 0, end: 1 }, shadowedSeqs: [0, 1], shadowedTokenCount: 2 },
  'compaction/start': { compactionId: 'compact-1', turn: 1 },
  'compaction/summary': {
    compactionId: 'compact-1', summary: [TEXT],
    shadowedRange: { start: 0, end: 1 }, shadowedSeqs: [0, 1], shadowedTokenCount: 2,
    provider: 'mock', model: 'mock', rawOutput: [TEXT], llmStreamCall: true,
  },
  'feedback/record': { text: 'feedback' },
  'goal/change': {
    kind: 'goal/change', version: 1, operation: 'create',
    goal: { id: 'goal-1', revision: 1, objective: 'ship', phase: 'active', maxGoalRounds: 3 },
    roundsStarted: 0, createdAt: 1, updatedAt: 1,
  },
  'hook/invoked': { turn: 1, point: 'PreToolUse', dialect: 'claude-code', handlerId: 'hook-1' },
  'hook/result': { turn: 1, point: 'PreToolUse', handlerId: 'hook-1', decision: 'pass', durationMs: 1 },
  'llm/retry': {
    retryId: 'retry-1', turn: 1, step: 0, provider: 'mock', mode: 'normal', policyKey: 'default',
    retry: 1, maxRetries: 2, delayMs: 10, failure: { message: 'retry', code: 'SERVER' },
  },
  'llm/retry-started': { retryId: 'retry-1', turn: 1, step: 0, retry: 1 },
  'model/selection': { provider: 'mock', model: 'mock', reasoningEffort: 'high' },
  'permission/preset': { preset: 'default' },
  'plan/mode': { active: true },
  'request/context': { provider: 'mock', model: 'mock', contextWindow: 8192 },
  'request/header': {
    header: {
      config: { provider: 'mock', model: 'mock', reasoningEffort: 'high', maxTokens: 100 },
      adapterDefaults: { reasoningEffort: true, maxTokens: true },
      system: 'system',
      tools: [{ name: 'tool', description: 'Tool', parameters: { type: 'object' } }],
    },
    reason: 'initial',
  },
  'sandbox/mode': { mode: 'workspace-write', source: 'delegation' },
  'schedule/change': {
    version: 1, operation: 'create',
    schedule: { id: 'schedule-1', kind: 'after', prompt: 'remember', afterSeconds: 60, scheduledAt: '2026-08-31T00:00:00.000Z' },
  },
  'session-log-deepseek/delivery-accepted': { sessionId: 'validation', throughSeq: 0, sessionFormatVersion: 1 },
  'session/end-seed': {},
  'session/title': { title: 'Title', messageSeqs: [0], source: { kind: 'fallback' } },
  'session/title-llm-request': {
    titleProvider: 'title-1', messageSeqs: [0], route: { provider: 'mock', model: 'mock' },
    system: 'title', messages: [USER], maxTokens: 20,
  },
  'step/end': { turn: 1, step: 0 },
  'step/start': { turn: 1, step: 0 },
  'subagent/descriptor': {
    mode: 'continuable', version: 3, provider: 'in-process', label: 'child',
    agentProvider: 'mock', agentModel: 'mock', toolFilter: { allow: ['read'] },
  },
  'subagent/model-selection-policy': { allowedModels: [{ provider: 'mock', model: 'mock' }] },
  'team/member': {
    version: 1, teamId: 'team-1',
    member: { id: 'member-1', name: 'worker', description: 'work', provider: 'in-process', context: 'fresh', phase: 'active' },
  },
  'team/message/delivered': { version: 1, teamId: 'team-1', messageId: 'message-1', targetId: 'member-1' },
  'team/message/queued': {
    version: 1, teamId: 'team-1',
    message: {
      id: 'message-1', senderId: 'lead', senderName: 'lead', targetId: 'member-1',
      delivery: 'quiet', content: [TEXT],
    },
  },
  'team/task': {
    version: 1, teamId: 'team-1',
    task: {
      id: 'task-1', revision: 1, subject: 'subject', description: 'description', status: 'pending',
      blockedBy: [], writeScopes: ['/work'],
    },
  },
  'todo/write': { todos: [{ content: 'work', status: 'in_progress' }] },
  'tool-workflow/agent-end': { runId: 'run-1', seq: 1, outcome: 'completed' },
  'tool-workflow/agent-start': { runId: 'run-1', seq: 1, label: 'worker', phase: 'build', childId: 'child-1' },
  'tool-workflow/run-end': { runId: 'run-1', stopReason: 'completed' },
  'tool-workflow/run-start': { runId: 'run-1', name: 'workflow' },
  'tool/call': { turn: 1, step: 0, callId: 'call-1', name: 'read', arguments: '{}' },
  'tool/code-dispatch': {
    rootCallId: 'root', parentCallId: 'parent', subCallId: 'sub', name: 'read', arguments: { path: '/work' },
    isError: false, content: [TEXT],
  },
  'tool/code-dispatch-start': {
    rootCallId: 'root', parentCallId: 'parent', subCallId: 'sub', name: 'read', arguments: { path: '/work' },
  },
  'tool/result': { turn: 1, step: 0, message: TOOL, error: { name: 'Error', code: 'FAILED' }, meta: { seq: 999 } },
  'turn/end': { turn: 1, reason: { kind: 'completed' } },
  'turn/start': { turn: 1 },
  'user/message': USER,
  'web/deepseek-search-llm-request': {
    endpoint: 'https://example.test/messages', apiVersion: '2023-06-01',
    body: {
      model: 'deepseek-chat', max_tokens: 100,
      messages: [{ role: 'user', content: [{ type: 'text', text: 'search' }] }],
      tools: [{ type: 'web_search_20250305', name: 'web_search', max_uses: 1 }],
    },
  },
}`
)

// vjs expands the shared fixture placeholders (USER, ASSISTANT, TOOL, TEXT) and parses.
func vjs(src string) sf.Value {
	return js(strings.NewReplacer("USER", valUserMessage, "ASSISTANT", valAssistantMsg,
		"TOOL", valToolMessage, "TEXT", valTextBlock).Replace(src))
}

func vobj(src string) *sf.Object { return vjs(src).(*sf.Object) }

var validPayloads = vobj(valPayloadsSource)

func validPayload(typ string) *sf.Object { return clone(validPayloads.At(typ)).(*sf.Object) }

func assertPayload(typ string, data sf.Value) error {
	return AssertReleasedEventPayload(sf.NewObject("type", typ, "seq", 3, "time", 4, "data", data), 1)
}

func v1Artifact(typ string, data sf.Value) *sf.Artifact {
	event := sf.NewObject("type", typ, "seq", 3, "time", 4, "data", data)
	if typ == "user/message" || typ == "assistant/message" || typ == "tool/result" {
		event.Set("surfaceOp", "append")
	}
	return &sf.Artifact{
		Header:              obj(`{ version: 1, id: 'validation', createdAt: 1, isSeeded: false, delegationDepth: 0 }`),
		InheritedEventCount: 0,
		Events: []sf.Event{
			obj(`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 } }`),
			obj(`{ type: 'step/start', seq: 1, time: 2, data: { turn: 1, step: 0 } }`),
			obj(`{ type: 'step/end', seq: 2, time: 3, data: { turn: 1, step: 0 } }`),
			event,
		},
	}
}

type leafMutation struct {
	path  []string
	value sf.Value
}

func invalidLeafMutations(typ string, value sf.Value, path []string) []leafMutation {
	opaque := len(path) > 0 && slices.Contains(ReleasedV0EventDispositions[typ].Opaque, path[0])
	if len(path) > 0 && (path[len(path)-1] == "replayState" || path[len(path)-1] == "parameters") {
		opaque = true
	}
	if opaque {
		return nil
	}
	var replacement sf.Value
	switch value.(type) {
	case nil:
		replacement = false
	case string:
		replacement = 1.0
	case float64, bool:
		replacement = "invalid"
	case []sf.Value:
		replacement = sf.NewObject()
	default:
		replacement = []sf.Value{}
	}
	var mutations []leafMutation
	if len(path) > 0 {
		mutations = append(mutations, leafMutation{path: path, value: replacement})
	}
	switch x := value.(type) {
	case []sf.Value:
		for index, member := range x {
			mutations = append(mutations, invalidLeafMutations(typ, member, append(slices.Clone(path), strconv.Itoa(index)))...)
		}
	case *sf.Object:
		for _, key := range x.Keys() {
			mutations = append(mutations, invalidLeafMutations(typ, x.At(key), append(slices.Clone(path), key))...)
		}
	}
	return mutations
}

func replaceAtPath(value sf.Value, path []string, replacement sf.Value) sf.Value {
	copy := clone(value)
	current := copy
	set := func(container sf.Value, key string, v sf.Value) {
		switch c := container.(type) {
		case *sf.Object:
			c.Set(key, v)
		case []sf.Value:
			i, _ := strconv.Atoi(key)
			c[i] = v
		}
	}
	get := func(container sf.Value, key string) sf.Value {
		switch c := container.(type) {
		case *sf.Object:
			return c.At(key)
		case []sf.Value:
			i, _ := strconv.Atoi(key)
			return c[i]
		}
		return nil
	}
	for _, key := range path[:len(path)-1] {
		current = get(current, key)
	}
	set(current, path[len(path)-1], replacement)
	return copy
}

func TestReleasedV0EventTypesOrder(t *testing.T) {
	// Expected order computed with node:
	//   keys.sort((left, right) => left.localeCompare(right, 'en'))
	// over the 51 literal keys of the released-v0 disposition table.
	want := []string{
		"agent-preset/selected",
		"agent/inbox/spliced",
		"approval/asked",
		"approval/decided",
		"approval/policy",
		"assistant/chunk",
		"assistant/message",
		"command/done",
		"command/run",
		"compaction/end",
		"compaction/prune",
		"compaction/start",
		"compaction/summary",
		"feedback/record",
		"goal/change",
		"hook/invoked",
		"hook/result",
		"llm/retry",
		"llm/retry-started",
		"model/selection",
		"permission/preset",
		"plan/mode",
		"request/context",
		"request/header",
		"sandbox/mode",
		"schedule/change",
		"session-log-deepseek/delivery-accepted",
		"session/end-seed",
		"session/title",
		"session/title-llm-request",
		"step/end",
		"step/start",
		"subagent/descriptor",
		"subagent/model-selection-policy",
		"team/member",
		"team/message/delivered",
		"team/message/queued",
		"team/task",
		"todo/write",
		"tool-workflow/agent-end",
		"tool-workflow/agent-start",
		"tool-workflow/run-end",
		"tool-workflow/run-start",
		"tool/call",
		"tool/code-dispatch",
		"tool/code-dispatch-start",
		"tool/result",
		"turn/end",
		"turn/start",
		"user/message",
		"web/deepseek-search-llm-request",
	}
	if !slices.Equal(ReleasedV0EventTypes, want) {
		t.Fatalf("ReleasedV0EventTypes order:\n got %q\nwant %q", ReleasedV0EventTypes, want)
	}
}

func TestReleasedEventAndPayloadInventory(t *testing.T) {
	t.Run("has an executable valid fixture for every frozen released-v0 event type", func(t *testing.T) {
		keys := validPayloads.Keys()
		sort.Strings(keys)
		types := slices.Clone(ReleasedV0EventTypes)
		sort.Strings(types)
		if !slices.Equal(keys, types) {
			t.Fatalf("fixture keys %q\n types %q", keys, types)
		}
		if len(ReleasedV0EventTypes) != 51 {
			t.Fatal(len(ReleasedV0EventTypes))
		}
		// KNOWN_SESSION_EVENT_TYPES is @deepseek-ai/dsh-session
		// (packages/core/session): the released-v0 inventory differs exactly for
		// the three pre-rename code-execution types.
		var unknown []string
		for _, typ := range ReleasedV0EventTypes {
			if !session.KnownSessionEventTypes[typ] {
				unknown = append(unknown, typ)
			}
		}
		sort.Strings(unknown)
		want := []string{"assistant/chunk", "tool/code-dispatch", "tool/code-dispatch-start"}
		if !slices.Equal(unknown, want) {
			t.Fatalf("types unknown to dsh-session: got %q want %q", unknown, want)
		}
		for _, typ := range []string{"tool/ptc-dispatch", "tool/ptc-dispatch-start"} {
			if !session.KnownSessionEventTypes[typ] {
				t.Fatalf("dsh-session must know %s", typ)
			}
		}
		for _, typ := range validPayloads.Keys() {
			expectOK(t, assertPayload(typ, validPayloads.At(typ)), typ)
		}
	})

	t.Run("refuses an unexpected member on every known payload", func(t *testing.T) {
		for _, typ := range validPayloads.Keys() {
			changed := validPayloads.At(typ).(*sf.Object).With("unexpected", true)
			expectThrow(t, assertPayload(typ, changed), `unexpected member`, typ)
		}
	})

	t.Run("refuses nested schema drift across core and owner payload families", func(t *testing.T) {
		cases := []struct {
			typ  string
			data sf.Value
		}{
			{"assistant/message", validPayload("assistant/message").With("message",
				vobj(`ASSISTANT`).With("content", vjs(`[{ type: 'text', text: 'text', extra: true }]`)))},
			{"llm/retry", validPayload("llm/retry").With("failure", js(`{ message: 'bad', code: 'BAD', extra: true }`))},
			{"request/header", validPayload("request/header").With("header", js(`{ config: { provider: 'mock', model: 'mock', extra: true } }`))},
			{"schedule/change", js(`{
        version: 1, operation: 'create',
        schedule: { id: 'x', kind: 'at', prompt: 'x', scheduledAt: '2026-08-31T00:00:00.000Z', extra: true } }`)},
			{"goal/change", validPayload("goal/change").With("goal",
				js(`{ id: 'g', revision: 1, objective: 'x', phase: 'active', maxGoalRounds: 1, extra: true }`))},
			{"team/task", validPayload("team/task").With("task", js(`{
        id: 'task-1', revision: 1, subject: 'x', description: 'x', status: 'pending',
        blockedBy: [], writeScopes: [], extra: true }`))},
			{"todo/write", js(`{ todos: [{ content: 'x', status: 'pending', extra: true }] }`)},
			{"web/deepseek-search-llm-request", validPayload("web/deepseek-search-llm-request").With("body",
				js(`{ model: 'x', max_tokens: 1, messages: [], tools: [], extra: true }`))},
		}
		for index, c := range cases {
			expectThrow(t, assertPayload(c.typ, c.data), "", fmt.Sprintf("%s-%d", c.typ, index))
		}
	})

	t.Run("refuses type corruption at every non-opaque nested member in the frozen fixture inventory", func(t *testing.T) {
		mutations := 0
		for _, typ := range validPayloads.Keys() {
			data := validPayloads.At(typ)
			for _, mutation := range invalidLeafMutations(typ, data, nil) {
				changed := replaceAtPath(data, mutation.path, mutation.value)
				expectThrow(t, assertPayload(typ, changed), "", typ+"."+strings.Join(mutation.path, "."))
				mutations++
			}
		}
		t.Logf("%d mutations", mutations)
		if mutations <= 250 {
			t.Fatalf("only %d mutations", mutations)
		}
	})

	t.Run("allows explicit opaque tool metadata and PTC arguments losslessly", func(t *testing.T) {
		for _, typ := range []string{"tool/result", "tool/code-dispatch", "tool/code-dispatch-start"} {
			data := validPayload(typ)
			expectOK(t, assertPayload(typ, data), typ)
			expectEqual(t, data, validPayloads.At(typ))
		}
	})

	t.Run("refuses opaque members that are not lossless JSON without snapshotting them", func(t *testing.T) {
		// DSH uses `meta: { value: undefined }`; a Go object cannot hold
		// undefined, so a non-JSON Go value stands in for it.
		data := validPayload("tool/result").With("meta", sf.NewObject("value", struct{}{}))
		expectThrow(t, assertPayload("tool/result", data), `opaque meta is not lossless JSON`)
	})

	for _, c := range []struct{ name, typ, data string }{
		{"user/message content block", "user/message", `{ id: 'user-1', role: 'user',
      content: [{ type: 'future-block', private: { preserved: true } }], source: { kind: 'user' } }`},
		{"user/message source", "user/message", `{ id: 'user-1', role: 'user', content: [TEXT],
      source: { kind: 'future-source', private: { preserved: true } } }`},
		{"assistant finish reason", "assistant/chunk", `{ turn: 1, step: 0,
      chunk: { type: 'finish', reason: { kind: 'future-reason', private: { preserved: true } } } }`},
		{"turn/end reason", "turn/end", `{ turn: 1, reason: { kind: 'future-reason', private: { preserved: true } } }`},
	} {
		t.Run("preserves an unknown merge-extensible "+c.name+" arm", func(t *testing.T) {
			expectOK(t, assertPayload(c.typ, vjs(c.data)))
		})
	}

	t.Run("refuses unknown v0 events even when the envelope marks them ignorable", func(t *testing.T) {
		row := js(`{ type: 'plugin/unknown', seq: 0, time: 1, data: {}, ignorable: true }`)
		expectThrow(t, errOf(RestoreV0ToV1(js(valV0Header), cat(row), "")), `unknown historical event.*refuses.*ignorable`)
	})

	t.Run("exercises each released test validation policy", func(t *testing.T) {
		artifact := func(version int, events string) *sf.Artifact {
			var evs []sf.Event
			for _, e := range arr(events) {
				evs = append(evs, e.(*sf.Object))
			}
			return &sf.Artifact{
				Header: sf.NewObject("version", version, "id", "validation", "createdAt", 1, "isSeeded", false, "delegationDepth", 0),
				Events: evs,
			}
		}
		v0 := artifact(0, `[]`)
		v1 := artifact(1, `[]`)
		forwardCompatible := artifact(1, `[{ type: 'plugin/future', seq: 0, time: 1, data: {}, ignorable: true }]`)

		expectOK(t, AssertReleasedV0SourceArtifact(v0))
		expectOK(t, AssertNormalizedReleasedV0Artifact(artifact(0, `[{ type: 'feedback/record', seq: 0, time: 1, data: { text: 'retained' } }]`)))
		expectOK(t, AssertReleasedV1MigrationSource(v1))
		expectOK(t, AssertReleasedV1MigrationSource(forwardCompatible))
		expectOK(t, AssertReleasedV1PhysicalArtifact(v1))
		expectOK(t, AssertReleasedV0SourceArtifact(artifact(0, `[{
      type: 'steering/message', seq: 0, time: 1, surfaceOp: 'append',
      data: { turn: 1, content: [], source: { kind: 'user' } } }]`)))
		expectOK(t, AssertReleasedV0SourceArtifact(artifact(0, `[{ type: 'compact/start', seq: 0, time: 1, data: { turn: null } }]`)))
		expectThrow(t, AssertReleasedV0SourceArtifact(artifact(0, `[{ type: 'plugin/unknown', seq: 0, time: 1, data: {}, ignorable: true }]`)),
			`unknown historical event`)
	})

	t.Run("permits empty Assistant source-event references only under the released-v1 policy", func(t *testing.T) {
		assistant := obj(`{ type: 'assistant/message', seq: 1, time: 2, data: {}, sourceEventSeqs: [], surfaceOp: 'append' }`)
		expectOK(t, AssertReleasedSurfaceMetadata(assistant, 1, "assistant/message", "allow-empty-assistant"))
		expectThrow(t, AssertReleasedSurfaceMetadata(assistant, 1, "assistant/message", "forbid-assistant"), `obsolete chunk references`)
	})

	t.Run("keeps capturedFormatVersion v1-only inside session-reference sources", func(t *testing.T) {
		event := vjs(`{ type: 'user/message', seq: 0, time: 1, surfaceOp: 'append', data: {
      id: 'reference', role: 'user', content: [TEXT],
      source: {
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 'source', label: 'Source', capturedFormatVersion: 1, capturedThroughSeq: 0,
          compacted: false, originalMessages: 1, retainedMessages: 1, omittedMessages: 0,
          omittedBytes: 0, truncated: false, inputIndex: 0,
        }],
      } } }`)
		expectThrow(t, errOf(RestoreV0ToV1(js(valV0Header), cat(event), "")), `capturedFormatVersion`)
		expectEqual(t, eventsValue(ok(RestoreV1(js(valV1Header), cat(event), ""))), cat(event))
	})

	descriptor := func(data sf.Value) sf.Value {
		return sf.NewObject("type", "subagent/descriptor", "seq", 0, "time", 1, "data", data)
	}

	for _, data := range []string{
		`{ version: 1, provider: 'spawn', label: 'old child' }`,
		`{ version: 1, provider: 'p', label: '', agentProvider: 'p', persona: 'x', toolFilter: { allow: ['read'] } }`,
		`{ version: 2, mode: 'one-shot', provider: 'p', label: 'child' }`,
		`{ version: 2, mode: 'continuable', provider: 'p', label: 'child', agentProvider: 'p', agentModel: 'm' }`,
		`{ version: 2, mode: 'continuable', provider: 'p', label: '', agentModel: 'm', toolFilter: { deny: [''] } }`,
		`{ version: 3, mode: 'continuable', provider: 'p', label: 'child', agentReasoningEffort: 'high' }`,
	} {
		t.Run("migrates format v0 subagent descriptor "+sf.Stringify(js(data))+" unchanged", func(t *testing.T) {
			got := eventsValue(ok(RestoreV0ToV1(js(valV0Header), cat(descriptor(js(data))), "")))
			expectEqual(t, got, cat(descriptor(js(data))))
		})
	}

	for _, c := range []struct{ data, message string }{
		{`{ version: 1, mode: 'continuable', provider: 'p', label: 'child' }`, `unexpected member "mode"`},
		{`{ version: 1, provider: 'p' }`, `lacks required member "label"`},
		{`{ version: 1, provider: 'p', label: 'child', agentReasoningEffort: 'high' }`, `unexpected member "agentReasoningEffort"`},
		{`{ version: 2, mode: 'continuable', provider: 'p', label: 'child', agentReasoningEffort: 'high' }`, `unexpected member "agentReasoningEffort"`},
		{`{ version: 2, mode: 'one-shot', provider: 'p', persona: 'x' }`, `unexpected member "persona"`},
		{`{ version: 3, mode: 'continuable', provider: 'p', label: 'child', agentModel: 'm' }`, `agentProvider and agentModel must be paired`},
	} {
		t.Run("refuses format v0 subagent descriptor "+sf.Stringify(js(c.data))+" as malformed", func(t *testing.T) {
			err := errOf(RestoreV0ToV1(js(valV0Header), cat(descriptor(js(c.data))), ""))
			expectThrow(t, err, regexp.QuoteMeta(c.message))
			if regexp.MustCompile(`unsupported descriptor version`).MatchString(err.Error()) {
				t.Fatalf("unexpected unsupported-version refusal: %v", err)
			}
		})
	}

	t.Run("accepts every released nested union variant and optional member", func(t *testing.T) {
		sources := arr(`[
      { kind: 'user', rpcId: 'rpc-1', clientTimeZone: 'Asia/Shanghai' },
      { kind: 'plugin', plugin: 'plain' },
      { kind: 'plugin', plugin: 'instructions', form: 'instructions' },
      { kind: 'plugin', plugin: 'catalog', form: 'catalog' },
      { kind: 'plugin', plugin: 'snapshot', form: 'snapshot', sections: [{ name: 'one', text: 'value' }] },
      { kind: 'plugin', plugin: 'notice', form: 'notice', summary: 'notice' },
      { kind: 'plugin', plugin: 'relay', form: 'relay' },
      { kind: 'plugin', plugin: 'recall', form: 'recall' },
      { kind: 'plugin', plugin: 'compact', compactionId: 'compact-1', sourceCommandId: 'command-1' },
      { kind: 'model', provider: 'mock', model: 'mock', replayState: { private: true } },
      { kind: 'tool', callId: 'call-1' },
      {
        kind: 'agent-instructions', form: 'instructions', baseline: true, baselineIdentity: 'base',
        changes: [
          { action: 'set', scope: '.', path: 'AGENTS.md', digest: 'one' },
          { action: 'replace', scope: 'src', path: 'src/AGENTS.md' },
          { action: 'remove', scope: 'old', path: 'old/AGENTS.md' },
        ],
      },
      { kind: 'agent-instructions', form: 'instructions', changes: [] },
      {
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 'source', label: 'Source', capturedFormatVersion: 1, capturedThroughSeq: null,
          compacted: true, originalMessages: 2, retainedMessages: 1, omittedMessages: 1,
          omittedBytes: 20, truncated: true, inputIndex: 0,
        }],
      },
      {
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 'source-without-version', label: 'Source', capturedThroughSeq: 0,
          compacted: false, originalMessages: 1, retainedMessages: 1, omittedMessages: 0,
          omittedBytes: 0, truncated: false, inputIndex: 0,
        }],
      },
      { kind: 'team-message', teamId: 'team', messageId: 'message', senderId: 'sender', senderName: 'Sender' },
      { kind: 'goal', goalId: 'goal', revision: 1, round: 1 },
      { kind: 'skill-invocation', name: 'skill', form: 'instructions' },
      { kind: 'skill-catalog', form: 'catalog', update: true, entries: [{ name: 'skill', description: 'Skill' }] },
      { kind: 'skill-catalog', form: 'catalog', entries: [] },
      { kind: 'coordinator', form: 'relay', senderSessionId: 'parent' },
      { kind: 'subagent-report', form: 'relay', senderSessionId: 'child' },
      { kind: 'subagent-settled', form: 'notice', summary: 'settled', senderSessionId: 'child' },
      {
        kind: 'webhook', provider: 'github', source: 'repo', deliveryId: 'delivery', ruleId: 'rule',
        form: 'notice', summary: 'push',
      },
    ]`)
		for index, source := range sources {
			message := sf.NewObject("id", fmt.Sprintf("source-%d", index), "role", "user",
				"content", []sf.Value{js(valTextBlock)}, "source", source)
			expectOK(t, assertPayload("user/message", message), sf.Stringify(source))
		}

		blocks := vjs(`[
      { type: 'reasoning', text: 'reasoning' },
      { type: 'image', attachment: {
        attachmentId: 'image', mediaType: 'image/png', bytes: 10, width: 2, height: 2, name: 'x.png',
        originalDimensions: { width: 4, height: 4 } } },
      { type: 'image', attachment: {
        attachmentId: 'minimal-image', mediaType: 'image/jpeg', bytes: 1, width: 1, height: 1 } },
      { type: 'tool-call', id: 'call', name: 'read', arguments: '{}' },
      { type: 'tool-result', toolCallId: 'call', content: [TEXT], isError: true },
    ]`).([]sf.Value)
		for index, block := range blocks {
			message := vobj(`USER`).With("id", fmt.Sprintf("block-%d", index), "content", []sf.Value{block})
			expectOK(t, assertPayload("user/message", message), sf.Stringify(block))
		}

		chunks := vjs(`[
      { type: 'block-start', index: 0, blockType: 'text' },
      { type: 'reasoning-delta', index: 0, text: 'r' },
      { type: 'tool-call-delta', index: 0, id: 'call', name: 'read', argumentsDelta: '{}' },
      { type: 'tool-call-delta', index: 0, id: 'call', argumentsDelta: '{}' },
      { type: 'block-end', index: 0, block: TEXT },
      { type: 'usage', usage: {
        inputTokens: 1, outputTokens: 2, totalTokens: 3, cacheReadTokens: 0,
        cacheWriteTokens: 0, reasoningTokens: 1 } },
      { type: 'finish', reason: { kind: 'stop' }, replayState: { response: { id: 'response' }, blocks: [{}] } },
      { type: 'finish', reason: { kind: 'tool-calls' } },
      { type: 'finish', reason: { kind: 'max-tokens' } },
      { type: 'finish', reason: { kind: 'aborted', failure: { message: 'abort', code: 'ABORT' } } },
      { type: 'finish', reason: { kind: 'error', failure: { message: 'error', code: 'ERROR' } } },
    ]`).([]sf.Value)
		for _, chunk := range chunks {
			expectOK(t, assertPayload("assistant/chunk", sf.NewObject("turn", 1, "step", 0, "chunk", chunk)), sf.Stringify(chunk))
		}

		turnReasons := arr(`[
      { kind: 'blocked' }, { kind: 'max-tokens' }, { kind: 'interrupted' },
      { kind: 'aborted', reason: { kind: 'user' } },
      { kind: 'aborted', reason: { kind: 'parent' } },
      { kind: 'aborted', reason: { kind: 'disposed' } },
      { kind: 'aborted', reason: { kind: 'legacy' } },
      { kind: 'aborted', reason: { kind: 'hook', reason: 'hook' } },
      { kind: 'error', error: { message: 'error', code: 'ERROR', status: 500, providerRetryAfterMs: 1, requestId: 'id' } },
    ]`)
		for _, reason := range turnReasons {
			expectOK(t, assertPayload("turn/end", sf.NewObject("turn", 1, "reason", reason)), sf.Stringify(reason))
		}

		remaining := arr(`[
      ['goal/change', { kind: 'goal/change', version: 1, operation: 'clear', cleared: { id: 'g', revision: 2 }, clearedAt: 3 }],
      ['goal/change', {
        kind: 'goal/change', version: 1, operation: 'block',
        goal: {
          id: 'g', revision: 2, objective: 'x', phase: 'blocked', maxGoalRounds: 3,
          blockedReason: { code: 'waiting', message: 'Wait' },
        },
        roundsStarted: 1, createdAt: 1, updatedAt: 2,
      }],
      ['schedule/change', { version: 1, operation: 'create', schedule: { id: 'at', kind: 'at', prompt: 'x', scheduledAt: '2026-08-31T00:00:00.000Z' } }],
      ['schedule/change', { version: 1, operation: 'create', schedule: { id: 'every', kind: 'every', prompt: 'x', everySeconds: 300, scheduledAt: '2026-08-31T00:00:00.000Z' } }],
      ['schedule/change', { version: 1, operation: 'delete', id: 'at' }],
      ['schedule/change', { version: 1, operation: 'dispatch', id: 'every', acceptedAt: '2026-08-31T00:00:00.000Z' }],
      ['llm/retry', {
        retryId: 'r', turn: 1, step: 0, provider: 'p', mode: 'always', policyKey: 'k', retry: 1,
        delayMs: 0, failure: { message: 'x', code: 'X' },
      }],
      ['session/title', { title: 'User title', messageSeqs: [], source: { kind: 'user' } }],
      ['session/title', { title: 'Provider title', messageSeqs: [0], source: { kind: 'provider', provider: 'p', model: { provider: 'p', model: 'm' } } }],
      ['session/title', { title: 'Provider title', messageSeqs: [0], source: { kind: 'provider', provider: 'p' } }],
      ['subagent/descriptor', { mode: 'one-shot', version: 3, provider: 'p', label: 'child' }],
      ['subagent/descriptor', { mode: 'one-shot', version: 3, provider: 'p' }],
      ['subagent/descriptor', {
        mode: 'continuable', version: 3, provider: 'p', label: 'child', agentProvider: 'p', agentModel: 'm',
        agentReasoningEffort: 'high', persona: 'persona', toolFilter: { deny: ['write'] },
      }],
      ['subagent/descriptor', { mode: 'continuable', version: 3, provider: 'p', label: 'child' }],
      ['approval/asked', { id: 'approval', toolName: 'read' }],
      ['team/member', {
        version: 1, teamId: 'team',
        member: { id: 'm', name: 'm', description: 'd', provider: 'p', context: 'fork', phase: 'failed', error: 'failure' },
      }],
      ['team/task', {
        version: 1, teamId: 'team',
        task: { id: 'task-2', revision: 2, subject: 's', description: 'd', status: 'completed', ownerId: 'm', blockedBy: ['task-1'], writeScopes: [] },
      }],
      ['command/done', { commandId: 'c', kind: 'error', text: 'failed' }],
      ['compaction/end', { compactionId: 'c', sourceCommandId: 'command', turn: 1, error: 'failure' }],
    ]`)
		for _, pair := range remaining {
			p := pair.([]sf.Value)
			expectOK(t, assertPayload(p[0].(string), p[1]), p[0].(string))
		}
	})

	t.Run("validates legacy round-zero goal mutation messages", func(t *testing.T) {
		change := obj(`{ kind: 'goal/change', version: 1, operation: 'clear', cleared: { id: 'goal', revision: 2 }, clearedAt: 3 }`)
		content := []sf.Value{sf.NewObject("type", "text",
			"text", "<goal_state>"+sf.Stringify(sf.NewObject("cleared", change.At("cleared"), "clearedAt", change.At("clearedAt")))+"</goal_state>")}
		source := sf.NewObject("kind", "goal", "goalId", "goal", "revision", 2, "round", 0, "change", change)
		message := sf.NewObject("id", "legacy-goal", "role", "user", "content", content, "source", source)
		expectOK(t, assertPayload("user/message", message))
		expectThrow(t, assertPayload("user/message", message.With("source", source.With("round", 1))), `round must be 0`)
		expectThrow(t, assertPayload("user/message", message.With("source", source.With("goalId", "other"))), `does not match`)
		expectThrow(t, assertPayload("user/message", message.With("content", []sf.Value{js(valTextBlock)})), `content does not match`)
	})

	t.Run("refuses malformed logical headers, cuts, event envelopes, and surface metadata", func(t *testing.T) {
		base := v1Artifact("turn/start", js(`{ turn: 1 }`))
		with := func(header sf.Header, inherited int, events []sf.Event) *sf.Artifact {
			return &sf.Artifact{Header: header, InheritedEventCount: inherited, Events: events}
		}
		for _, kv := range [][2]any{
			{"version", 0}, {"id", 1}, {"createdAt", -1}, {"isSeeded", "yes"}, {"delegationDepth", -1},
			{"cwd", 1}, {"parentSession", 1}, {"agentPreset", 1}, {"origin", "other"},
		} {
			header := base.Header.With(kv[0], kv[1])
			expectThrow(t, AssertReleasedV1Artifact(with(header, 0, base.Events)), "", sf.Stringify(header))
		}
		expectThrow(t, AssertReleasedV1Artifact(with(base.Header, len(base.Events)+1, base.Events)), `exceeds`)
		expectThrow(t, AssertReleasedV1Artifact(with(base.Header, 1, base.Events)), `unseeded`)

		for _, raw := range []string{
			`{ type: 1, seq: 0, time: 1, data: {} }`,
			`{ type: 'plugin/unknown', seq: 0, time: 1, data: {} }`,
			`{ type: 'turn/start', seq: 1, time: 1, data: { turn: 1 } }`,
			`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 }, ignorable: false }`,
			`{ type: 'turn/start', seq: 0, time: 1, data: { turn: 1 }, surfaceOp: 'append' }`,
		} {
			expectThrow(t, AssertReleasedV1Artifact(with(base.Header, 0, []sf.Event{obj(raw)})), "", raw)
		}

		for _, metadata := range []string{
			`{ sourceEventSeqs: 'bad', surfaceOp: 'append' }`,
			`{ sourceEventSeqs: [3], surfaceOp: 'append' }`,
			`{ sourceEventSeqs: [1, 1], surfaceOp: 'append' }`,
			`{ sourceEventSeqs: [], surfaceOp: 'append' }`,
			`{ surfaceOp: null }`,
			`{ surfaceOp: { op: 'append', start: 0, end: 1 } }`,
			`{ surfaceOp: { op: 'replace', start: 3, end: 1 } }`,
			`{ surfaceOp: { op: 'replace', start: 1, end: 3 } }`,
		} {
			artifact := v1Artifact("user/message", vjs(`USER`))
			artifact.Events[3] = merge(artifact.Events[3], obj(metadata))
			expectThrow(t, AssertReleasedV1Artifact(artifact), "", metadata)
		}

		assistant := v1Artifact("assistant/message", validPayload("assistant/message"))
		assistant.Events[3] = merge(assistant.Events[3], obj(`{ sourceEventSeqs: [], surfaceOp: 'append' }`))
		expectOK(t, AssertReleasedEventPayload(assistant.Events[3], 1))
	})

	t.Run("accepts remaining optional payload members", func(t *testing.T) {
		cases := vjs(`[
      ['agent/inbox/spliced', { target: 'next-step', start: 0, removedCount: 1, inserted: [], outcome: 'canceled' }],
      ['assistant/message', {
        turn: 1, step: 0, message: ASSISTANT, interrupted: true,
        usage: { inputTokens: 1, outputTokens: 1, totalTokens: 2, cacheReadTokens: 0, cacheWriteTokens: 0, reasoningTokens: 0 },
      }],
      ['compaction/summary', {
        compactionId: 'c', sourceCommandId: 'command', summary: [TEXT],
        shadowedRange: { start: 0, end: 1 }, shadowedSeqs: [0, 1], shadowedTokenCount: 2,
        provider: 'p', model: 'm', maxTokens: 10, usage: { inputTokens: 1, outputTokens: 1 },
        rawOutput: [TEXT], llmStreamCall: true,
      }],
      ['hook/invoked', { turn: 1, point: 'Stop', dialect: 'codex', matcher: '*', handlerId: 'h' }],
      ['hook/result', {
        turn: 1, point: 'Stop', handlerId: 'h', decision: 'pass', exitCode: -1,
        stderrSummary: 'stderr', durationMs: 1,
      }],
      ['request/header', {
        header: {
          config: { provider: 'p', model: 'm', temperature: 0.5, maxTokens: 5, stop: ['stop'] },
          system: '', tools: [],
        },
        reason: 'change', startsSeries: true,
      }],
    ]`).([]sf.Value)
		for _, pair := range cases {
			p := pair.([]sf.Value)
			expectOK(t, assertPayload(p[0].(string), p[1]), p[0].(string))
		}
	})

	t.Run("refuses every relationship-specific invalid payload branch", func(t *testing.T) {
		sameRefs := []sf.Value{}
		for _, inputIndex := range []int{0, 1} {
			sameRefs = append(sameRefs, obj(`{
        sessionId: 'same', label: 's', capturedThroughSeq: null, compacted: false,
        originalMessages: 1, retainedMessages: 1, omittedMessages: 0, omittedBytes: 0,
        truncated: false, inputIndex: 0 }`).With("inputIndex", inputIndex))
		}
		user := func(source string) sf.Value { return vobj(`USER`).With("source", vjs(source)) }
		cases := []struct {
			typ  string
			data sf.Value
		}{
			{"command/done", js(`{ commandId: 'c', kind: 'success', sourceEventSeq: 3 }`)},
			{"session/title-llm-request", vjs(`{
        titleProvider: 'p', messageSeqs: [], route: { provider: 'p', model: 'm' },
        system: 's', messages: [USER], maxTokens: 1 }`)},
			{"session/title", js(`{ title: 't', messageSeqs: [0, 0], source: { kind: 'fallback' } }`)},
			{"tool/result", sf.NewObject("turn", 1, "step", 0, "message", vobj(`TOOL`).With("content", []sf.Value{}))},
			{"tool/result", sf.NewObject("turn", 1, "step", 0, "message", vobj(`TOOL`).With("content", arr(`[{ type: 'text', text: 'not a result' }]`)))},
			{"user/message", user(`{ kind: 'plugin', plugin: 'x', form: 'notice', summary: 'x', sections: [] }`)},
			{"user/message", user(`{
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 's', label: 's', capturedThroughSeq: null, compacted: false,
          originalMessages: 1, retainedMessages: 1, omittedMessages: 0, omittedBytes: 0,
          truncated: false, inputIndex: 1,
        }] }`)},
			{"user/message", user(`{ kind: 'plugin', plugin: 'x', form: 'snapshot', sections: [], summary: 'x' }`)},
			{"user/message", user(`{ kind: 'plugin', plugin: 'compact' }`)},
			{"assistant/chunk", js(`{
        turn: 1, step: 0, chunk: { type: 'finish', reason: { kind: 'stop' }, replayState: { response: {}, blocks: {} } } }`)},
			{"compaction/summary", js(`{
        compactionId: 'c', summary: [], shadowedRange: { start: 0, end: 0 }, shadowedSeqs: [0],
        shadowedTokenCount: 0, provider: 'p', model: 'm', llmStreamCall: true }`)},
			{"hook/result", js(`{ turn: 1, point: 'Stop', handlerId: 'h', decision: 'pass', durationMs: -0.5 }`)},
			{"llm/retry", js(`{
        retryId: 'r', turn: 1, step: 0, provider: 'p', mode: 'always', policyKey: 'k', retry: 1,
        maxRetries: 2, delayMs: 0, failure: { message: 'x', code: 'X' } }`)},
			{"session/title-llm-request", vjs(`{
        titleProvider: 'p', messageSeqs: [0], route: { provider: 'p', model: 'm' },
        system: 's', messages: [USER], maxTokens: 0 }`)},
			{"request/header", js(`{
        header: { config: { provider: 'p', model: 'm' }, adapterDefaults: { maxTokens: true } },
        reason: 'initial' }`)},
			{"compaction/prune", js(`{ shadowedRange: { start: 1, end: 0 }, shadowedSeqs: [0, 1], shadowedTokenCount: 1 }`)},
			{"compaction/prune", js(`{ shadowedRange: { start: 0, end: 2 }, shadowedSeqs: [0, 1], shadowedTokenCount: 1 }`)},
			{"goal/change", js(`{
        kind: 'goal/change', version: 1, operation: 'create',
        goal: { id: 'g', revision: 1, objective: 'x', phase: 'active', maxGoalRounds: 1, blockedReason: { code: 'x', message: 'x' } },
        roundsStarted: 0, createdAt: 1, updatedAt: 1 }`)},
			{"schedule/change", js(`{ version: 1, operation: 'create', schedule: { id: 'x', kind: 'unknown', prompt: 'x', scheduledAt: 'x' } }`)},
			{"schedule/change", js(`{ version: 1, operation: 'create', schedule: { id: 'x', kind: 'every', prompt: 'x', everySeconds: 299, scheduledAt: '2026-08-31T00:00:00.000Z' } }`)},
			{"schedule/change", js(`{ version: 1, operation: 'delete', id: ' x ' }`)},
			{"schedule/change", js(`{ version: 1, operation: 'dispatch', id: 'x', acceptedAt: '2026-02-31T00:00:00.000Z' }`)},
			{"subagent/descriptor", js(`{ mode: 'continuable', version: 3, provider: 'p', label: 'x', agentProvider: 'p' }`)},
			{"subagent/descriptor", js(`{ mode: 'continuable', version: 3, provider: 'p', label: 'x', toolFilter: {} }`)},
			{"subagent/model-selection-policy", js(`{ allowedModels: [{ provider: 'p', model: 'm' }, { provider: 'p', model: 'm' }] }`)},
			{"subagent/model-selection-policy", js(`{ allowedModels: [] }`)},
			{"user/message", user(`{
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 's', label: 's', capturedFormatVersion: 2, capturedThroughSeq: null,
          compacted: false, originalMessages: 1, retainedMessages: 1, omittedMessages: 0,
          omittedBytes: 0, truncated: false, inputIndex: 0,
        }] }`)},
			{"user/message", user(`{
        kind: 'session-reference', form: 'recall', version: 1,
        references: [{
          sessionId: 's', label: 's', capturedThroughSeq: null, compacted: false,
          originalMessages: 2, retainedMessages: 1, omittedMessages: 1, omittedBytes: 0,
          truncated: false, inputIndex: 0,
        }] }`)},
			{"user/message", user(`{ kind: 'session-reference', form: 'recall', version: 1, references: [] }`)},
			{"user/message", vobj(`USER`).With("source", obj(`{ kind: 'session-reference', form: 'recall', version: 1, references: [] }`).With("references", sameRefs))},
			{"web/deepseek-search-llm-request", js(`{
        endpoint: 'x', apiVersion: 'x',
        body: { model: 'm', max_tokens: 1, messages: [{ role: 'user', content: [] }], tools: [{ type: 'web_search_20250305', name: 'web_search', max_uses: 1 }] } }`)},
			{"web/deepseek-search-llm-request", js(`{
        endpoint: 'x', apiVersion: 'x',
        body: { model: 'm', max_tokens: 1, messages: [], tools: [{ type: 'web_search_20250305', name: 'web_search', max_uses: 1 }] } }`)},
			{"web/deepseek-search-llm-request", js(`{
        endpoint: 'x', apiVersion: 'x',
        body: { model: 'm', max_tokens: 1, messages: [{ role: 'user', content: [{ type: 'text', text: 'x' }] }], tools: [] } }`)},
		}
		for index, c := range cases {
			expectThrow(t, assertPayload(c.typ, c.data), "", fmt.Sprintf("%s-%d", c.typ, index))
		}
	})

	t.Run("pins the released-log instant profile at its bounds and against every non-canonical spelling", func(t *testing.T) {
		dispatch := func(acceptedAt string) sf.Value {
			return sf.NewObject("version", 1, "operation", "dispatch", "id", "x", "acceptedAt", acceptedAt)
		}
		for _, acceptedAt := range []string{"0001-01-01T00:00:00.000Z", "9999-12-31T23:59:59.999Z"} {
			expectOK(t, assertPayload("schedule/change", dispatch(acceptedAt)), acceptedAt)
		}
		for _, acceptedAt := range []string{
			"0000-01-01T00:00:00.000Z",
			"2026-02-30T00:00:00.000Z",
			"2026-08-31T00:00:00.0000Z",
			"2026-08-31T00:00:00.000+00:00",
			" 2026-08-31T00:00:00.000Z",
			"2026-08-31T00:00:00.000Z ",
		} {
			expectThrow(t, assertPayload("schedule/change", dispatch(acceptedAt)), `must be a canonical UTC instant`, acceptedAt)
		}
	})
}
