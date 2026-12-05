// Port of DSH packages/session/session-format-v0-to-v1/src/payload-validation.ts.

package sessionformatv0tov1

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// AssertReleasedPayloadSemantics validates nested released payload semantics for one known event.
func AssertReleasedPayloadSemantics(event sf.Event, version int) (err error) {
	defer catch(&err)
	assertReleasedPayloadSemantics(event, version)
	return nil
}

func assertReleasedPayloadSemantics(event sf.Event, version int) {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	data := record(event.At("data"), fmt.Sprintf("%s %d data", typ, seq))
	label := fmt.Sprintf("%s %d", typ, seq)
	at := data.At
	switch typ {
	case "agent-preset/selected":
		stringValue(at("agentPreset"), label+" agentPreset")
	case "agent/inbox/spliced":
		literalValue(at("target"), strs("next-turn", "next-step"), label+" target")
		countValue(at("start"), label+" start")
		if !undef(at("removedCount")) {
			countValue(at("removedCount"), label+" removedCount")
		}
		arrayValue(at("inserted"), label+" inserted", func(value sf.Value, _ string) {
			messageValue(value, label+" inserted message", version, "user")
		})
		if !undef(at("outcome")) {
			literalValue(at("outcome"), strs("canceled"), label+" outcome")
		}
	case "approval/asked":
		nonEmptyString(at("id"), label+" id")
		nonEmptyString(at("toolName"), label+" toolName")
		if !undef(at("callId")) {
			nonEmptyString(at("callId"), label+" callId")
		}
		if !undef(at("reason")) {
			stringValue(at("reason"), label+" reason")
		}
	case "approval/decided":
		nonEmptyString(at("id"), label+" id")
		literalValue(at("outcome"), strs("allowed-once", "rejected", "cancelled", "unavailable"), label+" outcome")
	case "approval/policy":
		literalValue(at("policy"), strs("ask", "never"), label+" policy")
		if !undef(at("source")) {
			literalValue(at("source"), strs("delegation"), label+" source")
		}
	case "assistant/chunk":
		coordinatePair(data, label)
		streamChunkValue(at("chunk"), label+" chunk")
	case "assistant/message":
		coordinatePair(data, label)
		messageValue(at("message"), label+" message", version, "assistant")
		if !undef(at("usage")) {
			tokenUsageValue(at("usage"), label+" usage")
		}
		if !undef(at("interrupted")) {
			literalValue(at("interrupted"), []sf.Value{true}, label+" interrupted")
		}
	case "command/done":
		nonEmptyString(at("commandId"), label+" commandId")
		literalValue(at("kind"), strs("success", "error"), label+" kind")
		if !undef(at("text")) {
			stringValue(at("text"), label+" text")
		}
		if !undef(at("sourceEventSeq")) {
			earlierSeq(at("sourceEventSeq"), seq, label+" sourceEventSeq")
		}
	case "command/run":
		nonEmptyString(at("commandId"), label+" commandId")
		nonEmptyString(at("name"), label+" name")
		if !undef(at("args")) {
			stringValue(at("args"), label+" args")
		}
		source := exactRecord(at("source"), label+" source", []string{"kind"}, nil)
		literalValue(source.At("kind"), strs("user"), label+" source kind")
	case "compaction/start", "compaction/end":
		nonEmptyString(at("compactionId"), label+" compactionId")
		if !undef(at("sourceCommandId")) {
			nonEmptyString(at("sourceCommandId"), label+" sourceCommandId")
		}
		nullableValue(at("turn"), label+" turn", func(v sf.Value, l string) { countValue(v, l) })
		if !undef(at("error")) {
			stringValue(at("error"), label+" error")
		}
	case "compaction/prune":
		shadowedValue(data, seq, label)
	case "compaction/summary":
		if at("llmStreamCall") == true && undef(at("rawOutput")) {
			throwf("%s llmStreamCall requires rawOutput", label)
		}
		nonEmptyString(at("compactionId"), label+" compactionId")
		if !undef(at("sourceCommandId")) {
			nonEmptyString(at("sourceCommandId"), label+" sourceCommandId")
		}
		contentBlocksValue(at("summary"), label+" summary", version)
		shadowedValue(data, seq, label)
		nonEmptyString(at("provider"), label+" provider")
		nonEmptyString(at("model"), label+" model")
		if !undef(at("maxTokens")) {
			countValue(at("maxTokens"), label+" maxTokens")
		}
		if !undef(at("usage")) {
			tokenUsageValue(at("usage"), label+" usage")
		}
		if !undef(at("rawOutput")) {
			contentBlocksValue(at("rawOutput"), label+" rawOutput", version)
		}
		if !undef(at("llmStreamCall")) {
			literalValue(at("llmStreamCall"), []sf.Value{true}, label+" llmStreamCall")
		}
	case "feedback/record":
		nonEmptyString(at("text"), label+" text")
	case "goal/change":
		goalChangeValue(data, label)
	case "hook/invoked":
		countValue(at("turn"), label+" turn")
		nonEmptyString(at("point"), label+" point")
		literalValue(at("dialect"), strs("claude-code", "codex"), label+" dialect")
		if !undef(at("matcher")) {
			stringValue(at("matcher"), label+" matcher")
		}
		nonEmptyString(at("handlerId"), label+" handlerId")
	case "hook/result":
		countValue(at("turn"), label+" turn")
		nonEmptyString(at("point"), label+" point")
		nonEmptyString(at("handlerId"), label+" handlerId")
		nonEmptyString(at("decision"), label+" decision")
		if !undef(at("exitCode")) {
			safeIntegerValue(at("exitCode"), label+" exitCode")
		}
		if !undef(at("stderrSummary")) {
			stringValue(at("stderrSummary"), label+" stderrSummary")
		}
		if finiteNumberValue(at("durationMs"), label+" durationMs") < 0 {
			throwf("%s durationMs must be non-negative", label)
		}
	case "llm/retry":
		nonEmptyString(at("retryId"), label+" retryId")
		coordinatePair(data, label)
		nonEmptyString(at("provider"), label+" provider")
		literalValue(at("mode"), strs("normal", "always"), label+" mode")
		nonEmptyString(at("policyKey"), label+" policyKey")
		retry := positiveIntegerValue(at("retry"), label+" retry")
		if at("mode") == "normal" {
			maxRetries := positiveIntegerValue(at("maxRetries"), label+" maxRetries")
			if retry > maxRetries {
				throwf("%s retry exceeds maxRetries", label)
			}
		} else if !undef(at("maxRetries")) {
			throwf("%s always mode must omit maxRetries", label)
		}
		delayMs := finiteNumberValue(at("delayMs"), label+" delayMs")
		if delayMs < 0 {
			throwf("%s delayMs must be non-negative", label)
		}
		if delayMs > 2_147_483_647 {
			throwf("%s delayMs exceeds the timer range", label)
		}
		llmFailureValue(at("failure"), label+" failure")
	case "llm/retry-started":
		nonEmptyString(at("retryId"), label+" retryId")
		coordinatePair(data, label)
		positiveIntegerValue(at("retry"), label+" retry")
	case "model/selection":
		nonEmptyString(at("provider"), label+" provider")
		nonEmptyString(at("model"), label+" model")
		if !undef(at("reasoningEffort")) {
			nonEmptyString(at("reasoningEffort"), label+" reasoningEffort")
		}
	case "permission/preset":
		nonEmptyString(at("preset"), label+" preset")
	case "plan/mode":
		booleanValue(at("active"), label+" active")
	case "request/context":
		nonEmptyString(at("provider"), label+" provider")
		nonEmptyString(at("model"), label+" model")
		if !undef(at("contextWindow")) {
			positiveIntegerValue(at("contextWindow"), label+" contextWindow")
		}
	case "request/header":
		requestHeaderValue(at("header"), label+" header")
		literalValue(at("reason"), strs("initial", "resume", "change", "series"), label+" reason")
		if !undef(at("startsSeries")) {
			literalValue(at("startsSeries"), []sf.Value{true}, label+" startsSeries")
		}
	case "sandbox/mode":
		literalValue(at("mode"), strs("read-only", "workspace-write", "danger-full-access"), label+" mode")
		if !undef(at("source")) {
			literalValue(at("source"), strs("delegation"), label+" source")
		}
	case "schedule/change":
		scheduleChangeValue(data, label)
	case "session-log-deepseek/delivery-accepted":
		acceptedVersion := 0
		if !undef(at("sessionFormatVersion")) {
			acceptedVersion = countValue(at("sessionFormatVersion"), label+" sessionFormatVersion")
		}
		if acceptedVersion != version {
			return
		}
		nonEmptyString(at("sessionId"), label+" sessionId")
		earlierSeq(at("throughSeq"), seq, label+" throughSeq")
	case "session/end-seed":
	case "session/title":
		nonEmptyString(at("title"), label+" title")
		seqArray(at("messageSeqs"), seq, label+" messageSeqs", false)
		titleSourceValue(at("source"), label+" source")
	case "session/title-llm-request":
		nonEmptyString(at("titleProvider"), label+" titleProvider")
		seqArray(at("messageSeqs"), seq, label+" messageSeqs", true)
		modelRouteValue(at("route"), label+" route")
		stringValue(at("system"), label+" system")
		arrayValue(at("messages"), label+" messages", func(value sf.Value, _ string) {
			messageValue(value, label+" message", version, "")
		})
		positiveIntegerValue(at("maxTokens"), label+" maxTokens")
	case "step/end", "step/start":
		coordinatePair(data, label)
	case "subagent/descriptor":
		subagentDescriptorValue(data, label)
	case "subagent/model-selection-policy":
		allowedModelsValue(at("allowedModels"), label+" allowedModels")
	case "team/member":
		teamSelector(data, label)
		teamMemberValue(at("member"), label+" member")
	case "team/message/delivered":
		teamSelector(data, label)
		nonEmptyString(at("messageId"), label+" messageId")
		nonEmptyString(at("targetId"), label+" targetId")
	case "team/message/queued":
		teamSelector(data, label)
		teamMessageValue(at("message"), label+" message", version)
	case "team/task":
		teamSelector(data, label)
		teamTaskValue(at("task"), label+" task")
	case "todo/write":
		arrayValue(at("todos"), label+" todos", func(value sf.Value, itemLabel string) {
			item := exactRecord(value, itemLabel, []string{"content", "status"}, nil)
			stringValue(item.At("content"), itemLabel+" content")
			literalValue(item.At("status"), strs("pending", "in_progress", "completed"), itemLabel+" status")
		})
	case "tool-workflow/agent-end":
		workflowIdentity(data, label)
		literalValue(at("outcome"), strs("completed", "failed", "cancelled"), label+" outcome")
	case "tool-workflow/agent-start":
		workflowIdentity(data, label)
		stringValue(at("label"), label+" label")
		if !undef(at("phase")) {
			stringValue(at("phase"), label+" phase")
		}
		nonEmptyString(at("childId"), label+" childId")
	case "tool-workflow/run-end":
		nonEmptyString(at("runId"), label+" runId")
		literalValue(at("stopReason"), strs("completed", "cancelled", "error"), label+" stopReason")
	case "tool-workflow/run-start":
		nonEmptyString(at("runId"), label+" runId")
		nonEmptyString(at("name"), label+" name")
	case "tool/call":
		coordinatePair(data, label)
		nonEmptyString(at("callId"), label+" callId")
		nonEmptyString(at("name"), label+" name")
		stringValue(at("arguments"), label+" arguments")
	case "tool/code-dispatch", "tool/code-dispatch-start":
		nonEmptyString(at("rootCallId"), label+" rootCallId")
		nonEmptyString(at("parentCallId"), label+" parentCallId")
		nonEmptyString(at("subCallId"), label+" subCallId")
		nonEmptyString(at("name"), label+" name")
		if typ == "tool/code-dispatch" {
			booleanValue(at("isError"), label+" isError")
			contentBlocksValue(at("content"), label+" content", version)
		}
	case "tool/result":
		coordinatePair(data, label)
		messageValue(at("message"), label+" message", version, "tool")
		if !undef(at("error")) {
			e := exactRecord(at("error"), label+" error", []string{"name", "code"}, nil)
			nonEmptyString(e.At("name"), label+" error name")
			nonEmptyString(e.At("code"), label+" error code")
		}
	case "turn/end":
		countValue(at("turn"), label+" turn")
		turnEndReasonValue(at("reason"), label+" reason")
	case "turn/start":
		countValue(at("turn"), label+" turn")
	case "user/message":
		messageValue(data, label, version, "user")
	case "web/deepseek-search-llm-request":
		nonEmptyString(at("endpoint"), label+" endpoint")
		nonEmptyString(at("apiVersion"), label+" apiVersion")
		deepSeekSearchBodyValue(at("body"), label+" body")
	default:
		throwf("released payload validator is missing event %s", sf.Stringify(typ))
	}
}

