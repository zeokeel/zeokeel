// Port of DSH packages/bundle/headless/src/json-stream.ts.
//
// `--json` run projection: a bounded, ordered event stream derived from one
// Agent's durable Session events. Every projected event is a commit point: text
// and reasoning come from committed `assistant/message` content, never from a live
// attempt that may still be retried or discarded, so the stream never carries
// content the durable log does not contain.

package headless

import (
	"encoding/json"
	"math"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Default per-string and per-key caps applied to every bounded projected payload.
const (
	// MaxStringBytes is the default per-string and per-key cap.
	MaxStringBytes = 8 * 1024
	// MaxEventBytes is the default cap on one projected event's serialized bytes,
	// newline included; the terminal `final` is exempt.
	MaxEventBytes = 32 * 1024
	// lineTerminatorBytes is what every newline-delimited writer appends.
	lineTerminatorBytes = 1
	// maxDepth is the maximum container depth one payload keeps before the tail
	// is cut.
	maxDepth = 64
)

// JsonSink is the stdout sink a projection writes newline-delimited events to.
type JsonSink interface {
	// Write writes one chunk of the event stream.
	Write(chunk string) (int, error)
}

// JSONProjectionOptions are the tunables for ProjectJSONRun; zero fields use the
// defaults.
type JSONProjectionOptions struct {
	// Cwd is the working directory reported by the opening `session` event.
	Cwd string
	// MaxStringBytes is the per-string and per-key byte cap; longer values are
	// truncated and flagged.
	MaxStringBytes int
}

// JSONProjection is the live handle of one `--json` projection.
type JSONProjection struct {
	// Finish writes the answer and durable turn reason; a nil reason reports no
	// terminal turn.
	Finish func(text string, reason *session.TurnEndReason)
	// Dispose stops observing the Session.
	Dispose func()
}

// boundState is the mutable truncation state threaded through one payload bound.
type boundState struct{ truncated bool }

// truncateUTF8 truncates text to at most maxBytes, dropping a split trailing
// character.
func truncateUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := text[:maxBytes]
	for len(cut) > 0 && !isUTF8Boundary(cut, len(cut)) {
		if cut[len(cut)-1] < 0x80 || cut[len(cut)-1] >= 0xC0 {
			// A complete character ends here; the split byte belongs to the next.
			break
		}
		cut = cut[:len(cut)-1]
	}
	return strings.ToValidUTF8(cut, "")
}

// isUTF8Boundary reports whether position index starts a character (text[index]
// is not a continuation byte).
func isUTF8Boundary(text string, index int) bool {
	if index >= len(text) {
		return true
	}
	return text[index]&0xC0 != 0x80
}

// boundKey caps one object key, flagging the payload when it was cut.
func boundKey(key string, maxBytes int, state *boundState) string {
	if len(key) <= maxBytes {
		return key
	}
	state.truncated = true
	return truncateUTF8(key, maxBytes)
}

// BoundValue recursively caps every string in one JSON-serializable value, keys
// included.
func BoundValue(value any, maxBytes int, state *boundState, depth int) any {
	switch typed := value.(type) {
	case string:
		if len(typed) <= maxBytes {
			return typed
		}
		state.truncated = true
		return truncateUTF8(typed, maxBytes)
	case []any:
		if depth >= maxDepth {
			state.truncated = true
			return "[truncated: depth]"
		}
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, BoundValue(item, maxBytes, state, depth+1))
		}
		return out
	case map[string]any:
		if depth >= maxDepth {
			state.truncated = true
			return "[truncated: depth]"
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(typed))
		for _, key := range keys {
			out[boundKey(key, maxBytes, state)] = BoundValue(typed[key], maxBytes, state, depth+1)
		}
		return out
	case json.RawMessage:
		var decoded any
		if json.Unmarshal(typed, &decoded) == nil {
			return BoundValue(decoded, maxBytes, state, depth+1)
		}
		return string(typed)
	default:
		return value
	}
}

// boundJSONEvent bounds every string and key in one projected payload, adding
// `truncated: true` when any was cut.
func boundJSONEvent(event map[string]any, maxStringBytes int) map[string]any {
	state := &boundState{}
	bounded, _ := BoundValue(event, maxStringBytes, state, 0).(map[string]any)
	if bounded == nil {
		bounded = map[string]any{}
	}
	if state.truncated {
		bounded["truncated"] = true
	}
	return bounded
}

