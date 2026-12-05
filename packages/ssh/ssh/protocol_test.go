// Ports DSH packages/ssh/ssh/tests/protocol.spec.ts,
// protocol-boundaries.spec.ts, protocol-disposal.spec.ts,
// management-capacity.spec.ts (subset) and identifiers.spec.ts.

package ssh

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// pipePair is two connected peers over in-memory pipes (DSH PassThrough pair).
func pipePair(t *testing.T, limit, pending int, handler RequestHandler) (client, server *SshRpcPeer) {
	t.Helper()
	inboundR, inboundW := io.Pipe()
	outboundR, outboundW := io.Pipe()
	server = NewSshRpcPeer(outboundR, inboundW, limit, pending, handler)
	client = NewSshRpcPeer(inboundR, outboundW, limit, pending, nil)
	t.Cleanup(func() { client.Close(nil); server.Close(nil) })
	return client, server
}

func frameBytes(value any) []byte {
	body, _ := json.Marshal(value)
	out := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(out, uint32(len(body)))
	copy(out[4:], body)
	return out
}

// rawPeer exposes the raw transport ends of one peer.
type rawPeer struct {
	peer   *SshRpcPeer
	input  *io.PipeWriter
	output *io.PipeReader
}

func newRawPeer(t *testing.T, limit, pending int, handler RequestHandler) rawPeer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := NewSshRpcPeer(inR, outW, limit, pending, handler)
	t.Cleanup(func() { p.Close(nil) })
	return rawPeer{peer: p, input: inW, output: outR}
}

func closedWith(t *testing.T, p *SshRpcPeer) error {
	t.Helper()
	select {
	case <-p.Done():
		return p.Failure()
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not close")
		return nil
	}
}

func TestValidatesResponsesAndRetainsTypedOperationErrors(t *testing.T) {
	client, _ := pipePair(t, 4096, 8, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		if method == "write" {
			return nil, dshfs.NewFsError("stale", "FS_STALE_VERSION", nil)
		}
		var value struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return value.Value, nil
	})
	got, err := Call(context.Background(), client, "echo", map[string]string{"value": "a\x00b\n中文"}, String)
	if err != nil || got != "a\x00b\n中文" {
		t.Fatal(got, err)
	}
	_, err = Call(context.Background(), client, "write", map[string]any{}, Null)
	var remote *RemoteOperationError
	if !errors.As(err, &remote) || remote.Code != "FS_STALE_VERSION" || remote.Message != "stale" {
		t.Fatal(err)
	}
	if _, err := Call(context.Background(), client, "echo", map[string]string{"value": "not a number"}, Null); err == nil {
		t.Fatal("expected validation failure")
	}
}

func TestRejectsExcessiveLengthsBeforeWaitingForThePayload(t *testing.T) {
	p := newRawPeer(t, 64, 2, nil)
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, 65)
	go func() { _, _ = p.input.Write(header) }()
	if err := closedWith(t, p.peer); err.Error() != "SSH helper sent an invalid frame length" {
		t.Fatal(err)
	}
}

func TestCancelsAnAdmittedOperationWithoutReplayingIt(t *testing.T) {
	entered := make(chan struct{})
	aborted := make(chan struct{})
	var calls int
	var mu sync.Mutex
	client, _ := pipePair(t, 4096, 8, func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		close(entered)
		<-ctx.Done()
		close(aborted)
		return nil, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := Call(ctx, client, "mutate", map[string]any{}, Null); result <- err }()
	<-entered
	cancel()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "not rolled back") {
		t.Fatal(err)
	}
	<-aborted
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestReportsAnUnknownOutcomeWhenAConnectionDisappearsAfterAdmission(t *testing.T) {
	entered := make(chan struct{})
	client, server := pipePair(t, 4096, 8, func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		close(entered)
		<-ctx.Done()
		return nil, nil
	})
	result := make(chan error, 1)
	go func() { _, err := Call(context.Background(), client, "write", map[string]any{}, Null); result <- err }()
	<-entered
	client.Close(nil)
	server.Close(nil)
	if err := <-result; err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatal(err)
	}
	if NewRemoteOperationError("remote failure", "FS_IO_ERROR").Code != "FS_IO_ERROR" {
		t.Fatal()
	}
}

