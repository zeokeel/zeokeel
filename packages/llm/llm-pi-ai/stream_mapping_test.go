// Port of the DSH specs that cover the pi-ai → dsh-llm mapping layer:
// packages/llm/llm-pi-ai/tests/convert.spec.ts `mapStopReason / mapUsage`
// and the completion/overflow cases next to it.

package llmpiai

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// assistantMessage is convert.spec.ts `assistant()`: a pi-ai assistant message
// for deepseek/deepseek-v4-flash.
func assistantMessage(stopReason string, options ...func(*piMessage)) *piMessage {
	message := &piMessage{
		Role: roleAssistant, API: "openai-completions", Provider: "deepseek",
		Model: "deepseek-v4-flash", StopReason: stopReason,
	}
	for _, apply := range options {
		apply(message)
	}
	return message
}

func withContent(blocks ...piContent) func(*piMessage) {
	return func(message *piMessage) { message.Content = blocks }
}

func withError(text string) func(*piMessage) {
	return func(message *piMessage) { message.ErrorMessage = strPtr(text) }
}

func withUsage(input, output, cacheRead, cacheWrite int) func(*piMessage) {
	return func(message *piMessage) {
		message.Usage = piUsage{
			Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite,
			TotalTokens: input + output + cacheRead + cacheWrite,
		}
	}
}

func TestMapStopReasonKinds(t *testing.T) {
	text := piContent{Type: piText, Text: "ok"}
	cases := []struct {
		stopReason string
		want       llm.FinishReason
	}{
		{"stop", llm.FinishReason{Kind: llm.FinishStop}},
		{"length", llm.FinishReason{Kind: llm.FinishMaxTokens}},
		{"toolUse", llm.FinishReason{Kind: llm.FinishToolCalls}},
		{"pending", failureReason(llm.FinishError, `pi-ai stream for model "deepseek-v4-flash" ended pending`, "PI_AI_ERROR")},
		{"deferred", failureReason(llm.FinishError, `pi-ai deferred response for model "deepseek-v4-flash" is not supported`, "PI_AI_ERROR")},
		{"aborted", failureReason(llm.FinishAborted, "pi-ai stream aborted", "ABORTED")},
	}
	for _, c := range cases {
		c := c
		t.Run(c.stopReason, func(t *testing.T) {
			got := mapStopReason(assistantMessage(c.stopReason, withContent(text)), 0)
			if !finishReasonEqual(got, c.want) {
				t.Fatalf("mapStopReason(%s) = %+v, want %+v", c.stopReason, got, c.want)
			}
		})
	}
}

func TestMapStopReasonEmptyResponseAndContent(t *testing.T) {
	empty := mapStopReason(assistantMessage("stop"), 0)
	if empty.Kind != llm.FinishError || empty.Failure == nil || empty.Failure.Code != llm.EmptyResponseCode {
		t.Fatalf("empty stop = %+v", empty)
	}
	if want := `model "deepseek-v4-flash" returned a completed response with no content`; empty.Failure.Message != want {
		t.Fatalf("empty stop message = %q, want %q", empty.Failure.Message, want)
	}
	thinkingOnly := mapStopReason(assistantMessage("stop", withContent(piContent{Type: piThinking, Thinking: "mull"})), 0)
	if thinkingOnly.Kind != llm.FinishStop {
		t.Fatalf("thinking-only stop = %+v", thinkingOnly)
	}
	missing := mapStopReason(assistantMessage("error"), 0)
	if missing.Failure == nil || missing.Failure.Message != "pi-ai stream error" || missing.Failure.Code != "PI_AI_ERROR" {
		t.Fatalf("error without message = %+v", missing)
	}
}