// BoundJSONLine serializes one projected payload under both limits: every string
// and key is capped at maxStringBytes (0 = default), and the serialized line at
// maxEventBytes (0 = default). The line cap reserves the newline the writer
// appends. When the line is still too long, scalar fields survive and structured
// fields are dropped; when even those are too long, only `type` and `truncated`
// remain.
func BoundJSONLine(event map[string]any, maxStringBytes, maxEventBytes int) string {
	if maxStringBytes <= 0 {
		maxStringBytes = MaxStringBytes
	}
	if maxEventBytes <= 0 {
		maxEventBytes = MaxEventBytes
	}
	limit := maxEventBytes - lineTerminatorBytes
	bounded := boundJSONEvent(event, maxStringBytes)
	line := marshalString(bounded)
	if len(line) <= limit {
		return line
	}
	scalars := map[string]any{}
	for key, value := range bounded {
		switch value.(type) {
		case map[string]any, []any:
			continue
		default:
			scalars[key] = value
		}
	}
	scalars["truncated"] = true
	short := marshalString(scalars)
	if len(short) <= limit {
		return short
	}
	return marshalString(map[string]any{"type": bounded["type"], "truncated": true})
}

// marshalString serializes a value, falling back to a type-only stub.
func marshalString(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `{"type":"error","truncated":true}`
	}
	return string(encoded)
}

// parseArguments parses raw tool-call arguments as the executor does: empty input
// is `{}`, invalid or non-round-trippable JSON (a non-finite number) stays text.
func parseArguments(raw string) any {
	if raw == "" {
		return map[string]any{}
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return raw
	}
	if containsNonFinite(parsed) {
		return raw
	}
	return parsed
}

// containsNonFinite reports a number that JSON.stringify would report as null.
func containsNonFinite(value any) bool {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		return err != nil || math.IsInf(number, 0) || math.IsNaN(number)
	case []any:
		for _, item := range typed {
			if containsNonFinite(item) {
				return true
			}
		}
	case map[string]any:
		for _, item := range typed {
			if containsNonFinite(item) {
				return true
			}
		}
	}
	return false
}

// resultText joins the text blocks of a tool result's model-facing content.
func resultText(blocks []llm.ContentBlock) string {
	var text strings.Builder
	for _, block := range blocks {
		if block.Type == llm.BlockText {
			text.WriteString(block.Text)
		}
	}
	return text.String()
}

// stepUsage is provider token accounting for one step.
type stepUsage struct {
	usage    *llm.TokenUsage
	complete bool
}

// addUsage accumulates one step's usage across its attempts. An attempt that
// reports no sample makes the step total unknowable, so the step omits usage
// entirely rather than publish a partial sum as if it were complete.
func addUsage(state stepUsage, next *llm.TokenUsage) stepUsage {
	if next == nil {
		return stepUsage{usage: state.usage, complete: false}
	}
	if state.usage == nil {
		return stepUsage{usage: next, complete: state.complete}
	}
	total := state.usage
	sum := func(a, b int) int { return a + b }
	merged := *total
	merged.InputTokens = sum(total.InputTokens, next.InputTokens)
	merged.OutputTokens = sum(total.OutputTokens, next.OutputTokens)
	merged.TotalTokens = mergeOptional(total.TotalTokens, next.TotalTokens)
	merged.CacheReadTokens = mergeOptional(total.CacheReadTokens, next.CacheReadTokens)
	merged.CacheWriteTokens = mergeOptional(total.CacheWriteTokens, next.CacheWriteTokens)
	merged.ReasoningTokens = mergeOptional(total.ReasoningTokens, next.ReasoningTokens)
	return stepUsage{usage: &merged, complete: state.complete}
}

// streamUsage is DSH's `streamUsage`: the usage the provider reported in one
// attempt's stream, or nil when the attempt reported no sample.
func streamUsage(records []llm.AssistantStreamRecord) *llm.TokenUsage {
	for index := len(records) - 1; index >= 0; index-- {
		chunk := records[index].Chunk
		if chunk == nil || chunk.Type != llm.ChunkUsage || chunk.Usage == nil {
			continue
		}
		usage := *chunk.Usage
		return &usage
	}
	return nil
}

// mergeOptional adds two optional counters, absent when either is absent.
func mergeOptional(a, b *int) *int {
	if a == nil || b == nil {
		return nil
	}
	sum := *a + *b
	return &sum
}