func exactRecord(value sf.Value, label string, required, optional []string) *sf.Object {
	r := record(value, label)
	keys(r, required, optional, label)
	return r
}

func stringValue(value sf.Value, label string) string {
	s, ok := value.(string)
	if !ok {
		throwf("%s must be a string", label)
	}
	return s
}

func nonEmptyString(value sf.Value, label string) string {
	s, ok := value.(string)
	if !ok || len(s) == 0 {
		throwf("%s must be a non-empty string", label)
	}
	return s
}

func booleanValue(value sf.Value, label string) {
	if _, ok := value.(bool); !ok {
		throwf("%s must be a boolean", label)
	}
}

func safeIntegerValue(value sf.Value, label string) int {
	return must(sf.SessionFormatSafeInteger(value, label))
}

func countValue(value sf.Value, label string) int {
	return must(sf.SessionFormatCount(value, label))
}

func positiveIntegerValue(value sf.Value, label string) int {
	result := countValue(value, label)
	if result == 0 {
		throwf("%s must be positive", label)
	}
	return result
}

func finiteNumberValue(value sf.Value, label string) float64 {
	n, ok := value.(float64)
	if !ok || math.IsInf(n, 0) || math.IsNaN(n) || sf.IsNegativeZero(n) {
		throwf("%s must be a finite number", label)
	}
	return n
}

