// Port of DSH packages/llm/llm-deepseek/tests/stream.spec.ts: protocol
// invariants at JSON/SSE boundaries, including partial and failed responses.
// testdata/text.sse and testdata/tool_use.sse are the spec's recorded frames
// (helpers.ts `sse(textEvents)` and the tool-use/usage case).

package llmdeepseek

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func intp(v int) *int { return &v }

func TestStreamsTextPresentInStartingBlock(t *testing.T) {
	te := textEvents()
	values := []ev{startEvent(), with(te[1], ev{"content_block": ev{"type": "text", "text": "initial"}}), te[3]}
	result, err := collect(translate(eventsOf(cat(values, endEvents())), testModel))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, chunk := range result {
		if chunk.Type == llm.ChunkTextDelta && chunk.Index == 0 && chunk.Text == "initial" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing initial text delta: %+v", result)
	}
	status := 400
	if got := ProviderError(map[string]any{"error": map[string]any{"code": "insufficient_balance"}}, &status, nil).Failure.Code; got != "QUOTA" {
		t.Fatalf("got %s", got)
	}
}

func TestFirstSeenBlocksRawToolJSONAndUsage(t *testing.T) {
	result := assembleStream(t, translate(parseSSE(bytes.NewReader(readFixture(t, "tool_use.sse")), func() {}), testModel))
	want := []llm.ContentBlock{llm.ReasoningBlock("first thought"), {Type: llm.BlockToolCall, ID: "call_1", Name: "read", Arguments: `{"path": "a"}`}}
	if !reflect.DeepEqual(result.blocks, want) {
		t.Fatalf("blocks = %+v", result.blocks)
	}
	usage := result.output[len(result.output)-2]
	wantUsage := llm.TokenUsage{InputTokens: 12, OutputTokens: 5, CacheReadTokens: intp(30), CacheWriteTokens: intp(7), TotalTokens: intp(54)}
	if usage.Type != llm.ChunkUsage || !reflect.DeepEqual(*usage.Usage, wantUsage) {
		t.Fatalf("usage = %+v", usage.Usage)
	}
	finish := result.output[len(result.output)-1]
	if finish.Type != llm.ChunkFinish || finish.Reason.Kind != llm.FinishToolCalls || finish.ReplayState == nil {
		t.Fatalf("finish = %+v", finish)
	}
	var blocks []map[string]any
	for _, raw := range finish.ReplayState.Blocks {
		var block map[string]any
		_ = json.Unmarshal(raw, &block)
		blocks = append(blocks, block)
	}
	if len(blocks) != 2 || blocks[0]["type"] != "reasoning" || blocks[0]["signature"] != "signature" || blocks[1]["type"] != "tool-call" {
		t.Fatalf("replay blocks = %v", blocks)
	}
	starts := []int{}
	for _, chunk := range result.output {
		if chunk.Type == llm.ChunkBlockStart {
			starts = append(starts, chunk.Index)
		}
	}
	if !reflect.DeepEqual(starts, []int{0, 1}) {
		t.Fatalf("starts = %v", starts)
	}
}

func TestStopReasonsAndForwardCompatibleEvents(t *testing.T) {
	for _, reason := range []string{"end_turn", "stop_sequence"} {
		te := textEvents()
		result, err := collect(translate(eventsOf(cat([]ev{startEvent(), {"type": "future_event"}}, te[1:4], endEvents(reason))), testModel))
		if err != nil {
			t.Fatal(err)
		}
		if last := result[len(result)-1]; last.Reason == nil || last.Reason.Kind != llm.FinishStop {
			t.Fatalf("%s: %+v", reason, last)
		}
	}
}

func TestRefusalReportsUsageThenFails(t *testing.T) {
	te := textEvents()
	output, err := collect(translate(eventsOf(cat(te[0:4], endEvents("refusal"))), testModel))
	wantCode(t, err, "CONTENT_REFUSED")
	last := output[len(output)-1]
	if last.Type != llm.ChunkUsage || !reflect.DeepEqual(*last.Usage, llm.TokenUsage{InputTokens: 12, OutputTokens: 5, TotalTokens: intp(17)}) {
		t.Fatalf("last = %+v", last)
	}
	blocked := ev{"type": "message_delta", "delta": ev{"stop_reason": "refusal", "stop_details": ev{"type": "refusal", "explanation": "blocked: messages.1.content.0"}}}
	_, err = collect(translate(eventsOf([]ev{startEvent(), blocked, {"type": "message_stop"}}), testModel))
	wantCode(t, err, "CONTENT_REFUSED")
	if !strings.Contains(err.Error(), "blocked: messages.1.content.0") {
		t.Fatal(err)
	}
}

