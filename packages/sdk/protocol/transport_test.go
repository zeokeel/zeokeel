// Port of DSH packages/sdk/protocol/tests/transport.spec.ts.

package protocol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// transportPair builds two transports wired to each other over buffered local
// pipes (the stand-in for Node's PassThrough). aToB carries frames written by a
// toward b; bToA carries frames written by b toward a.
func transportPair(t *testing.T) (a, b *LineTransport, aToB, bToA *memPipe) {
	t.Helper()
	aToB = newMemPipe()
	bToA = newMemPipe()
	a = NewLineTransport(bToA, aToB)
	b = NewLineTransport(aToB, bToA)
	t.Cleanup(func() {
		a.Close()
		b.Close()
		aToB.Close()
		bToA.Close()
	})
	return a, b, aToB, bToA
}

// soloTransport builds one started transport whose peer side is the test:
// toTransport is the transport's input, fromTransport its output.
func soloTransport(t *testing.T) (transport *LineTransport, toTransport, fromTransport *memPipe) {
	t.Helper()
	toTransport = newMemPipe()
	fromTransport = newMemPipe()
	transport = NewLineTransport(toTransport, fromTransport)
	transport.Start()
	t.Cleanup(func() {
		transport.Close()
		toTransport.Close()
		fromTransport.Close()
	})
	return transport, toTransport, fromTransport
}

func mustWait(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func writeLine(t *testing.T, writer io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(writer, line+"\n"); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func readLine(t *testing.T, buffered *bufio.Reader) string {
	t.Helper()
	line, err := buffered.ReadString('\n')
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return strings.TrimSpace(line)
}

func decodeObject(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

func pendingCount(transport *LineTransport) int {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return len(transport.pending)
}

func TestBidirectionalRequestsAndNotifications(t *testing.T) {
	a, b, _, _ := transportPair(t)
	var mu sync.Mutex
	var notifications []map[string]any

	a.OnRequest(func(method string, params json.RawMessage) (any, error) {
		if method != "echo" {
			t.Errorf("method = %q, want echo", method)
		}
		return map[string]any{"echoed": params}, nil
	})
	b.OnNotification(func(method string, params json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		notifications = append(notifications, map[string]any{"method": method, "params": decodeObject(t, params)})
	})
	a.Start()
	b.Start()

	response, err := b.Request(context.Background(), "echo", map[string]any{"value": 42})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	echoed, _ := decodeObject(t, response)["echoed"].(map[string]any)
	if echoed["value"] != float64(42) {
		t.Fatalf("echoed = %v", echoed)
	}

	a.Notify("session.status", map[string]any{"sessionId": "main", "status": "idle"})
	a.Notify("heartbeat", nil)
	mustWait(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(notifications) == 2
	})
	mu.Lock()
	defer mu.Unlock()
	if notifications[0]["method"] != "session.status" {
		t.Fatalf("first notification = %v", notifications[0])
	}
	if status := notifications[0]["params"].(map[string]any)["status"]; status != "idle" {
		t.Fatalf("status = %v", status)
	}
	if notifications[1]["method"] != "heartbeat" {
		t.Fatalf("second notification = %v", notifications[1])
	}
	if len(notifications[1]["params"].(map[string]any)) != 0 {
		t.Fatalf("heartbeat params = %v", notifications[1]["params"])
	}
}

func TestRemoteRequestErrorsKeepTheirWireCode(t *testing.T) {
	a, b, _, _ := transportPair(t)
	a.OnRequest(func(string, json.RawMessage) (any, error) { return nil, errors.New("handler boom") })
	a.Start()
	b.Start()

	_, err := b.Request(context.Background(), "explode", map[string]any{})
	var response *ResponseError
	if !errors.As(err, &response) {
		t.Fatalf("error = %v, want *ResponseError", err)
	}
	if response.Message != "handler boom" || response.Code == nil || *response.Code != -32603 || response.Data != nil {
		t.Fatalf("error = %+v", response)
	}
}

func TestPreAbortedContextRegistersNoPendingState(t *testing.T) {
	_, b, _, _ := transportPair(t)
	b.Start()
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("already gone"))
	if _, err := b.Request(ctx, "never-sent", map[string]any{}); err == nil || err.Error() != "already gone" {
		t.Fatalf("error = %v, want already gone", err)
	}
	if pending := pendingCount(b); pending != 0 {
		t.Fatalf("pending = %d, want 0", pending)
	}
}

func TestAbandonPendingRequestOnAbort(t *testing.T) {
	_, b, _, _ := transportPair(t)
	b.Start()
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := b.Request(ctx, "never-answered", map[string]any{})
		done <- err
	}()
	mustWait(t, time.Second, func() bool { return pendingCount(b) == 1 })
	cancel(AbortCause("plain-string-reason"))
	select {
	case err := <-done:
		if err == nil || err.Error() != "JSON-RPC request aborted: plain-string-reason" {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not settle")
	}
	// The abandonment removed the pending entry: nothing is retained for a
	// response that may never come.
	if pending := pendingCount(b); pending != 0 {
		t.Fatalf("pending = %d, want 0", pending)
	}
}

func TestPreservesStructuredErrorData(t *testing.T) {
	b, toB, fromB := soloTransport(t)
	buffered := bufio.NewReader(fromB)

	type outcome struct {
		result json.RawMessage
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := b.Request(context.Background(), "remote-error-data", map[string]any{})
		done <- outcome{result, err}
	}()
	var request struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(readLine(t, buffered)), &request); err != nil || request.ID == "" {
		t.Fatalf("request id = %q (%v)", request.ID, err)
	}
	writeLine(t, toB, `{"jsonrpc":"2.0","id":`+quote(request.ID)+`,"error":{"code":7,"message":"structured","data":{"detail":"x"}}}`)

	settled := <-done
	var response *ResponseError
	if !errors.As(settled.err, &response) {
		t.Fatalf("error = %v, want *ResponseError", settled.err)
	}
	if response.Code == nil || *response.Code != 7 || response.Message != "structured" {
		t.Fatalf("error = %+v", response)
	}
	data := decodeObject(t, response.Data)
	if data["detail"] != "x" {
		t.Fatalf("data = %s", response.Data)
	}
}