func literalValue(value sf.Value, allowed []sf.Value, label string) {
	for _, candidate := range allowed {
		if sf.StrictEqual(candidate, value) {
			return
		}
	}
	throwf("%s must be one of %s", label, joinJS(allowed))
}

func nullableValue(value sf.Value, label string, validate func(sf.Value, string)) {
	if value != nil {
		validate(value, label)
	}
}

func arrayValue(value sf.Value, label string, validate func(sf.Value, string)) []sf.Value {
	members, ok := sf.AsArray(value)
	if !ok {
		throwf("%s must be an array", label)
	}
	for index, member := range members {
		validate(member, fmt.Sprintf("%s[%d]", label, index))
	}
	return members
}

func coordinatePair(data *sf.Object, label string) {
	countValue(data.At("turn"), label+" turn")
	countValue(data.At("step"), label+" step")
}

func earlierSeq(value sf.Value, eventSeq int, label string) int {
	seq := countValue(value, label)
	if seq >= eventSeq {
		throwf("%s must identify an earlier event", label)
	}
	return seq
}

func seqArray(value sf.Value, eventSeq int, label string, requireNonEmpty bool) []sf.Value {
	seen := map[int]bool{}
	values := arrayValue(value, label, func(member sf.Value, memberLabel string) {
		seq := earlierSeq(member, eventSeq, memberLabel)
		if seen[seq] {
			throwf("%s repeats seq %d", label, seq)
		}
		seen[seq] = true
	})
	if requireNonEmpty && len(values) == 0 {
		throwf("%s must be non-empty", label)
	}
	return values
}

func llmFailureValue(value sf.Value, label string) {
	failure := exactRecord(value, label, []string{"message", "code"}, []string{"status", "providerRetryAfterMs", "requestId"})
	nonEmptyString(failure.At("message"), label+" message")
	nonEmptyString(failure.At("code"), label+" code")
	if !undef(failure.At("status")) {
		status := safeIntegerValue(failure.At("status"), label+" status")
		if status < 100 || status > 599 {
			throwf("%s status must be 100 through 599", label)
		}
	}
	if !undef(failure.At("providerRetryAfterMs")) &&
		finiteNumberValue(failure.At("providerRetryAfterMs"), label+" providerRetryAfterMs") <= 0 {
		throwf("%s providerRetryAfterMs must be positive", label)
	}
	if !undef(failure.At("requestId")) {
		nonEmptyString(failure.At("requestId"), label+" requestId")
	}
}

func tokenUsageValue(value sf.Value, label string) {
	usage := exactRecord(value, label, []string{"inputTokens", "outputTokens"},
		[]string{"totalTokens", "cacheReadTokens", "cacheWriteTokens", "reasoningTokens"})
	for _, key := range usage.Keys() {
		countValue(usage.At(key), label+" "+key)
	}
}

func contentBlocksValue(value sf.Value, label string, version int) {
	arrayValue(value, label, func(member sf.Value, memberLabel string) {
		contentBlockValue(member, memberLabel, version)
	})
}

func contentBlockValue(value sf.Value, label string, version int) {
	block := record(value, label)
	switch block.At("type") {
	case "text", "reasoning":
		keys(block, []string{"type", "text"}, nil, label)
		stringValue(block.At("text"), label+" text")
	case "image":
		keys(block, []string{"type", "attachment"}, nil, label)
		imageAttachmentValue(block.At("attachment"), label+" attachment")
	case "tool-call":
		keys(block, []string{"type", "id", "name", "arguments"}, nil, label)
		nonEmptyString(block.At("id"), label+" id")
		nonEmptyString(block.At("name"), label+" name")
		stringValue(block.At("arguments"), label+" arguments")
	case "tool-result":
		keys(block, []string{"type", "toolCallId", "content"}, []string{"isError"}, label)
		nonEmptyString(block.At("toolCallId"), label+" toolCallId")
		contentBlocksValue(block.At("content"), label+" content", version)
		if !undef(block.At("isError")) {
			booleanValue(block.At("isError"), label+" isError")
		}
	default:
		nonEmptyString(block.At("type"), label+" type")
	}
}

func imageAttachmentValue(value sf.Value, label string) {
	attachment := exactRecord(value, label,
		[]string{"attachmentId", "mediaType", "bytes", "width", "height"},
		[]string{"name", "originalDimensions"})
	nonEmptyString(attachment.At("attachmentId"), label+" attachmentId")
	literalValue(attachment.At("mediaType"), strs("image/png", "image/jpeg", "image/webp", "image/gif"), label+" mediaType")
	countValue(attachment.At("bytes"), label+" bytes")
	positiveIntegerValue(attachment.At("width"), label+" width")
	positiveIntegerValue(attachment.At("height"), label+" height")
	if !undef(attachment.At("name")) {
		stringValue(attachment.At("name"), label+" name")
	}
	if !undef(attachment.At("originalDimensions")) {
		dimensions := exactRecord(attachment.At("originalDimensions"), label+" originalDimensions", []string{"width", "height"}, nil)
		positiveIntegerValue(dimensions.At("width"), label+" original width")
		positiveIntegerValue(dimensions.At("height"), label+" original height")
	}
}