func TestMapStopReasonClassifiesRoutableErrors(t *testing.T) {
	cases := []struct {
		message string
		code    string
	}{
		{"HTTP 401: bad key", "AUTH"},
		{"HTTP 429: rate limit", "RATE_LIMIT"},
		{"HTTP 429: insufficient_quota", llm.QuotaExceededCode},
		{"OpenAI API error (429): You exceeded your current quota, please check your plan and billing details.", llm.QuotaExceededCode},
		{"HTTP 500: backend down", "SERVER"},
		{"provider timed out", "TIMEOUT"},
		{"ECONNRESET socket closed", "TRANSPORT"},
		{"HTTP 400: input exceeds the model context window limit", llm.ContextWindowExceededCode},
		{"HTTP 400: request too large for model context", llm.ContextWindowExceededCode},
		{"HTTP 400: invalid input: temperature exceeds maximum allowed value", "INVALID_REQUEST"},
		{"HTTP 413: Payload Too Large", "INVALID_REQUEST"},
		{"Failed to buffer the request body: length limit exceeded", "INVALID_REQUEST"},
		{"vector length limit exceeded", "PI_AI_ERROR"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.message, func(t *testing.T) {
			got := mapStopReason(assistantMessage("error", withError(c.message), withContent(piContent{Type: piText, Text: "x"})), 0)
			if got.Kind != llm.FinishError || got.Failure == nil || got.Failure.Code != c.code {
				t.Fatalf("mapStopReason(%q) = %+v, want code %s", c.message, got, c.code)
			}
			if got.Failure.Message != c.message {
				t.Fatalf("message = %q, want %q", got.Failure.Message, c.message)
			}
		})
	}
}