func TestStringifiesNonErrorHandlerFailure(t *testing.T) {
	a, b, _, _ := transportPair(t)
	a.OnRequest(func(string, json.RawMessage) (any, error) { return nil, errors.New("string boom") })
	a.Start()
	b.Start()
	if _, err := b.Request(context.Background(), "explode-string", map[string]any{}); err == nil || err.Error() != "string boom" {
		t.Fatalf("error = %v", err)
	}
}

func TestMethodNotFoundWithoutHandler(t *testing.T) {
	a, b, _, _ := transportPair(t)
	a.Start()
	b.Start()
	if _, err := b.Request(context.Background(), "missing", map[string]any{}); err == nil || err.Error() != "method not found: missing" {
		t.Fatalf("error = %v", err)
	}
}

func TestNormalizesNonObjectParamsAndDropsUnhandledNotifications(t *testing.T) {
	b, toB, fromB := soloTransport(t)
	type seen struct {
		method string
		params string
	}
	got := make(chan seen, 4)
	b.OnRequest(func(method string, params json.RawMessage) (any, error) {
		got <- seen{method, string(params)}
		return map[string]any{"ok": true}, nil
	})

	writeLine(t, toB, `{"jsonrpc":"2.0","method":"ignored"}`)
	writeLine(t, toB, `{"jsonrpc":"2.0","id":7,"method":"array-params","params":[]}`)
	call := <-got
	if call.method != "array-params" || call.params != "{}" {
		t.Fatalf("call = %+v", call)
	}
	want := `{"jsonrpc":"2.0","id":7,"result":{"ok":true}}`
	if response := readLine(t, bufio.NewReader(fromB)); response != want {
		t.Fatalf("response = %s, want %s", response, want)
	}
}

func TestIgnoresMalformedFramesAndAcceptsNotificationsWithoutParams(t *testing.T) {
	b, toB, _ := soloPair(t)
	var mu sync.Mutex
	var notifications []string
	b.OnNotification(func(method string, params json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		notifications = append(notifications, method+" "+string(params))
	})
	b.Start()
	b.Start()

	writeLine(t, toB, "not json")
	writeLine(t, toB, "")
	writeLine(t, toB, "null")
	writeLine(t, toB, `{"jsonrpc":"2.0","params":{}}`)
	writeLine(t, toB, `{"jsonrpc":"2.0","method":"tick"}`)
	writeLine(t, toB, `{"jsonrpc":"2.0","method":"string-chunk"}`)
	mustWait(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(notifications) == 2
	})
	mu.Lock()
	defer mu.Unlock()
	if notifications[0] != "tick {}" || notifications[1] != "string-chunk {}" {
		t.Fatalf("notifications = %v", notifications)
	}
}