// messageValue validates one message; expected is "", "user", "assistant", or "tool".
func messageValue(value sf.Value, label string, version int, expected string) {
	message := exactRecord(value, label, []string{"id", "role", "content", "source"}, nil)
	nonEmptyString(message.At("id"), label+" id")
	role := ""
	switch expected {
	case "assistant":
		role = "assistant"
	case "user", "tool":
		role = "user"
	}
	if role == "" {
		literalValue(message.At("role"), strs("system", "user", "assistant"), label+" role")
	} else {
		literalValue(message.At("role"), strs(role), label+" role")
	}
	contentBlocksValue(message.At("content"), label+" content", version)
	source := record(message.At("source"), label+" source")
	if version < 2 && expected == "user" && source.At("kind") == "goal" && !undef(source.At("change")) {
		legacyGoalMessageValue(message, source, label)
	} else {
		messageSourceValue(source, label+" source", version, expected)
	}
	if expected == "tool" {
		var block *sf.Object
		if content, ok := sf.AsArray(message.At("content")); ok && len(content) == 1 {
			block = record(content[0], label+" tool result")
		}
		source := record(message.At("source"), label+" source")
		if block == nil || block.At("type") != "tool-result" || !sf.StrictEqual(block.At("toolCallId"), source.At("callId")) {
			throwf("%s must contain exactly one tool-result block", label)
		}
	}
}

func legacyGoalMessageValue(message, source *sf.Object, label string) {
	keys(source, []string{"kind", "goalId", "revision", "round", "change"}, nil, label+" source")
	nonEmptyString(source.At("goalId"), label+" source goalId")
	positiveIntegerValue(source.At("revision"), label+" source revision")
	if !sf.StrictEqual(source.At("round"), 0) {
		throwf("%s legacy goal source round must be 0", label)
	}
	change := record(source.At("change"), label+" source change")
	goalChangeValue(change, label+" source change")
	refValue := change.At("goal")
	if change.At("operation") == "clear" {
		refValue = change.At("cleared")
	}
	ref := record(refValue, label+" source change ref")
	if !sf.StrictEqual(source.At("goalId"), ref.At("id")) || !sf.StrictEqual(source.At("revision"), ref.At("revision")) {
		throwf("%s legacy goal source does not match its change", label)
	}
	var payload *sf.Object
	if change.At("operation") == "clear" {
		payload = sf.NewObject("cleared", change.At("cleared"), "clearedAt", change.At("clearedAt"))
	} else {
		payload = sf.NewObject(
			"goal", change.At("goal"),
			"roundsStarted", change.At("roundsStarted"),
			"createdAt", change.At("createdAt"),
			"updatedAt", change.At("updatedAt"),
		)
	}
	expected := []sf.Value{sf.NewObject("type", "text", "text", "<goal_state>"+sf.Stringify(payload)+"</goal_state>")}
	if !sf.DeepEqual(message.At("content"), expected) {
		throwf("%s legacy goal content does not match its change", label)
	}
}

func messageSourceValue(value sf.Value, label string, version int, expected string) {
	source := record(value, label)
	if expected == "assistant" && source.At("kind") != "model" {
		throwf("%s must be model source", label)
	}
	if expected == "tool" && source.At("kind") != "tool" {
		throwf("%s must be tool source", label)
	}
	switch source.At("kind") {
	case "user":
		keys(source, []string{"kind"}, []string{"rpcId", "clientTimeZone"}, label)
		if !undef(source.At("rpcId")) {
			nonEmptyString(source.At("rpcId"), label+" rpcId")
		}
		if !undef(source.At("clientTimeZone")) {
			nonEmptyString(source.At("clientTimeZone"), label+" clientTimeZone")
		}
	case "plugin":
		pluginSourceValue(source, label)
	case "model":
		keys(source, []string{"kind", "provider", "model"}, []string{"replayState"}, label)
		nonEmptyString(source.At("provider"), label+" provider")
		nonEmptyString(source.At("model"), label+" model")
	case "tool":
		keys(source, []string{"kind", "callId"}, nil, label)
		nonEmptyString(source.At("callId"), label+" callId")
	case "agent-instructions":
		keys(source, []string{"kind", "form", "changes"}, []string{"baseline", "baselineIdentity"}, label)
		literalValue(source.At("form"), strs("instructions"), label+" form")
		if !undef(source.At("baseline")) {
			literalValue(source.At("baseline"), []sf.Value{true}, label+" baseline")
		}
		if !undef(source.At("baselineIdentity")) {
			nonEmptyString(source.At("baselineIdentity"), label+" baselineIdentity")
		}
		arrayValue(source.At("changes"), label+" changes", func(member sf.Value, memberLabel string) {
			change := exactRecord(member, memberLabel, []string{"action", "scope", "path"}, []string{"digest"})
			literalValue(change.At("action"), strs("set", "replace", "remove"), memberLabel+" action")
			stringValue(change.At("scope"), memberLabel+" scope")
			stringValue(change.At("path"), memberLabel+" path")
			if !undef(change.At("digest")) {
				stringValue(change.At("digest"), memberLabel+" digest")
			}
		})
	case "session-reference":
		sessionReferenceSourceValue(source, label, version)
	case "team-message":
		keys(source, []string{"kind", "teamId", "messageId", "senderId", "senderName"}, nil, label)
		for _, key := range []string{"teamId", "messageId", "senderId"} {
			nonEmptyString(source.At(key), label+" "+key)
		}
		stringValue(source.At("senderName"), label+" senderName")
	case "goal":
		keys(source, []string{"kind", "goalId", "revision", "round"}, nil, label)
		nonEmptyString(source.At("goalId"), label+" goalId")
		positiveIntegerValue(source.At("revision"), label+" revision")
		positiveIntegerValue(source.At("round"), label+" round")
	case "skill-invocation":
		keys(source, []string{"kind", "name", "form"}, nil, label)
		nonEmptyString(source.At("name"), label+" name")
		literalValue(source.At("form"), strs("instructions"), label+" form")
	case "skill-catalog":
		keys(source, []string{"kind", "form", "entries"}, []string{"update"}, label)
		literalValue(source.At("form"), strs("catalog"), label+" form")
		if !undef(source.At("update")) {
			literalValue(source.At("update"), []sf.Value{true}, label+" update")
		}
		arrayValue(source.At("entries"), label+" entries", func(member sf.Value, memberLabel string) {
			entry := exactRecord(member, memberLabel, []string{"name", "description"}, nil)
			nonEmptyString(entry.At("name"), memberLabel+" name")
			stringValue(entry.At("description"), memberLabel+" description")
		})
	case "coordinator", "subagent-report":
		keys(source, []string{"kind", "form", "senderSessionId"}, nil, label)
		literalValue(source.At("form"), strs("relay"), label+" form")
		nonEmptyString(source.At("senderSessionId"), label+" senderSessionId")
	case "subagent-settled":
		keys(source, []string{"kind", "form", "summary", "senderSessionId"}, nil, label)
		literalValue(source.At("form"), strs("notice"), label+" form")
		stringValue(source.At("summary"), label+" summary")
		nonEmptyString(source.At("senderSessionId"), label+" senderSessionId")
	case "webhook":
		keys(source, []string{"kind", "provider", "source", "deliveryId", "ruleId", "form", "summary"}, nil, label)
		for _, key := range []string{"provider", "source", "deliveryId", "ruleId"} {
			nonEmptyString(source.At(key), label+" "+key)
		}
		literalValue(source.At("form"), strs("notice"), label+" form")
		stringValue(source.At("summary"), label+" summary")
	default:
		nonEmptyString(source.At("kind"), label+" kind")
	}
}

