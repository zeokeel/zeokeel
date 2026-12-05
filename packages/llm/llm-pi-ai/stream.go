// Port of DSH packages/llm/llm-pi-ai/src/stream.ts, with pi-ai's
// utils/overflow.js isContextOverflow.

package llmpiai

import (
	"context"
	"iter"
	"regexp"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// mapUsage is stream.ts mapUsage.
func mapUsage(usage piUsage) llm.TokenUsage {
	out := llm.TokenUsage{InputTokens: usage.Input, OutputTokens: usage.Output, TotalTokens: intPtr(usage.TotalTokens)}
	if usage.CacheRead > 0 {
		out.CacheReadTokens = intPtr(usage.CacheRead)
	}
	if usage.CacheWrite > 0 {
		out.CacheWriteTokens = intPtr(usage.CacheWrite)
	}
	return out
}

var (
	leadingHTTPStatus = regexp.MustCompile(`^[45]\d\d\b`)
	authStatus        = regexp.MustCompile(`\b(?:401|403)\b`)
	rateStatus        = regexp.MustCompile(`\b429\b`)
	rateText          = regexp.MustCompile(`(?i)rate.?limit`)
	tooLargeStatus    = regexp.MustCompile(`\b413\b`)
	tooLargeText      = regexp.MustCompile(`(?i)failed to buffer the request body:\s*length limit exceeded|payload too large|request body too large`)
	badRequestStatus  = regexp.MustCompile(`\b400\b`)
	badRequestText    = regexp.MustCompile(`(?i)invalid.?request`)
	serverStatus      = regexp.MustCompile(`\b5\d\d\b`)
	timeoutText       = regexp.MustCompile(`(?i)\btime(?:d)?\s*out\b|timeout`)
	streamEndedText   = regexp.MustCompile(`(?i)stream ended (?:before|without)\b`)
	transportText     = regexp.MustCompile(`(?i)\b(?:network|connection|socket|fetch)\b|\bECONN[A-Z]+\b`)
	transportClosed   = regexp.MustCompile(`(?i)\b(?:other side closed|HTTP2 request did not get a response|WebSocket closed unexpectedly)\b`)
	transportTerm     = regexp.MustCompile(`(?i)\bterminated\b|premature close`)
)

// classifyPiAiError is stream.ts classifyPiAiError.
func classifyPiAiError(message string) string {
	statusSource := message
	if m := leadingHTTPStatus.FindString(message); m != "" {
		statusSource = m
	}
	switch {
	case authStatus.MatchString(statusSource):
		return "AUTH"
	case llm.IsQuotaExceededError(message):
		return llm.QuotaExceededCode
	case rateStatus.MatchString(statusSource) || rateText.MatchString(message):
		return "RATE_LIMIT"
	case tooLargeStatus.MatchString(statusSource) || tooLargeText.MatchString(message):
		return "INVALID_REQUEST"
	case badRequestStatus.MatchString(statusSource) || badRequestText.MatchString(message):
		return "INVALID_REQUEST"
	case serverStatus.MatchString(statusSource):
		return "SERVER"
	case timeoutText.MatchString(message):
		return "TIMEOUT"
	case streamEndedText.MatchString(message):
		return "TRANSPORT"
	case transportText.MatchString(message) || transportClosed.MatchString(message) || transportTerm.MatchString(message):
		return "TRANSPORT"
	}
	return "PI_AI_ERROR"
}

var overflowPatterns = func() []*regexp.Regexp {
	sources := []string{
		`prompt (?:is )?too long`,
		`prompt exceeds max length`,
		`(?:^|[^a-z0-9_])request_too_large(?:$|[^a-z0-9_])`,
		`input is too long for requested model`,
		`exceeds the context window`,
		`exceeds (?:the )?(?:model'?s )?maximum context length(?: of [\d,]+ tokens?|\s*\([\d,]+\))`,
		`context window exceeded`,
		`input token count.*exceeds the maximum`,
		`maximum prompt length is \d+`,
		`reduce the length of the messages`,
		`maximum context length is \d+ tokens`,
		`exceeds (?:the )?maximum allowed input length of [\d,]+ tokens?`,
		`input \(\d+ tokens\) is longer than the model'?s context length \(\d+ tokens\)`,
		`exceeds the limit of \d+`,
		`exceeds the available context size`,
		`greater than the context length`,
		`context window exceeds limit`,
		`exceeded model token limit`,
		`too large for model with \d+ maximum context length`,
		`prompt has [\d,]+ tokens?, but the configured context size is [\d,]+ tokens?`,
		`model_context_window_exceeded`,
		`prompt too long; exceeded (?:max )?context length`,
		`range of input length should be`,
		`context[_ ]length[_ ]exceeded`,
		`too many tokens`,
		`token limit exceeded`,
		`^(?:[\w -]+ API error \(413\):|413(?:\s|:|$))`,
	}
	out := make([]*regexp.Regexp, len(sources))
	for i, s := range sources {
		out[i] = regexp.MustCompile(`(?i)` + s)
	}
	return out
}()

var (
	cerebrasBodylessOverflow = regexp.MustCompile(`(?i)^4(?:00|13)\s*(?:status code)?\s*\(no body\)`)
	nonOverflowPatterns      = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(Throttling error|Service unavailable):`),
		regexp.MustCompile(`(?i)rate limit`),
		regexp.MustCompile(`(?i)too many requests`),
	}
)

// isContextOverflow is pi-ai utils/overflow.js isContextOverflow.
func isContextOverflow(message *piMessage, contextWindow int) bool {
	if message.StopReason == "error" && message.ErrorMessage != nil && *message.ErrorMessage != "" {
		text := *message.ErrorMessage
		nonOverflow := false
		for _, p := range nonOverflowPatterns {
			if p.MatchString(text) {
				nonOverflow = true
			}
		}
		if !nonOverflow {
			for _, p := range overflowPatterns {
				if p.MatchString(text) {
					return true
				}
			}
			if message.Provider == "cerebras" && cerebrasBodylessOverflow.MatchString(text) {
				return true
			}
		}
	}
	input := message.Usage.Input + message.Usage.CacheRead
	if contextWindow > 0 && message.StopReason == "stop" && input > contextWindow {
		return true
	}
	if contextWindow > 0 && message.StopReason == "length" && message.Usage.Output == 0 && float64(input) >= float64(contextWindow)*0.99 {
		return true
	}
	return false
}

func failureReason(kind llm.FinishKind, message, code string) llm.FinishReason {
	return llm.FinishReason{Kind: kind, Failure: &llm.LlmFailure{Message: message, Code: code}}
}

// mapStopReason is stream.ts mapStopReason.
func mapStopReason(message *piMessage, contextWindow int) llm.FinishReason {
	harnessOverflow := message.StopReason == "error" && message.ErrorMessage != nil && llm.IsContextWindowExceededError(*message.ErrorMessage)
	if isContextOverflow(message, contextWindow) || harnessOverflow {
		text := `pi-ai detected context overflow for model "` + message.Model + `"`
		if message.ErrorMessage != nil {
			text = *message.ErrorMessage
		}
		return failureReason(llm.FinishError, text, llm.ContextWindowExceededCode)
	}
	switch message.StopReason {
	case "stop":
		if len(message.Content) == 0 {
			return failureReason(llm.FinishError, `model "`+message.Model+`" returned a completed response with no content`, llm.EmptyResponseCode)
		}
		return llm.FinishReason{Kind: llm.FinishStop}
	case "length":
		return llm.FinishReason{Kind: llm.FinishMaxTokens}
	case "toolUse":
		return llm.FinishReason{Kind: llm.FinishToolCalls}
	case "pending":
		return failureReason(llm.FinishError, `pi-ai stream for model "`+message.Model+`" ended pending`, "PI_AI_ERROR")
	case "deferred":
		return failureReason(llm.FinishError, `pi-ai deferred response for model "`+message.Model+`" is not supported`, "PI_AI_ERROR")
	case "aborted":
		text := "pi-ai stream aborted"
		if message.ErrorMessage != nil {
			text = *message.ErrorMessage
		}
		return failureReason(llm.FinishAborted, text, "ABORTED")
	}
	text := "pi-ai stream error"
	if message.ErrorMessage != nil {
		text = *message.ErrorMessage
	}
	return failureReason(llm.FinishError, text, classifyPiAiError(text))
}

// toStreamChunks is stream.ts toStreamChunks.
func toStreamChunks(events iter.Seq[piEvent], contextWindow int, callerSignal context.Context, requestedModel, prefixDigest string) iter.Seq2[llm.StreamChunk, error] {
	return func(yield func(llm.StreamChunk, error) bool) {
		type toolID struct{ id, name string }
		toolIDs := map[int]toolID{}
		var argumentsError *string
		for event := range events {
			var chunk llm.StreamChunk
			switch event.Type {
			case "text_start":
				chunk = llm.BlockStartChunk(event.ContentIndex, llm.BlockText)
			case "text_delta":
				chunk = llm.TextDeltaChunk(event.ContentIndex, event.Delta)
			case "text_end":
				chunk = llm.BlockEndChunk(event.ContentIndex, llm.TextBlock(event.Content))
			case "thinking_start":
				chunk = llm.BlockStartChunk(event.ContentIndex, llm.BlockReasoning)
			case "thinking_delta":
				chunk = llm.ReasoningDeltaChunk(event.ContentIndex, event.Delta)
			case "thinking_end":
				chunk = llm.BlockEndChunk(event.ContentIndex, llm.ReasoningBlock(event.Content))
			case "toolcall_start":
				toolIDs[event.ContentIndex] = toolID{event.ToolID, event.ToolName}
				chunk = llm.BlockStartChunk(event.ContentIndex, llm.BlockToolCall)
			case "toolcall_delta":
				known := toolIDs[event.ContentIndex]
				var name *string
				if known.name != "" {
					name = strPtr(known.name)
				}
				chunk = llm.ToolCallDeltaChunk(event.ContentIndex, llm.ToolCallID(known.id), name, event.Delta)
			case "toolcall_end":
				call := event.ToolCall
				if call.ArgumentsError != nil {
					if argumentsError == nil {
						argumentsError = strPtr(`Tool call "` + call.Name + `": ` + *call.ArgumentsError)
					}
					continue
				}
				args := call.Arguments
				if args == nil {
					args = newJSObject()
				}
				chunk = llm.BlockEndChunk(event.ContentIndex, llm.ToolCallBlock(llm.ToolCallID(call.ID), call.Name, jsStringify(args)))
			case "done":
				if !yield(llm.UsageChunk(mapUsage(event.Message.Usage)), nil) {
					return
				}
				if argumentsError != nil && event.Message.StopReason != "length" {
					yield(llm.StreamChunk{}, llm.NewLlmError(*argumentsError, "INVALID_TOOL_ARGUMENTS", nil))
					return
				}
				yield(llm.FinishChunk(mapStopReason(event.Message, contextWindow), toPiReplayState(event.Message, requestedModel, prefixDigest)), nil)
				return
			case "error":
				if !yield(llm.UsageChunk(mapUsage(event.Message.Usage)), nil) {
					return
				}
				message := event.Message
				if callerSignal != nil && callerSignal.Err() != nil {
					next := *message
					next.StopReason = "aborted"
					message = &next
				}
				yield(llm.FinishChunk(mapStopReason(message, contextWindow), nil), nil)
				return
			default:
				continue
			}
			if !yield(chunk, nil) {
				return
			}
		}
		yield(llm.StreamChunk{}, llm.NewLlmError("pi-ai event stream ended without done/error", "STREAM_CLOSED", nil))
	}
}
