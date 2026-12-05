// Port of DSH packages/session/session-format-v0-to-v1/src/dispositions.ts.

package sessionformatv0tov1

import "sort"

// ReleasedV0PayloadDisposition is the exact top-level payload disposition frozen
// for one released-v0 event type.
type ReleasedV0PayloadDisposition struct {
	Required []string
	Optional []string
	// Opaque are JSON members whose nested representation is intentionally owner-opaque.
	Opaque []string
}

// DefineReleasedPayloadDisposition freezes one exact released payload-member
// disposition for adjacent format validators.
func DefineReleasedPayloadDisposition(required, optional, opaque []string) ReleasedV0PayloadDisposition {
	return ReleasedV0PayloadDisposition{
		Required: append([]string{}, required...),
		Optional: append([]string{}, optional...),
		Opaque:   append([]string{}, opaque...),
	}
}

func disposition(required []string, rest ...[]string) ReleasedV0PayloadDisposition {
	var optional, opaque []string
	if len(rest) > 0 {
		optional = rest[0]
	}
	if len(rest) > 1 {
		opaque = rest[1]
	}
	return DefineReleasedPayloadDisposition(required, optional, opaque)
}

type l = []string

// ReleasedV0EventDispositions is the frozen released-v0 event and payload-member
// inventory. Every listed member is preserved by the identity edge. Members in
// Opaque remain lossless JSON without nested Session-sequence interpretation.
// Nested merge-extensible discriminants validate known variants and preserve
// unknown variants as owner-opaque JSON.
var ReleasedV0EventDispositions = map[string]ReleasedV0PayloadDisposition{
	"agent-preset/selected": disposition(l{"agentPreset"}),
	"agent/inbox/spliced":   disposition(l{"target", "start", "inserted"}, l{"removedCount", "outcome"}),
	"approval/asked":        disposition(l{"id", "toolName"}, l{"callId", "reason"}),
	"approval/decided":      disposition(l{"id", "outcome"}),
	"approval/policy":       disposition(l{"policy"}, l{"source"}),
	"assistant/chunk":       disposition(l{"turn", "step", "chunk"}),
	"assistant/message":     disposition(l{"turn", "step", "message"}, l{"usage", "interrupted"}),
	"command/done":          disposition(l{"commandId", "kind"}, l{"text", "sourceEventSeq"}),
	"command/run":           disposition(l{"commandId", "name", "source"}, l{"args"}),
	"compaction/end":        disposition(l{"compactionId", "turn"}, l{"sourceCommandId", "error"}),
	"compaction/prune":      disposition(l{"shadowedRange", "shadowedSeqs", "shadowedTokenCount"}),
	"compaction/start":      disposition(l{"compactionId", "turn"}, l{"sourceCommandId"}),
	"compaction/summary": disposition(
		l{"compactionId", "summary", "shadowedRange", "shadowedSeqs", "shadowedTokenCount", "provider", "model"},
		l{"sourceCommandId", "maxTokens", "usage", "rawOutput", "llmStreamCall"},
	),
	"feedback/record": disposition(l{"text"}),
	"goal/change": disposition(
		l{"kind", "version", "operation"},
		l{"goal", "roundsStarted", "createdAt", "updatedAt", "cleared", "clearedAt"},
	),
	"hook/invoked": disposition(l{"turn", "point", "dialect", "handlerId"}, l{"matcher"}),
	"hook/result": disposition(
		l{"turn", "point", "handlerId", "decision", "durationMs"},
		l{"exitCode", "stderrSummary"},
	),
	"llm/retry": disposition(
		l{"retryId", "turn", "step", "provider", "mode", "policyKey", "retry", "delayMs", "failure"},
		l{"maxRetries"},
	),
	"llm/retry-started":                      disposition(l{"retryId", "turn", "step", "retry"}),
	"model/selection":                        disposition(l{"provider", "model"}, l{"reasoningEffort"}),
	"permission/preset":                      disposition(l{"preset"}),
	"plan/mode":                              disposition(l{"active"}),
	"request/context":                        disposition(l{"provider", "model"}, l{"contextWindow"}),
	"request/header":                         disposition(l{"header", "reason"}, l{"startsSeries"}),
	"sandbox/mode":                           disposition(l{"mode"}, l{"source"}),
	"schedule/change":                        disposition(l{"version", "operation"}, l{"schedule", "id", "acceptedAt"}),
	"session-log-deepseek/delivery-accepted": disposition(l{"sessionId", "throughSeq"}),
	"session/end-seed":                       disposition(l{}),
	"session/title":                          disposition(l{"title", "messageSeqs", "source"}),
	"session/title-llm-request": disposition(
		l{"titleProvider", "messageSeqs", "route", "system", "messages", "maxTokens"},
	),
	"step/end":   disposition(l{"turn", "step"}),
	"step/start": disposition(l{"turn", "step"}),
	"subagent/descriptor": disposition(
		l{"version", "provider"},
		l{"mode", "label", "agentProvider", "agentModel", "agentReasoningEffort", "persona", "toolFilter"},
	),
	"subagent/model-selection-policy": disposition(l{"allowedModels"}),
	"team/member":                     disposition(l{"version", "teamId", "member"}),
	"team/message/delivered":          disposition(l{"version", "teamId", "messageId", "targetId"}),
	"team/message/queued":             disposition(l{"version", "teamId", "message"}),
	"team/task":                       disposition(l{"version", "teamId", "task"}),
	"todo/write":                      disposition(l{"todos"}),
	"tool-workflow/agent-end":         disposition(l{"runId", "seq", "outcome"}),
	"tool-workflow/agent-start":       disposition(l{"runId", "seq", "label", "childId"}, l{"phase"}),
	"tool-workflow/run-end":           disposition(l{"runId", "stopReason"}),
	"tool-workflow/run-start":         disposition(l{"runId", "name"}),
	"tool/call":                       disposition(l{"turn", "step", "callId", "name", "arguments"}),
	"tool/code-dispatch": disposition(
		l{"rootCallId", "parentCallId", "subCallId", "name", "arguments", "isError", "content"},
		l{},
		l{"arguments"},
	),
	"tool/code-dispatch-start": disposition(
		l{"rootCallId", "parentCallId", "subCallId", "name", "arguments"},
		l{},
		l{"arguments"},
	),
	"tool/result":                     disposition(l{"turn", "step", "message"}, l{"error", "meta"}, l{"meta"}),
	"turn/end":                        disposition(l{"turn", "reason"}),
	"turn/start":                      disposition(l{"turn"}),
	"user/message":                    disposition(l{"role", "id", "content", "source"}),
	"web/deepseek-search-llm-request": disposition(l{"endpoint", "apiVersion", "body"}),
}

// ReleasedV0EventTypes is the stable sorted released-v0 event inventory. DSH
// sorts with localeCompare(…, 'en'); for this ASCII inventory that equals byte
// order (verified by TestReleasedV0EventTypesOrder).
var ReleasedV0EventTypes = func() []string {
	out := make([]string, 0, len(ReleasedV0EventDispositions))
	for k := range ReleasedV0EventDispositions {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}()