func pluginSourceValue(source *sf.Object, label string) {
	optional := []string{"form", "sections", "summary"}
	if source.At("plugin") == "compact" {
		optional = append(optional, "compactionId", "sourceCommandId")
	}
	keys(source, []string{"kind", "plugin"}, optional, label)
	nonEmptyString(source.At("plugin"), label+" plugin")
	if source.At("plugin") == "compact" {
		nonEmptyString(source.At("compactionId"), label+" compactionId")
		if !undef(source.At("sourceCommandId")) {
			nonEmptyString(source.At("sourceCommandId"), label+" sourceCommandId")
		}
	}
	form := source.At("form")
	if undef(form) {
		return
	}
	literalValue(form, strs("instructions", "catalog", "snapshot", "notice", "relay", "recall"), label+" form")
	if form == "snapshot" {
		arrayValue(source.At("sections"), label+" sections", func(member sf.Value, memberLabel string) {
			section := exactRecord(member, memberLabel, []string{"name", "text"}, nil)
			nonEmptyString(section.At("name"), memberLabel+" name")
			stringValue(section.At("text"), memberLabel+" text")
		})
	} else if !undef(source.At("sections")) {
		throwf("%s sections require snapshot form", label)
	}
	if form == "notice" {
		stringValue(source.At("summary"), label+" summary")
	} else if !undef(source.At("summary")) {
		throwf("%s summary requires notice form", label)
	}
}

func sessionReferenceSourceValue(source *sf.Object, label string, version int) {
	keys(source, []string{"kind", "form", "version", "references"}, nil, label)
	literalValue(source.At("form"), strs("recall"), label+" form")
	literalValue(source.At("version"), []sf.Value{1.0}, label+" version")
	expectedInputIndex := 0
	sessionIDs := map[string]bool{}
	var optional []string
	if version >= 1 {
		optional = []string{"capturedFormatVersion"}
	}
	references := arrayValue(source.At("references"), label+" references", func(member sf.Value, memberLabel string) {
		reference := exactRecord(member, memberLabel, []string{
			"sessionId", "label", "capturedThroughSeq", "compacted", "originalMessages",
			"retainedMessages", "omittedMessages", "omittedBytes", "truncated", "inputIndex",
		}, optional)
		nonEmptyString(reference.At("sessionId"), memberLabel+" sessionId")
		stringValue(reference.At("label"), memberLabel+" label")
		if reference.At("capturedThroughSeq") != nil {
			countValue(reference.At("capturedThroughSeq"), memberLabel+" capturedThroughSeq")
		}
		if !undef(reference.At("capturedFormatVersion")) {
			capturedVersion := countValue(reference.At("capturedFormatVersion"), memberLabel+" capturedFormatVersion")
			if capturedVersion < 1 || capturedVersion > version {
				throwf("%s capturedFormatVersion must be between 1 and %d", memberLabel, version)
			}
		}
		booleanValue(reference.At("compacted"), memberLabel+" compacted")
		original := countValue(reference.At("originalMessages"), memberLabel+" originalMessages")
		retained := countValue(reference.At("retainedMessages"), memberLabel+" retainedMessages")
		omitted := countValue(reference.At("omittedMessages"), memberLabel+" omittedMessages")
		omittedBytes := countValue(reference.At("omittedBytes"), memberLabel+" omittedBytes")
		inputIndex := countValue(reference.At("inputIndex"), memberLabel+" inputIndex")
		truncated := reference.At("truncated")
		booleanValue(truncated, memberLabel+" truncated")
		if retained > original || omitted != original-retained {
			throwf("%s message counts are inconsistent", memberLabel)
		}
		if truncated != (omitted > 0 || omittedBytes > 0) {
			throwf("%s truncated disagrees with omitted content", memberLabel)
		}
		if inputIndex != expectedInputIndex {
			throwf("%s inputIndex must match reference position", label)
		}
		expectedInputIndex++
		sessionID := reference.At("sessionId").(string)
		if sessionIDs[sessionID] {
			throwf("%s repeats sessionId %s", label, sessionID)
		}
		sessionIDs[sessionID] = true
	})
	if len(references) == 0 {
		throwf("%s references must be non-empty", label)
	}
}