func TestPreservesInitialToolInput(t *testing.T) {
	for _, input := range []string{`{}`, `{"key":"initial"}`} {
		var value any
		_ = json.Unmarshal([]byte(input), &value)
		result := assembleStream(t, translate(eventsOf(cat([]ev{startEvent(),
			{"type": "content_block_start", "index": 0, "content_block": ev{"type": "tool_use", "id": "a", "name": "read", "input": value}},
			{"type": "content_block_stop", "index": 0}}, endEvents("tool_use"))), testModel))
		if result.blocks[0].Arguments != input {
			t.Fatalf("got %q want %q", result.blocks[0].Arguments, input)
		}
	}
}

func TestSignatureOnlyThinkingAndTruncatedTools(t *testing.T) {
	result := assembleStream(t, translate(eventsOf(cat([]ev{startEvent(),
		{"type": "content_block_start", "index": 0, "content_block": ev{"type": "thinking", "thinking": ""}},
		{"type": "content_block_delta", "index": 0, "delta": ev{"type": "signature_delta", "signature": "opaque"}},
		{"type": "content_block_stop", "index": 0},
		{"type": "content_block_start", "index": 1, "content_block": ev{"type": "tool_use", "id": "a", "name": "read", "input": ev{}}},
		{"type": "content_block_delta", "index": 1, "delta": ev{"type": "input_json_delta", "partial_json": "{"}},
		{"type": "content_block_stop", "index": 1}}, endEvents("max_tokens"))), testModel))
	if !reflect.DeepEqual(result.blocks, []llm.ContentBlock{llm.ReasoningBlock("")}) {
		t.Fatalf("blocks = %+v", result.blocks)
	}
	if result.replay == nil || len(result.replay.Blocks) != 1 || !strings.Contains(string(result.replay.Blocks[0]), `"signature":"opaque"`) {
		t.Fatalf("replay = %+v", result.replay)
	}
}