func TestMapStopReasonLeadingStatusWins(t *testing.T) {
	cases := []struct {
		label   string
		message string
		code    string
	}{
		{
			"a gateway 500 relaying an upstream 401",
			`500 {"error":{"origin":"upstream","message":"upstream returned an error response: User not found.","type":"upstream_error","code":"upstream_response_error","upstream":{"provider":"custom","status":401,"body":{"error":{"type":"<nil>","message":"User not found."},"type":"error"}}}}`,
			"SERVER",
		},
		{"a 502 quoting a non-retryable 400", `502 {"error":{"message":"upstream status 400"}}`, "SERVER"},
		{"a 400 quoting a retryable 429", `400 {"error":{"message":"upstream returned 429 Too Many Requests"}}`, "INVALID_REQUEST"},
		{"a 404 quoting a 403", `404 {"error":{"message":"upstream status 403"}}`, "PI_AI_ERROR"},
		{"a leading 401", `401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, "AUTH"},
		{"a leading 429", "429 Too Many Requests: slow down", "RATE_LIMIT"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.label, func(t *testing.T) {
			got := mapStopReason(assistantMessage("error", withError(c.message), withContent(piContent{Type: piText, Text: "x"})), 0)
			if got.Kind != llm.FinishError || got.Failure == nil || got.Failure.Code != c.code {
				t.Fatalf("code = %+v, want %s", got, c.code)
			}
			if got.Failure.Message != c.message {
				t.Fatalf("message = %q, want %q", got.Failure.Message, c.message)
			}
		})
	}
}

func TestMapStopReasonTransportWording(t *testing.T) {
	for _, message := range []string{
		"other side closed",
		"HTTP2 request did not get a response",
		"WebSocket closed unexpectedly",
		"terminated",
		"Premature close",
		"Anthropic stream ended before message_stop",
		"OpenAI Responses stream ended before a terminal response event",
		"openrouter stream ended without a terminal event",
		"Stream ended without finish_reason",
		"Google stream ended without a finish reason after receiving 2 chunks",
	} {
		message := message
		t.Run(message, func(t *testing.T) {
			got := mapStopReason(assistantMessage("error", withError(message), withContent(piContent{Type: piText, Text: "x"})), 0)
			if got.Failure == nil || got.Failure.Code != "TRANSPORT" {
				t.Fatalf("code = %+v, want TRANSPORT", got)
			}
		})
	}
}

func TestMapStopReasonOverflowClassification(t *testing.T) {
	overflow := func(message string) llm.FinishReason {
		return mapStopReason(assistantMessage("error", withError(message), withContent(piContent{Type: piText, Text: "x"})), 0)
	}
	if got := overflow("prompt is too long: 213462 tokens > 200000 maximum"); got.Failure == nil || got.Failure.Code != llm.ContextWindowExceededCode {
		t.Fatalf("prompt too long = %+v", got)
	}
	if got := overflow("ThrottlingException: Too many tokens, rate limit reached"); got.Failure == nil || got.Failure.Code != "RATE_LIMIT" {
		t.Fatalf("throttling = %+v", got)
	}
	// The pi-ai wording each protocol throws when the wire ends early.
	if got := overflow("400 (no body)"); got.Failure != nil && got.Failure.Code == llm.ContextWindowExceededCode {
		t.Fatalf("bodyless 400 without a cerebras provider must not be overflow: %+v", got)
	}
	cerebras := assistantMessage("error", withError("400 (no body)"), withContent(piContent{Type: piText, Text: "x"}))
	cerebras.Provider = "cerebras"
	if got := mapStopReason(cerebras, 0); got.Failure == nil || got.Failure.Code != llm.ContextWindowExceededCode {
		t.Fatalf("cerebras bodyless 400 = %+v", got)
	}
}

func TestMapStopReasonUsesResolvedContextWindow(t *testing.T) {
	silent := assistantMessage("stop", withUsage(101, 0, 0, 0), withContent(piContent{Type: piText, Text: "x"}))
	if got := mapStopReason(silent, 0); got.Kind != llm.FinishStop {
		t.Fatalf("no window = %+v", got)
	}
	got := mapStopReason(silent, 100)
	if got.Kind != llm.FinishError || got.Failure == nil || got.Failure.Code != llm.ContextWindowExceededCode {
		t.Fatalf("silent overflow = %+v", got)
	}
	if want := `pi-ai detected context overflow for model "deepseek-v4-flash"`; got.Failure.Message != want {
		t.Fatalf("silent overflow message = %q, want %q", got.Failure.Message, want)
	}
	truncated := assistantMessage("length", withUsage(80, 0, 19, 0))
	if got := mapStopReason(truncated, 0); got.Kind != llm.FinishMaxTokens {
		t.Fatalf("length without window = %+v", got)
	}
	if got := mapStopReason(truncated, 100); got.Failure == nil || got.Failure.Code != llm.ContextWindowExceededCode {
		t.Fatalf("length overflow = %+v", got)
	}
}

func TestMapUsageCounters(t *testing.T) {
	zero := mapUsage(piUsage{})
	if zero.InputTokens != 0 || zero.OutputTokens != 0 || zero.TotalTokens == nil || *zero.TotalTokens != 0 {
		t.Fatalf("zero usage = %+v", zero)
	}
	if zero.CacheReadTokens != nil || zero.CacheWriteTokens != nil {
		t.Fatalf("absent cache counters must stay unset: %+v", zero)
	}
	full := mapUsage(piUsage{Input: 12, Output: 9, CacheRead: 3, CacheWrite: 4, TotalTokens: 28})
	if full.InputTokens != 12 || full.OutputTokens != 9 || *full.TotalTokens != 28 {
		t.Fatalf("usage = %+v", full)
	}
	if full.CacheReadTokens == nil || *full.CacheReadTokens != 3 || full.CacheWriteTokens == nil || *full.CacheWriteTokens != 4 {
		t.Fatalf("cache usage = %+v", full)
	}
}

// finishReasonEqual compares kinds and, for failures, the message and code.
func finishReasonEqual(got, want llm.FinishReason) bool {
	if got.Kind != want.Kind {
		return false
	}
	if (got.Failure == nil) != (want.Failure == nil) {
		return false
	}
	if got.Failure == nil {
		return true
	}
	return got.Failure.Message == want.Failure.Message && got.Failure.Code == want.Failure.Code
}