func streamChunkValue(value sf.Value, label string) {
	chunk := record(value, label)
	switch chunk.At("type") {
	case "block-start":
		keys(chunk, []string{"type", "index", "blockType"}, nil, label)
		countValue(chunk.At("index"), label+" index")
		nonEmptyString(chunk.At("blockType"), label+" blockType")
	case "text-delta", "reasoning-delta":
		keys(chunk, []string{"type", "index", "text"}, nil, label)
		countValue(chunk.At("index"), label+" index")
		stringValue(chunk.At("text"), label+" text")
	case "tool-call-delta":
		keys(chunk, []string{"type", "index", "id", "argumentsDelta"}, []string{"name"}, label)
		countValue(chunk.At("index"), label+" index")
		nonEmptyString(chunk.At("id"), label+" id")
		if !undef(chunk.At("name")) {
			stringValue(chunk.At("name"), label+" name")
		}
		stringValue(chunk.At("argumentsDelta"), label+" argumentsDelta")
	case "block-end":
		keys(chunk, []string{"type", "index", "block"}, nil, label)
		countValue(chunk.At("index"), label+" index")
		contentBlockValue(chunk.At("block"), label+" block", 1)
	case "usage":
		keys(chunk, []string{"type", "usage"}, nil, label)
		tokenUsageValue(chunk.At("usage"), label+" usage")
	case "finish":
		keys(chunk, []string{"type", "reason"}, []string{"replayState"}, label)
		finishReasonValue(chunk.At("reason"), label+" reason")
		if !undef(chunk.At("replayState")) {
			replayEnvelopeValue(chunk.At("replayState"), label+" replayState")
		}
	default:
		throwf("%s has unknown stream chunk type %s", label, sf.Stringify(chunk.At("type")))
	}
}

func finishReasonValue(value sf.Value, label string) {
	reason := record(value, label)
	kind := reason.At("kind")
	if kind == "aborted" || kind == "error" {
		keys(reason, []string{"kind", "failure"}, nil, label)
		llmFailureValue(reason.At("failure"), label+" failure")
		return
	}
	if kind == "stop" || kind == "tool-calls" || kind == "max-tokens" {
		keys(reason, []string{"kind"}, nil, label)
	}
	nonEmptyString(kind, label+" kind")
}

func replayEnvelopeValue(value sf.Value, label string) {
	replay := exactRecord(value, label, []string{"response"}, []string{"blocks"})
	if !undef(replay.At("blocks")) {
		if _, ok := sf.AsArray(replay.At("blocks")); !ok {
			throwf("%s blocks must be an array", label)
		}
	}
}

func turnEndReasonValue(value sf.Value, label string) {
	reason := record(value, label)
	switch reason.At("kind") {
	case "completed", "blocked", "max-tokens", "interrupted":
		keys(reason, []string{"kind"}, nil, label)
	case "aborted":
		keys(reason, []string{"kind", "reason"}, nil, label)
		cause := record(reason.At("reason"), label+" abort cause")
		if cause.At("kind") == "hook" {
			keys(cause, []string{"kind", "reason"}, nil, label+" abort cause")
			stringValue(cause.At("reason"), label+" abort reason")
		} else {
			keys(cause, []string{"kind"}, nil, label+" abort cause")
			literalValue(cause.At("kind"), strs("user", "parent", "disposed", "legacy"), label+" abort kind")
		}
	case "error":
		keys(reason, []string{"kind", "error"}, nil, label)
		llmFailureValue(reason.At("error"), label+" error")
	default:
		nonEmptyString(reason.At("kind"), label+" kind")
	}
}

func requestHeaderValue(value sf.Value, label string) {
	header := exactRecord(value, label, []string{"config"}, []string{"adapterDefaults", "system", "tools"})
	config := exactRecord(header.At("config"), label+" config", []string{"provider", "model"},
		[]string{"reasoningEffort", "temperature", "maxTokens", "stop"})
	nonEmptyString(config.At("provider"), label+" provider")
	nonEmptyString(config.At("model"), label+" model")
	if !undef(config.At("reasoningEffort")) {
		nonEmptyString(config.At("reasoningEffort"), label+" reasoningEffort")
	}
	if !undef(config.At("temperature")) {
		finiteNumberValue(config.At("temperature"), label+" temperature")
	}
	if !undef(config.At("maxTokens")) {
		positiveIntegerValue(config.At("maxTokens"), label+" maxTokens")
	}
	if !undef(config.At("stop")) {
		arrayValue(config.At("stop"), label+" stop", func(v sf.Value, l string) { stringValue(v, l) })
	}
	if !undef(header.At("adapterDefaults")) {
		defaults := exactRecord(header.At("adapterDefaults"), label+" adapterDefaults", nil, []string{"reasoningEffort", "maxTokens"})
		for _, key := range defaults.Keys() {
			literalValue(defaults.At(key), []sf.Value{true}, label+" adapterDefaults "+key)
			if !config.Has(key) {
				throwf("%s adapter default %s lacks config value", label, key)
			}
		}
	}
	if !undef(header.At("system")) {
		stringValue(header.At("system"), label+" system")
	}
	if !undef(header.At("tools")) {
		arrayValue(header.At("tools"), label+" tools", toolSchemaValue)
	}
}

func toolSchemaValue(value sf.Value, label string) {
	schema := exactRecord(value, label, []string{"name", "description", "parameters"}, nil)
	nonEmptyString(schema.At("name"), label+" name")
	stringValue(schema.At("description"), label+" description")
	record(schema.At("parameters"), label+" parameters")
}

func shadowedValue(data *sf.Object, eventSeq int, label string) {
	rng := exactRecord(data.At("shadowedRange"), label+" shadowedRange", []string{"start", "end"}, nil)
	start := earlierSeq(rng.At("start"), eventSeq, label+" shadowedRange start")
	end := earlierSeq(rng.At("end"), eventSeq, label+" shadowedRange end")
	seqs := seqArray(data.At("shadowedSeqs"), eventSeq, label+" shadowedSeqs", true)
	if !sf.StrictEqual(seqs[0], start) || !sf.StrictEqual(seqs[len(seqs)-1], end) {
		throwf("%s shadowedRange must match shadowedSeqs endpoints", label)
	}
	countValue(data.At("shadowedTokenCount"), label+" shadowedTokenCount")
}