func TestRejectsMalformedEvents(t *testing.T) {
	te := textEvents()
	start := startEvent()
	cases := [][]ev{
		{start, start},
		{te[1]},
		{start, with(te[1], ev{"index": -1})},
		{start, te[1], te[1]},
		{start, {"type": "content_block_stop", "index": 0}},
		{start, te[1], te[3], te[3]},
		{start, with(te[1], ev{"content_block": ev{"type": "text", "text": 2}})},
		{start, te[1], {"type": "content_block_delta", "index": 0, "delta": ev{"type": "thinking_delta", "thinking": "bad"}}},
		{start, {"type": "message_delta", "delta": ev{"stop_reason": "mystery"}}},
		{start, {"type": "message_stop"}},
		cat([]ev{start, te[1]}, endEvents()),
		{start, {"type": "message_delta", "delta": ev{}, "usage": ev{"input_tokens": -1}}},
		{start, {"type": "message_delta", "delta": ev{"stop_reason": "end_turn"}}, te[1]},
		{start, {"type": "content_block_start", "index": 0, "content_block": ev{"type": "tool_use", "id": "", "name": "read", "input": ev{}}}},
		{start, {"type": "content_block_start", "index": 0, "content_block": ev{"type": "tool_use", "id": "x", "name": "read", "input": []any{}}}},
	}
	for i, values := range cases {
		_, err := collect(translate(eventsOf(values), testModel))
		if codeOf(err) != "MALFORMED_RESPONSE" {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	for _, partial := range []string{"{", "[]"} {
		_, err := collect(translate(eventsOf(cat([]ev{start,
			{"type": "content_block_start", "index": 0, "content_block": ev{"type": "tool_use", "id": "a", "name": "read", "input": ev{}}},
			{"type": "content_block_delta", "index": 0, "delta": ev{"type": "input_json_delta", "partial_json": partial}},
			{"type": "content_block_stop", "index": 0}}, endEvents("tool_use"))), testModel))
		wantCode(t, err, "MALFORMED_RESPONSE")
	}
}

func TestRefusesUnsupportedEmptyAndPrematureEOF(t *testing.T) {
	_, err := collect(translate(eventsOf([]ev{startEvent(), {"type": "content_block_start", "index": 0, "content_block": ev{"type": "redacted_thinking", "data": "x"}}}), testModel))
	wantCode(t, err, "UNSUPPORTED_CONTENT")
	_, err = collect(translate(eventsOf(cat([]ev{startEvent()}, endEvents())), testModel))
	wantCode(t, err, "EMPTY_RESPONSE")
	te := textEvents()
	_, err = collect(translate(eventsOf(te[:len(te)-1]), testModel))
	wantCode(t, err, "STREAM_CLOSED")
}

// byteReader yields one byte per Read (DSH `bytewise`).
type byteReader struct{ data []byte }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	p[0] = r.data[0]
	r.data = r.data[1:]
	return 1, nil
}

func readSSE(text string, bytewise bool) ([]llm.StreamChunk, int, error) {
	var body io.Reader = strings.NewReader(text)
	if bytewise {
		body = &byteReader{data: []byte(text)}
	}
	activity := 0
	result, err := collect(translate(parseSSE(body, func() { activity++ }), testModel))
	return result, activity, err
}

func TestSSEFramesUTF8SplitAtEveryByte(t *testing.T) {
	text := "\uFEFF: heartbeat\r\n\r\n" + strings.ReplaceAll(sseText(append([]ev{{"type": "ping"}}, textEvents()...)), "\n", "\r\n")
	result, activity, err := readSSE(text, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, chunk := range result {
		found = found || (chunk.Type == llm.ChunkTextDelta && chunk.Text == "Hello 世界")
	}
	if !found || activity != len(textEvents())+2 {
		t.Fatalf("found=%v activity=%d", found, activity)
	}
}

func TestSSERecordedFixture(t *testing.T) {
	result, _, err := readSSE(string(readFixture(t, "text.sse")), false)
	if err != nil {
		t.Fatal(err)
	}
	if result[len(result)-1].Type != llm.ChunkFinish {
		t.Fatalf("%+v", result)
	}
}

func TestSSERejectsMalformed(t *testing.T) {
	for _, text := range []string{"data: not-json\n\n", "data: []\n\n", "event: ping\ndata: {\"type\":\"other\"}\n\n", "data: {}\n\n"} {
		_, _, err := readSSE(text, false)
		wantCode(t, err, "MALFORMED_RESPONSE")
	}
	_, _, err := readSSE(strings.TrimRight(sseText(textEvents()), "\n"), false)
	wantCode(t, err, "STREAM_CLOSED")
	_, _, err = readSSE(sseText([]ev{{"type": "error", "error": ev{"type": "overloaded_error", "message": "busy"}}}), false)
	wantCode(t, err, "SERVER")
}

func TestProviderErrorClassification(t *testing.T) {
	cases := []struct {
		status *int
		error  map[string]any
		code   string
	}{
		{intp(401), nil, "AUTH"}, {intp(403), nil, "AUTH"}, {intp(402), nil, "QUOTA"}, {intp(429), nil, "RATE_LIMIT"},
		{intp(400), nil, "INVALID_REQUEST"}, {intp(413), nil, "INVALID_REQUEST"}, {intp(503), nil, "SERVER"}, {intp(404), nil, "HTTP_404"},
		{nil, map[string]any{"type": "authentication_error"}, "AUTH"}, {nil, map[string]any{"type": "rate_limit_error"}, "RATE_LIMIT"},
		{nil, map[string]any{"type": "invalid_request_error"}, "INVALID_REQUEST"}, {nil, nil, "SERVER"},
		{intp(400), map[string]any{"message": "maximum context length exceeded"}, "CONTEXT_WINDOW_EXCEEDED"},
		{intp(400), map[string]any{"message": "insufficient balance"}, "QUOTA"},
	}
	for _, c := range cases {
		errorValue := map[string]any{}
		for k, v := range c.error {
			errorValue[k] = v
		}
		if got := ProviderError(map[string]any{"error": errorValue}, c.status, nil).Failure.Code; got != c.code {
			t.Fatalf("%v %v: got %s want %s", c.status, c.error, got, c.code)
		}
	}
}

func TestProviderErrorRequestIdentityAndRetryAfter(t *testing.T) {
	failure := ProviderError(nil, intp(429), http.Header{"Retry-After": {"2"}, "Request-Id": {"r1"}}).Failure
	if failure.RequestID != "r1" || failure.ProviderRetryAfterMs == nil || *failure.ProviderRetryAfterMs != 2000 {
		t.Fatalf("%+v", failure)
	}
	date := time.Now().Add(60 * time.Second).UTC().Format(http.TimeFormat)
	failure = ProviderError(map[string]any{}, intp(503), http.Header{"Retry-After": {date}, "X-Request-Id": {"r2"}}).Failure
	if failure.ProviderRetryAfterMs == nil || *failure.ProviderRetryAfterMs <= 0 {
		t.Fatalf("%+v", failure)
	}
	failure = ProviderError(map[string]any{}, intp(500), http.Header{"Retry-After": {"invalid"}, "X-Deepseek-Request-Id": {"r3"}}).Failure
	if failure.RequestID != "r3" || failure.ProviderRetryAfterMs != nil {
		t.Fatalf("%+v", failure)
	}
}