func TestRejectsAnAlreadyAbortedCallBeforeTransmittingAnyRequest(t *testing.T) {
	p := newRawPeer(t, 4096, 8, nil)
	written := make(chan int, 1)
	go func() {
		buffer := make([]byte, 64)
		n, _ := p.output.Read(buffer)
		written <- n
	}()
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("caller cancelled before allocation")
	cancel(reason)
	if _, err := p.peer.Request(ctx, "read", map[string]any{}); err != reason {
		t.Fatal(err)
	}
	select {
	case n := <-written:
		t.Fatal("transmitted", n)
	case <-time.After(50 * time.Millisecond):
	}
}

func readFrame(t *testing.T, r io.Reader) map[string]any {
	t.Helper()
	header := make([]byte, 4)
	if _, err := io.ReadFull(r, header); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint32(header))
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out
}

func TestBoundsPendingCallsWithoutEvictingAnAdmittedRequest(t *testing.T) {
	p := newRawPeer(t, 4096, 1, nil)
	first := make(chan string, 1)
	go func() {
		value, _ := Call(context.Background(), p.peer, "read", map[string]any{}, String)
		first <- value
	}()
	request := readFrame(t, p.output)
	if _, err := p.peer.Request(context.Background(), "read", map[string]any{}); err == nil || !strings.Contains(err.Error(), "pending request limit") {
		t.Fatal(err)
	}
	go func() {
		_, _ = p.input.Write(frameBytes(map[string]any{"type": "result", "id": request["id"], "value": "first response"}))
	}()
	if got := <-first; got != "first response" {
		t.Fatal(got)
	}
}

func TestRefusesAnOversizedOutboundFrameBeforeWritingToTheTransport(t *testing.T) {
	p := newRawPeer(t, 128, 8, nil)
	if _, err := p.peer.Request(context.Background(), "write", map[string]string{"content": strings.Repeat("x", 256)}); err == nil || !strings.Contains(err.Error(), "frame or write queue limit") {
		t.Fatal(err)
	}
}