func goalChangeValue(data *sf.Object, label string) {
	literalValue(data.At("kind"), strs("goal/change"), label+" kind")
	literalValue(data.At("version"), []sf.Value{1.0}, label+" version")
	if data.At("operation") == "clear" {
		keys(data, []string{"kind", "version", "operation", "cleared", "clearedAt"}, nil, label+" data")
		goalRefValue(data.At("cleared"), label+" cleared")
		countValue(data.At("clearedAt"), label+" clearedAt")
		return
	}
	keys(data, []string{"kind", "version", "operation", "goal", "roundsStarted", "createdAt", "updatedAt"}, nil, label+" data")
	literalValue(data.At("operation"), strs("create", "edit", "pause", "resume", "complete", "block"), label+" operation")
	goalSnapshotValue(data.At("goal"), label+" goal")
	countValue(data.At("roundsStarted"), label+" roundsStarted")
	countValue(data.At("createdAt"), label+" createdAt")
	countValue(data.At("updatedAt"), label+" updatedAt")
}

func goalRefValue(value sf.Value, label string) {
	ref := exactRecord(value, label, []string{"id", "revision"}, nil)
	nonEmptyString(ref.At("id"), label+" id")
	positiveIntegerValue(ref.At("revision"), label+" revision")
}

func goalSnapshotValue(value sf.Value, label string) {
	goal := exactRecord(value, label, []string{"id", "revision", "objective", "phase", "maxGoalRounds"}, []string{"blockedReason"})
	nonEmptyString(goal.At("id"), label+" id")
	positiveIntegerValue(goal.At("revision"), label+" revision")
	nonEmptyString(goal.At("objective"), label+" objective")
	literalValue(goal.At("phase"), strs("active", "paused", "blocked", "complete"), label+" phase")
	positiveIntegerValue(goal.At("maxGoalRounds"), label+" maxGoalRounds")
	if goal.At("phase") == "blocked" {
		reason := exactRecord(goal.At("blockedReason"), label+" blockedReason", []string{"code", "message"}, nil)
		nonEmptyString(reason.At("code"), label+" blocked code")
		nonEmptyString(reason.At("message"), label+" blocked message")
	} else if !undef(goal.At("blockedReason")) {
		throwf("%s blockedReason requires blocked phase", label)
	}
}

func scheduleChangeValue(data *sf.Object, label string) {
	literalValue(data.At("version"), []sf.Value{1.0}, label+" version")
	if data.At("operation") == "create" {
		keys(data, []string{"version", "operation", "schedule"}, nil, label+" data")
		scheduleRecordValue(data.At("schedule"), label+" schedule")
		return
	}
	var optional []string
	if data.At("operation") == "dispatch" {
		optional = []string{"acceptedAt"}
	}
	keys(data, []string{"version", "operation", "id"}, optional, label+" data")
	literalValue(data.At("operation"), strs("delete", "dispatch"), label+" operation")
	scheduleIDValue(data.At("id"), label+" id")
	if !undef(data.At("acceptedAt")) {
		instantValue(data.At("acceptedAt"), label+" acceptedAt")
	}
}

func scheduleRecordValue(value sf.Value, label string) {
	r := record(value, label)
	switch r.At("kind") {
	case "after":
		keys(r, []string{"id", "kind", "prompt", "afterSeconds", "scheduledAt"}, nil, label)
		positiveIntegerValue(r.At("afterSeconds"), label+" afterSeconds")
	case "at":
		keys(r, []string{"id", "kind", "prompt", "scheduledAt"}, nil, label)
	case "every":
		keys(r, []string{"id", "kind", "prompt", "everySeconds", "scheduledAt"}, nil, label)
		if positiveIntegerValue(r.At("everySeconds"), label+" everySeconds") < 300 {
			throwf("%s everySeconds must be at least 300", label)
		}
	default:
		throwf("%s has unknown schedule kind", label)
	}
	scheduleIDValue(r.At("id"), label+" id")
	nonEmptyString(r.At("prompt"), label+" prompt")
	instantValue(r.At("scheduledAt"), label+" scheduledAt")
}

func scheduleIDValue(value sf.Value, label string) {
	s := nonEmptyString(value, label)
	if jsTrim(s) != s {
		throwf("%s must not have surrounding whitespace", label)
	}
}

// jsTrim mirrors String.prototype.trim (JS whitespace and line terminators).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