// ProjectJSONRun projects one Agent's run as newline-delimited JSON on sink.
//
// The opening `session` event is written before the subscription starts, so a
// caller must invoke this before submitting the task.
func ProjectJSONRun(
	ctx cordis.Context,
	agent coreagent.Agent,
	sink JsonSink,
	options JSONProjectionOptions,
) (*JSONProjection, error) {
	maxStringBytes := options.MaxStringBytes
	if maxStringBytes <= 0 {
		maxStringBytes = MaxStringBytes
	}
	disposed := false
	usage := stepUsage{complete: true}
	write := func(event map[string]any) {
		_, _ = sink.Write(BoundJSONLine(event, maxStringBytes, 0) + "\n")
	}
	disposer, err := session.OnEvent(ctx, func(current *session.Session, event session.SessionEvent) {
		if current != agent.Session() || disposed {
			return
		}
		switch event.Type {
		case session.EventTurnStart:
			var data session.TurnStartData
			if event.DecodeData(&data) == nil {
				write(map[string]any{"type": "status", "phase": "turn_start", "turn": data.Turn})
			}
		case session.EventStepStart:
			var data session.StepData
			if event.DecodeData(&data) == nil {
				write(map[string]any{"type": "status", "phase": "step_start", "turn": data.Turn, "step": data.Step})
			}
		case session.EventAssistantAttempt:
			var data session.AssistantAttemptData
			if event.DecodeData(&data) == nil {
				// A retried attempt has no committed message; its billed tokens live
				// only in the stream, so accumulate the attempt's own usage sample.
				usage = addUsage(usage, streamUsage(data.Stream))
			}
		case session.EventAssistantMessage:
			var data session.AssistantMessageData
			if event.DecodeData(&data) != nil {
				return
			}
			usage = addUsage(usage, data.Usage)
			for _, block := range data.Message.Content {
				switch block.Type {
				case llm.BlockReasoning:
					write(map[string]any{"type": "thinking", "text": block.Text})
				case llm.BlockText:
					write(map[string]any{"type": "text", "text": block.Text})
				}
			}
		case session.EventStepEnd:
			var data session.StepData
			if event.DecodeData(&data) != nil {
				return
			}
			event := map[string]any{
				"type": "status", "phase": "step_end", "turn": data.Turn, "step": data.Step,
			}
			if usage.complete && usage.usage != nil {
				encoded, _ := json.Marshal(usage.usage)
				var decoded any
				_ = json.Unmarshal(encoded, &decoded)
				event["usage"] = decoded
			}
			usage = stepUsage{complete: true}
			write(event)
		case session.EventTurnEnd:
			var data session.TurnEndData
			if event.DecodeData(&data) == nil {
				encoded, _ := json.Marshal(data.Reason)
				var reason any
				_ = json.Unmarshal(encoded, &reason)
				write(map[string]any{"type": "status", "phase": "turn_end", "turn": data.Turn, "reason": reason})
			}
		case session.EventToolCall:
			var data session.ToolCallData
			if event.DecodeData(&data) == nil {
				write(map[string]any{
					"type": "tool_call", "callId": string(data.CallID), "tool": data.Name,
					"input": parseArguments(data.Arguments),
				})
			}
		case session.EventToolResult:
			// Compaction replaces older results in the surface; those are history,
			// not this run's output.
			if event.SurfaceOp != nil && event.SurfaceOp.Replace {
				return
			}
			var data session.ToolResultData
			if event.DecodeData(&data) != nil {
				return
			}
			status := "completed"
			if data.Message.IsError != nil && *data.Message.IsError {
				status = "error"
			}
			payload := map[string]any{
				"type": "tool_result", "callId": string(data.Message.ToolCallID),
				"status": status, "result": resultText(data.Message.Content),
			}
			if data.Error != nil {
				encoded, _ := json.Marshal(data.Error)
				var decoded any
				_ = json.Unmarshal(encoded, &decoded)
				payload["error"] = decoded
			}
			write(payload)
		}
	})
	if err != nil {
		return nil, err
	}
	cwd := options.Cwd
	if cwd == "" {
		cwd = processCwd()
	}
	write(map[string]any{"type": "session", "sessionId": string(agent.ID()), "cwd": cwd})
	return &JSONProjection{
		Finish: func(text string, reason *session.TurnEndReason) {
			// The answer is the lossless terminal contract, so it is not truncated.
			if disposed {
				return
			}
			var encodedReason any
			if reason != nil {
				encoded, _ := json.Marshal(reason)
				_ = json.Unmarshal(encoded, &encodedReason)
			}
			payload := map[string]any{
				"type": "final", "sessionId": string(agent.ID()), "reason": encodedReason, "text": text,
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				return
			}
			_, _ = sink.Write(string(encoded) + "\n")
		},
		Dispose: func() {
			disposed = true
			disposer.Dispose()
		},
	}, nil
}