func TestBoundsQueuedBytesWhileTheFirstFrameIsBackpressured(t *testing.T) {
	p := newRawPeer(t, 256, 8, nil) // nobody reads output: writes block
	results := make(chan error, 2)
	for _, c := range []string{"a", "b"} {
		go func() {
			_, err := p.peer.Request(context.Background(), "write", map[string]string{"content": strings.Repeat(c, 100)})
			results <- err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.peer.mu.Lock()
		queued := p.peer.queuedBytes
		p.peer.mu.Unlock()
		if queued > 200 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := p.peer.Request(context.Background(), "write", map[string]string{"content": strings.Repeat("c", 100)}); err == nil || !strings.Contains(err.Error(), "frame or write queue limit") {
		t.Fatal(err)
	}
	p.peer.Close(nil)
	for range 2 {
		if err := <-results; err == nil {
			t.Fatal("expected rejection")
		}
	}
}

func TestReportsIOErrorsToPendingRequests(t *testing.T) {
	for _, which := range []string{"input", "output"} {
		t.Run(which, func(t *testing.T) {
			p := newRawPeer(t, 4096, 8, nil)
			if which == "output" {
				go func() { readFrame(t, p.output) }()
			}
			result := make(chan error, 1)
			go func() { _, err := p.peer.Request(context.Background(), "read", map[string]any{}); result <- err }()
			time.Sleep(20 * time.Millisecond)
			failure := errors.New("I/O failure")
			if which == "input" {
				p.input.CloseWithError(failure)
			} else {
				p.output.CloseWithError(failure)
				// The next write observes the failure.
				go func() { _, _ = p.peer.Request(context.Background(), "read", map[string]any{}) }()
			}
			if err := <-result; err == nil || !strings.Contains(err.Error(), "I/O failure") {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectsIncomingPayloadLengthBeforeAllocation(t *testing.T) {
	for _, length := range []uint32{0, 4097} {
		p := newRawPeer(t, 4096, 8, nil)
		header := make([]byte, 4)
		binary.BigEndian.PutUint32(header, length)
		go func() { _, _ = p.input.Write(header) }()
		if err := closedWith(t, p.peer); err.Error() != "SSH helper sent an invalid frame length" {
			t.Fatal(length, err)
		}
	}
}

func TestRejectsMalformedJSONProtocolFields(t *testing.T) {
	for _, raw := range []any{nil, map[string]any{"type": "unknown"}, map[string]any{"type": "result", "id": 1, "value": nil}} {
		p := newRawPeer(t, 4096, 8, nil)
		go func() { _, _ = p.input.Write(frameBytes(raw)) }()
		if err := closedWith(t, p.peer); err == nil {
			t.Fatal(raw)
		}
	}
	p := newRawPeer(t, 4096, 8, nil)
	go func() { _, _ = p.input.Write([]byte{0, 0, 0, 1, '{'}) }()
	var syntax *json.SyntaxError
	if err := closedWith(t, p.peer); !errors.As(err, &syntax) {
		t.Fatal(err)
	}
}

func TestReportsAnUnknownOutcomeWhenEOFSplitsAFrame(t *testing.T) {
	full := frameBytes(map[string]any{"type": "cancel", "id": "cancelled"})
	for _, cut := range []int{2, len(full) - 1} {
		p := newRawPeer(t, 4096, 8, nil)
		go func() { _, _ = p.input.Write(full[:cut]); _ = p.input.Close() }()
		if err := closedWith(t, p.peer); err.Error() != "SSH helper disconnected during a frame; outcome is unknown" {
			t.Fatal(cut, err)
		}
	}
}

func TestAcceptsFragmentedChunksAndMoreThanOneFramePerChunk(t *testing.T) {
	whole := frameBytes(map[string]any{"type": "request", "id": "one", "method": "echo", "params": "first"})
	second := frameBytes(map[string]any{"type": "request", "id": "two", "method": "echo", "params": "second"})
	var mu sync.Mutex
	values := []string{}
	received := make(chan struct{})
	p := newRawPeer(t, 4096, 8, func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		var value string
		_ = json.Unmarshal(raw, &value)
		values = append(values, value)
		if len(values) == 2 {
			close(received)
		}
		return raw, nil
	})
	go func() { _, _ = io.Copy(io.Discard, p.output) }()
	go func() {
		_, _ = p.input.Write(whole[:2])
		_, _ = p.input.Write(whole[2:9])
		_, _ = p.input.Write(append(append([]byte{}, whole[9:]...), second...))
	}()
	<-received
	mu.Lock()
	defer mu.Unlock()
	// Handlers run concurrently in Go; admission order is not observable.
	sort.Strings(values)
	if strings.Join(values, ",") != "first,second" {
		t.Fatal(values)
	}
}

func TestRejectsAnUnexpectedDuplicateOrExcessiveInboundRequest(t *testing.T) {
	for _, kind := range []string{"unexpected", "duplicate", "excessive"} {
		release := make(chan struct{})
		var handler RequestHandler
		if kind != "unexpected" {
			handler = func(context.Context, string, json.RawMessage) (any, error) { <-release; return nil, nil }
		}
		p := newRawPeer(t, 4096, 1, handler)
		go func() { _, _ = io.Copy(io.Discard, p.output) }()
		go func() {
			_, _ = p.input.Write(frameBytes(map[string]any{"type": "request", "id": "one", "method": "read", "params": map[string]any{}}))
			if kind != "unexpected" {
				id := "two"
				if kind == "duplicate" {
					id = "one"
				}
				_, _ = p.input.Write(frameBytes(map[string]any{"type": "request", "id": id, "method": "read", "params": map[string]any{}}))
			}
		}()
		if err := closedWith(t, p.peer); err.Error() != "SSH helper received an unexpected or excessive request" {
			t.Fatal(kind, err)
		}
		close(release)
	}
}

func TestIgnoresLateRepliesAndUnknownCancellationIdentities(t *testing.T) {
	p := newRawPeer(t, 4096, 8, nil)
	var all []byte
	all = append(all, frameBytes(map[string]any{"type": "result", "id": "expired", "value": nil})...)
	all = append(all, frameBytes(map[string]any{"type": "error", "id": "expired", "error": map[string]any{"name": "Error", "message": "late"}})...)
	all = append(all, frameBytes(map[string]any{"type": "cancel", "id": "absent"})...)
	if _, err := p.input.Write(all); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if p.peer.Failure() != nil {
		t.Fatal(p.peer.Failure())
	}
}

func TestEncodesAnOperationWithoutAReturnValueAsJSONNull(t *testing.T) {
	client, _ := pipePair(t, 4096, 8, func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if _, err := Call(context.Background(), client, "notify", map[string]any{}, Null); err != nil {
		t.Fatal(err)
	}
}

type numericCode struct{ error }

func TestOmitsNonStringErrorCodesAndSerializesAbortReasons(t *testing.T) {
	client, _ := pipePair(t, 4096, 8, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "abort" {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(errors.New("operation owner cancelled"))
			return nil, context.Cause(ctx)
		}
		return nil, numericCode{errors.New("native operation failed")}
	})
	_, err := client.Request(context.Background(), "abort", map[string]any{})
	var remote *RemoteOperationError
	if !errors.As(err, &remote) || remote.Message != "operation owner cancelled" || remote.Code != "" {
		t.Fatal(err)
	}
	_, err = client.Request(context.Background(), "read", map[string]any{})
	if !errors.As(err, &remote) || remote.Message != "native operation failed" || remote.Code != "" {
		t.Fatal(err)
	}
}

func TestSettlesQueuedRequestsAfterDisposalDuringBackpressure(t *testing.T) {
	for _, cause := range []string{"peer close", "output close", "input EOF"} {
		t.Run(cause, func(t *testing.T) {
			p := newRawPeer(t, 4096, 8, nil)
			results := make(chan error, 2)
			for _, method := range []string{"mutate", "inspect"} {
				go func() { _, err := p.peer.Request(context.Background(), method, map[string]any{}); results <- err }()
			}
			time.Sleep(20 * time.Millisecond)
			switch cause {
			case "peer close":
				p.peer.Close(nil)
			case "output close":
				_ = p.output.Close()
			default:
				_ = p.input.Close()
			}
			for range 2 {
				if err := <-results; err == nil || !(strings.Contains(err.Error(), "unknown") || strings.Contains(err.Error(), "disconnected") || strings.Contains(err.Error(), "closed pipe")) {
					t.Fatal(err)
				}
			}
			if _, err := p.peer.Request(context.Background(), "mutate", map[string]any{}); err == nil {
				t.Fatal("expected closed peer")
			}
		})
	}
}

func TestManagementCapacityIsIndependentOfOrdinaryLoad(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan string, 8)
	client, _ := pipePair(t, 128*1024, 1, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		entered <- method
		<-release
		return nil, nil
	})
	defer close(release)
	for _, method := range []string{"process.done", "heartbeat", "close", "process.terminate", "fs.streamClose"} {
		go func() { _, _ = client.Request(context.Background(), method, map[string]any{}) }()
		<-entered
	}
	if _, err := client.Request(context.Background(), "process.done", map[string]any{}); err == nil || !strings.Contains(err.Error(), "pending request limit") {
		t.Fatal(err)
	}
	if _, err := client.Request(context.Background(), "heartbeat", map[string]any{}); err == nil || !strings.Contains(err.Error(), "pending request limit") {
		t.Fatal(err)
	}
}

func TestKeepsProcessAndTextStreamIdentitiesDistinctWhileRetainingUUIDWireValues(t *testing.T) {
	wire := "a25daf3e-c6dd-4bb7-9f39-14f09eb2d155"
	process, err := ParseProcessID(wire)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := ParseTextStreamID(wire)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(map[string]any{"process": process, "stream": stream})
	if string(encoded) != `{"process":"`+wire+`","stream":"`+wire+`"}` {
		t.Fatal(string(encoded))
	}
	prepared, err := ParsePrepared(json.RawMessage(`{"id":"` + wire + `","streams":{}}`))
	if err != nil || prepared.ID != process {
		t.Fatal(prepared, err)
	}
	if _, err := ParseProcessID("invalid"); err == nil {
		t.Fatal()
	}
	if _, err := ParseTextStreamID("invalid"); err == nil {
		t.Fatal()
	}
}

// flushGate blocks a write after its bytes reached the peer's socket buffer,
// modelling a one-slot peer whose reply was already observable by the caller
// while the local write completion has not returned yet.
type flushGate struct {
	inner       io.Writer
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
	releaseOnce sync.Once
}

func (g *flushGate) open() { g.releaseOnce.Do(func() { close(g.release) }) }

func (g *flushGate) Write(p []byte) (int, error) {
	n, err := g.inner.Write(p)
	g.enteredOnce.Do(func() { close(g.entered) })
	<-g.release
	return n, err
}

// A caller may issue its next request the moment it observes a reply, which on
// a one-slot peer happens before the server's queued write completion returns.
// The capacity slot must be released when the handler returns, not after the
// reply was flushed, or the sequential caller is rejected as excessive and the
// whole peer is closed with "SSH helper disconnected".
func TestAdmitsTheNextRequestOnceTheHandlerReturnedBeforeItsReplyFlushCompletes(t *testing.T) {
	requests, requestsOut := io.Pipe()
	replies, repliesOut := io.Pipe()
	gate := &flushGate{inner: repliesOut, entered: make(chan struct{}), release: make(chan struct{})}
	admitted := make(chan struct{}, 4)
	peer := NewSshRpcPeer(requests, gate, 4096, 1, func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		admitted <- struct{}{}
		return raw, nil
	})
	t.Cleanup(func() { peer.Close(nil); gate.open() })
	readFrame := func() map[string]any {
		t.Helper()
		header := make([]byte, 4)
		if _, err := io.ReadFull(replies, header); err != nil {
			t.Fatalf("reading a reply frame: %v", err)
		}
		payload := make([]byte, binary.BigEndian.Uint32(header))
		if _, err := io.ReadFull(replies, payload); err != nil {
			t.Fatalf("reading a reply payload: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}

	if _, err := requestsOut.Write(frameBytes(map[string]any{"type": "request", "id": "one", "method": "echo", "params": "first"})); err != nil {
		t.Fatal(err)
	}
	<-admitted
	if first := readFrame(); first["type"] != "result" || first["id"] != "one" {
		t.Fatal(first)
	}
	// The reply reached the caller, but its write has not returned yet.
	<-gate.entered

	if _, err := requestsOut.Write(frameBytes(map[string]any{"type": "request", "id": "two", "method": "echo", "params": "second"})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-admitted:
	case <-peer.Done():
		t.Fatalf("sequential request rejected while the previous reply flushed: %v", peer.Failure())
	}
	gate.open()

	second := readFrame()
	if second["type"] != "result" || second["id"] != "two" || second["value"] != "second" {
		t.Fatal(second)
	}
	if failure := peer.Failure(); failure != nil {
		t.Fatal(failure)
	}
}