var utcInstant = regexp.MustCompile(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d\.\d{3}Z$`)

// fourDigitYearAccepted mirrors @deepseek-ai/dsh-util-time fourDigitYearEpoch(value).kind === 'accepted'.
func fourDigitYearAccepted(value string) bool {
	if !utcInstant.MatchString(value) || strings.HasPrefix(value, "0000") {
		return false
	}
	t, err := time.Parse("2006-01-02T15:04:05.000Z", value)
	if err != nil {
		return false
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z") == value
}

func instantValue(value sf.Value, label string) {
	s, ok := value.(string)
	if !ok || !fourDigitYearAccepted(s) {
		throwf("%s must be a canonical UTC instant", label)
	}
}

func titleSourceValue(value sf.Value, label string) {
	source := record(value, label)
	if source.At("kind") == "provider" {
		keys(source, []string{"kind", "provider"}, []string{"model"}, label)
		nonEmptyString(source.At("provider"), label+" provider")
		if !undef(source.At("model")) {
			modelRouteValue(source.At("model"), label+" model")
		}
		return
	}
	keys(source, []string{"kind"}, nil, label)
	literalValue(source.At("kind"), strs("fallback", "user"), label+" kind")
}

func modelRouteValue(value sf.Value, label string) {
	route := exactRecord(value, label, []string{"provider", "model"}, nil)
	nonEmptyString(route.At("provider"), label+" provider")
	nonEmptyString(route.At("model"), label+" model")
}

// SubagentDescriptorVersions are the `subagent/descriptor` versions that format v0 logs contain.
var SubagentDescriptorVersions = []int{1, 2, 3}

func subagentDescriptorValue(data *sf.Object, label string) {
	literalValue(data.At("version"), []sf.Value{1.0, 2.0, 3.0}, label+" version")
	nonEmptyString(data.At("provider"), label+" provider")
	composition := []string{"agentProvider", "agentModel", "persona", "toolFilter"}
	if sf.StrictEqual(data.At("version"), 1) {
		keys(data, []string{"version", "provider", "label"}, composition, label+" data")
	} else if data.At("mode") == "one-shot" {
		keys(data, []string{"mode", "version", "provider"}, []string{"label"}, label+" data")
		if !undef(data.At("label")) {
			stringValue(data.At("label"), label+" label")
		}
		return
	} else {
		literalValue(data.At("mode"), strs("continuable"), label+" mode")
		optional := composition
		if sf.StrictEqual(data.At("version"), 3) {
			optional = append(append([]string(nil), composition...), "agentReasoningEffort")
		}
		keys(data, []string{"mode", "version", "provider", "label"}, optional, label+" data")
	}
	// Descriptor v1 and v2 writers defaulted each route member independently and did not reject empty strings.
	strict := sf.StrictEqual(data.At("version"), 3)
	stringField := func(v sf.Value, l string) { stringValue(v, l) }
	if strict {
		stringField = func(v sf.Value, l string) { nonEmptyString(v, l) }
	}
	stringField(data.At("label"), label+" label")
	for _, key := range []string{"agentProvider", "agentModel", "agentReasoningEffort", "persona"} {
		if !undef(data.At(key)) {
			stringField(data.At(key), label+" "+key)
		}
	}
	if strict && undef(data.At("agentProvider")) != undef(data.At("agentModel")) {
		throwf("%s agentProvider and agentModel must be paired", label)
	}
	if !undef(data.At("toolFilter")) {
		filter := exactRecord(data.At("toolFilter"), label+" toolFilter", nil, []string{"allow", "deny"})
		if undef(filter.At("allow")) && undef(filter.At("deny")) {
			throwf("%s toolFilter requires allow or deny", label)
		}
		if !undef(filter.At("allow")) {
			arrayValue(filter.At("allow"), label+" allow", stringField)
		}
		if !undef(filter.At("deny")) {
			arrayValue(filter.At("deny"), label+" deny", stringField)
		}
	}
}

func allowedModelsValue(value sf.Value, label string) {
	seen := map[string]bool{}
	routes := arrayValue(value, label, func(member sf.Value, memberLabel string) {
		route := exactRecord(member, memberLabel, []string{"provider", "model"}, nil)
		provider := nonEmptyString(route.At("provider"), memberLabel+" provider")
		model := nonEmptyString(route.At("model"), memberLabel+" model")
		key := provider + "\x00" + model
		if seen[key] {
			throwf("%s repeats route %s", label, key)
		}
		seen[key] = true
	})
	if len(routes) == 0 {
		throwf("%s must be non-empty", label)
	}
}

func teamSelector(data *sf.Object, label string) {
	literalValue(data.At("version"), []sf.Value{1.0}, label+" version")
	nonEmptyString(data.At("teamId"), label+" teamId")
}

func teamMemberValue(value sf.Value, label string) {
	member := exactRecord(value, label, []string{"id", "name", "description", "provider", "context", "phase"}, []string{"error"})
	nonEmptyString(member.At("id"), label+" id")
	stringValue(member.At("name"), label+" name")
	stringValue(member.At("description"), label+" description")
	stringValue(member.At("provider"), label+" provider")
	literalValue(member.At("context"), strs("fresh", "fork"), label+" context")
	literalValue(member.At("phase"), strs("provisioning", "active", "failed"), label+" phase")
	if !undef(member.At("error")) {
		stringValue(member.At("error"), label+" error")
	}
}

func teamTaskValue(value sf.Value, label string) {
	task := exactRecord(value, label,
		[]string{"id", "revision", "subject", "description", "status", "blockedBy", "writeScopes"},
		[]string{"ownerId"})
	nonEmptyString(task.At("id"), label+" id")
	positiveIntegerValue(task.At("revision"), label+" revision")
	stringValue(task.At("subject"), label+" subject")
	stringValue(task.At("description"), label+" description")
	literalValue(task.At("status"), strs("pending", "in_progress", "completed", "deleted"), label+" status")
	if !undef(task.At("ownerId")) {
		nonEmptyString(task.At("ownerId"), label+" ownerId")
	}
	arrayValue(task.At("blockedBy"), label+" blockedBy", func(v sf.Value, l string) { nonEmptyString(v, l) })
	arrayValue(task.At("writeScopes"), label+" writeScopes", func(v sf.Value, l string) { stringValue(v, l) })
}

func teamMessageValue(value sf.Value, label string, version int) {
	message := exactRecord(value, label, []string{"id", "senderId", "senderName", "targetId", "delivery", "content"}, nil)
	for _, key := range []string{"id", "senderId", "targetId"} {
		nonEmptyString(message.At(key), label+" "+key)
	}
	stringValue(message.At("senderName"), label+" senderName")
	literalValue(message.At("delivery"), strs("quiet", "wakeup"), label+" delivery")
	contentBlocksValue(message.At("content"), label+" content", version)
}

func workflowIdentity(data *sf.Object, label string) {
	nonEmptyString(data.At("runId"), label+" runId")
	positiveIntegerValue(data.At("seq"), label+" seq")
}

func deepSeekSearchBodyValue(value sf.Value, label string) {
	body := exactRecord(value, label, []string{"model", "max_tokens", "messages", "tools"}, nil)
	nonEmptyString(body.At("model"), label+" model")
	positiveIntegerValue(body.At("max_tokens"), label+" max_tokens")
	messages := arrayValue(body.At("messages"), label+" messages", func(member sf.Value, memberLabel string) {
		message := exactRecord(member, memberLabel, []string{"role", "content"}, nil)
		literalValue(message.At("role"), strs("user"), memberLabel+" role")
		content := arrayValue(message.At("content"), memberLabel+" content", func(block sf.Value, blockLabel string) {
			text := exactRecord(block, blockLabel, []string{"type", "text"}, nil)
			literalValue(text.At("type"), strs("text"), blockLabel+" type")
			stringValue(text.At("text"), blockLabel+" text")
		})
		if len(content) != 1 {
			throwf("%s content must contain one text block", memberLabel)
		}
	})
	if len(messages) != 1 {
		throwf("%s messages must contain one user message", label)
	}
	tools := arrayValue(body.At("tools"), label+" tools", func(member sf.Value, memberLabel string) {
		tool := exactRecord(member, memberLabel, []string{"type", "name", "max_uses"}, nil)
		literalValue(tool.At("type"), strs("web_search_20250305"), memberLabel+" type")
		literalValue(tool.At("name"), strs("web_search"), memberLabel+" name")
		positiveIntegerValue(tool.At("max_uses"), memberLabel+" max_uses")
	})
	if len(tools) != 1 {
		throwf("%s tools must contain one web search tool", label)
	}
}