func TestPreservesMultibyteUTF8AcrossChunkBoundaries(t *testing.T) {
	input := newChunkPipe()
	transport := NewLineTransport(input, &pipeBuffer{})
	var mu sync.Mutex
	var notifications []string
	transport.OnNotification(func(method string, params json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		notifications = append(notifications, method+" "+string(params))
	})
	transport.Start()

	frame := `{"jsonrpc":"2.0","method":"message","params":{"text":"你好"}}` + "\n"
	frameBytes := []byte(frame)
	index := strings.Index(frame, "你")
	input.push(frameBytes[:index+1])
	input.push(frameBytes[index+1:])
	mustWait(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(notifications) == 1
	})
	mu.Lock()
	defer mu.Unlock()
	if notifications[0] != `message {"text":"你好"}` {
		t.Fatalf("notification = %q", notifications[0])
	}
	transport.Close()
}

func TestFlushWaitsForEarlierWrites(t *testing.T) {
	output := &slowWriter{}
	transport := NewLineTransport(&pipeBuffer{}, output)
	transport.Notify("tick", nil)
	if err := transport.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	want := []string{"start:frame", "finish:frame", "start:barrier", "finish:barrier"}
	output.mu.Lock()
	defer output.mu.Unlock()
	if len(output.events) != len(want) {
		t.Fatalf("events = %v", output.events)
	}
	for i := range want {
		if output.events[i] != want[i] {
			t.Fatalf("events = %v, want %v", output.events, want)
		}
	}
	transport.Close()
}

func TestFlushReportsOutputFailure(t *testing.T) {
	transport := NewLineTransport(&pipeBuffer{}, failingFlushWriter{})
	if err := transport.Flush(); err == nil || err.Error() != "flush failed" {
		t.Fatalf("error = %v", err)
	}
}

func TestRejectsPendingRequestsWhenInputCloses(t *testing.T) {
	_, b, aToB, _ := transportPair(t)
	b.Start()

	done := make(chan error, 1)
	go func() {
		_, err := b.Request(context.Background(), "never-replies", map[string]any{})
		done <- err
	}()
	mustWait(t, time.Second, func() bool { return pendingCount(b) == 1 })
	if err := aToB.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	if err := <-done; err == nil || err.Error() != "JSON-RPC input closed" {
		t.Fatalf("error = %v", err)
	}
	if _, err := b.Request(context.Background(), "after-eof", map[string]any{}); err == nil || err.Error() != "JSON-RPC input closed" {
		t.Fatalf("later error = %v", err)
	}
}

func TestRejectsPendingRequestsWhenInputErrors(t *testing.T) {
	failing := newFailingReader()
	transport := NewLineTransport(failing, &pipeBuffer{})
	transport.Start()
	done := make(chan error, 1)
	go func() {
		_, err := transport.Request(context.Background(), "never-replies", map[string]any{})
		done <- err
	}()
	mustWait(t, time.Second, func() bool { return pendingCount(transport) == 1 })
	failing.fail(errors.New("input broke"))
	if err := <-done; err == nil || err.Error() != "input broke" {
		t.Fatalf("error = %v", err)
	}
	if _, err := transport.Request(context.Background(), "after-error", map[string]any{}); err == nil || err.Error() != "input broke" {
		t.Fatalf("later error = %v", err)
	}
	transport.Close()
}

func TestRejectsPendingRequestsWhenTransportCloses(t *testing.T) {
	_, b, _, _ := transportPair(t)
	done := make(chan error, 1)
	go func() {
		_, err := b.Request(context.Background(), "never-replies", map[string]any{})
		done <- err
	}()
	mustWait(t, time.Second, func() bool { return pendingCount(b) == 1 })
	b.Close()
	if err := <-done; err == nil || err.Error() != "JSON-RPC transport closed" {
		t.Fatalf("error = %v", err)
	}
	if _, err := b.Request(context.Background(), "after-close", map[string]any{}); err == nil || err.Error() != "JSON-RPC transport closed" {
		t.Fatalf("later error = %v", err)
	}
}

func TestRejectsRequestWhenWritingTheFrameFails(t *testing.T) {
	transport := NewLineTransport(&pipeBuffer{}, failingWriteWriter{message: "write exploded"})
	if _, err := transport.Request(context.Background(), "write-fails", map[string]any{}); err == nil || err.Error() != "write exploded" {
		t.Fatalf("error = %v", err)
	}
	if pending := pendingCount(transport); pending != 0 {
		t.Fatalf("pending = %d, want 0", pending)
	}
}

