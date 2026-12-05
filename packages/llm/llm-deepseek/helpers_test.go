// Port of DSH packages/llm/llm-deepseek/tests/helpers.ts (fixtures and
// loopback transport).

package llmdeepseek

import (
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const testModel = "deepseek-v4-flash"

type ev = map[string]any

func startEvent() ev {
	return ev{"type": "message_start", "message": ev{"id": "msg_1", "model": testModel, "usage": ev{"input_tokens": 12, "output_tokens": 1}}}
}

func endEvents(reason ...string) []ev {
	stop := "end_turn"
	if len(reason) > 0 {
		stop = reason[0]
	}
	return []ev{
		{"type": "message_delta", "delta": ev{"stop_reason": stop}, "usage": ev{"output_tokens": 5}},
		{"type": "message_stop"},
	}
}

func textEvents() []ev {
	return append([]ev{startEvent(),
		{"type": "content_block_start", "index": 0, "content_block": ev{"type": "text", "text": ""}},
		{"type": "content_block_delta", "index": 0, "delta": ev{"type": "text_delta", "text": "Hello 世界"}},
		{"type": "content_block_stop", "index": 0}}, endEvents()...)
}

func with(base ev, overrides ev) ev {
	out := ev{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func cat(parts ...[]ev) []ev {
	out := []ev{}
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

// sseText formats events as `event: type\ndata: json\n\n` frames.
func sseText(events []ev) string {
	var b strings.Builder
	for _, event := range events {
		data, _ := json.Marshal(event)
		eventType, _ := event["type"].(string)
		b.WriteString("event: " + eventType + "\ndata: " + string(data) + "\n\n")
	}
	return b.String()
}

// eventsOf feeds values as already-framed events (DSH `events()`).
func eventsOf(values []ev) iter.Seq2[sseEvent, error] {
	return parseSSE(strings.NewReader(sseText(values)), func() {})
}

func collect(stream llm.ChunkStream) ([]llm.StreamChunk, error) {
	out := []llm.StreamChunk{}
	for chunk, err := range stream {
		if err != nil {
			return out, err
		}
		out = append(out, chunk)
	}
	return out, nil
}

type assembled struct {
	output []llm.StreamChunk
	blocks []llm.ContentBlock
	replay *llm.ReplayEnvelope
}

func assembleStream(t *testing.T, stream llm.ChunkStream) assembled {
	t.Helper()
	output, err := collect(stream)
	if err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	assembler := llm.NewBlockAssembler()
	for _, chunk := range output {
		if err := assembler.Push(chunk); err != nil {
			t.Fatal(err)
		}
	}
	replay, err := assembler.ReplayState()
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := assembler.Blocks()
	if err != nil {
		t.Fatal(err)
	}
	return assembled{output: output, blocks: blocks, replay: replay}
}

func codeOf(err error) string {
	var carrier llm.LlmFailureCarrier
	if errors.As(err, &carrier) {
		return carrier.LlmFailure().Code
	}
	return ""
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %s, got success", code)
	}
	if got := codeOf(err); got != code {
		t.Fatalf("want code %s, got %q (%v)", code, got, err)
	}
}

// recorded is one request the loopback endpoint saw.
type recorded struct {
	Path    string
	Headers http.Header
	Body    []byte
}

// loopback is an httptest Messages endpoint recording each model request.
type loopback struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recorded
}

func (l *loopback) URL() string { return l.Server.URL + "/anthropic" }

func (l *loopback) Requests() []recorded {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]recorded{}, l.requests...)
}

// newLoopback serves reply for Messages and listing (when non-nil) for GET /models.
func newLoopback(t *testing.T, reply func(w http.ResponseWriter, count int), listing any) *loopback {
	t.Helper()
	if reply == nil {
		reply = func(w http.ResponseWriter, _ int) { _, _ = io.WriteString(w, sseText(textEvents())) }
	}
	l := &loopback{}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if listing != nil && r.Method == http.MethodGet && r.URL.Path == "/models" {
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(listing)
			return
		}
		body, _ := io.ReadAll(r.Body)
		l.mu.Lock()
		l.requests = append(l.requests, recorded{Path: r.URL.RequestURI(), Headers: r.Header.Clone(), Body: body})
		count := len(l.requests)
		l.mu.Unlock()
		w.Header().Set("content-type", "text/event-stream")
		reply(&requestWriter{ResponseWriter: w, request: r}, count)
	}))
	t.Cleanup(l.Close)
	return l
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// requestWriter carries the request beside its response writer.
type requestWriter struct {
	http.ResponseWriter
	request *http.Request
}

func (w *requestWriter) Flush() { w.ResponseWriter.(http.Flusher).Flush() }