func TestFallsBackToTheMalformedErrorMessage(t *testing.T) {
	b, toB, fromB := soloTransport(t)
	buffered := bufio.NewReader(fromB)
	done := make(chan error, 1)
	go func() {
		_, err := b.Request(context.Background(), "remote-error", map[string]any{})
		done <- err
	}()
	var request struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(readLine(t, buffered)), &request); err != nil {
		t.Fatalf("request frame: %v", err)
	}
	writeLine(t, toB, `{"jsonrpc":"2.0","id":`+quote(request.ID)+`,"error":{}}`)
	if err := <-done; err == nil || err.Error() != "JSON-RPC error" {
		t.Fatalf("error = %v", err)
	}
}

func TestIgnoresResponsesWithoutAPendingRequest(t *testing.T) {
	b, toB, _ := soloPair(t)
	writeLine(t, toB, `{"jsonrpc":"2.0","id":"unknown","result":{"ignored":true}}`)
	time.Sleep(10 * time.Millisecond)
	if pending := pendingCount(b); pending != 0 {
		t.Fatalf("pending = %d", pending)
	}
}

func TestUnterminatedFinalLineIsDropped(t *testing.T) {
	input := &pipeBuffer{}
	_, _ = input.Write([]byte(`{"jsonrpc":"2.0","method":"kept"}` + "\n" + `{"jsonrpc":"2.0","method":"dropped"}`))
	transport := NewLineTransport(input, &pipeBuffer{})
	var mu sync.Mutex
	var notifications []string
	transport.OnNotification(func(method string, _ json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		notifications = append(notifications, method)
	})
	transport.Start()
	mustWait(t, time.Second, func() bool {
		transport.mu.Lock()
		defer transport.mu.Unlock()
		return transport.failure != nil
	})
	mu.Lock()
	defer mu.Unlock()
	if len(notifications) != 1 || notifications[0] != "kept" {
		t.Fatalf("notifications = %v", notifications)
	}
}

// soloPair builds a started transport whose peer side the test writes into.
func soloPair(t *testing.T) (transport *LineTransport, toTransport, fromTransport *memPipe) {
	return soloTransport(t)
}

// --- test doubles -------------------------------------------------------

func quote(value string) string {
	payload, _ := json.Marshal(value)
	return string(payload)
}

// memPipe is a buffered in-memory byte pipe: writes never block (the Node
// stream behavior the DSH spec relies on), reads wait for data, and Close makes
// the reader observe EOF.
type memPipe struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	closed bool
}

func newMemPipe() *memPipe {
	pipe := &memPipe{}
	pipe.cond = sync.NewCond(&pipe.mu)
	return pipe
}

func (p *memPipe) Write(chunk []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	p.buf = append(p.buf, chunk...)
	p.cond.Broadcast()
	return len(chunk), nil
}

func (p *memPipe) Read(chunk []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.buf) == 0 && !p.closed {
		p.cond.Wait()
	}
	if len(p.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(chunk, p.buf)
	p.buf = p.buf[n:]
	return n, nil
}

func (p *memPipe) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.cond.Broadcast()
	return nil
}

type pipeBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *pipeBuffer) Write(chunk []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, chunk...)
	return len(chunk), nil
}

func (b *pipeBuffer) Read(chunk []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(chunk, b.buf)
	b.buf = b.buf[n:]
	return n, nil
}

// chunkPipe delivers pushed chunks to a blocked reader.
type chunkPipe struct {
	chunks chan []byte
}

func newChunkPipe() *chunkPipe {
	return &chunkPipe{chunks: make(chan []byte, 8)}
}

func (p *chunkPipe) push(chunk []byte) { p.chunks <- chunk }

func (p *chunkPipe) Read(chunk []byte) (int, error) {
	next := <-p.chunks
	return copy(chunk, next), nil
}

type failingReader struct{ failures chan error }

func newFailingReader() *failingReader {
	return &failingReader{failures: make(chan error, 1)}
}

func (r *failingReader) fail(err error) { r.failures <- err }

func (r *failingReader) Read([]byte) (int, error) { return 0, <-r.failures }

type failingWriteWriter struct{ message string }

func (w failingWriteWriter) Write([]byte) (int, error) { return 0, errors.New(w.message) }

type failingFlushWriter struct{}

func (failingFlushWriter) Write(chunk []byte) (int, error) { return len(chunk), nil }
func (failingFlushWriter) Flush() error                    { return errors.New("flush failed") }

type slowWriter struct {
	mu     sync.Mutex
	events []string
}

func (w *slowWriter) record(label string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, label)
}

func (w *slowWriter) Write(chunk []byte) (int, error) {
	w.record("start:frame")
	time.Sleep(5 * time.Millisecond)
	w.record("finish:frame")
	return len(chunk), nil
}

func (w *slowWriter) Flush() error {
	w.record("start:barrier")
	time.Sleep(5 * time.Millisecond)
	w.record("finish:barrier")
	return nil
}
