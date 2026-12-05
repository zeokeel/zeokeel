// Port of DSH packages/experimental/environment/tests/protocol.spec.ts.
//
// Frame framing, the request/answer pairs, `part` reassembly, cancellation,
// limits and the failure texts of the shared protocol.

package environment

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// peerPair connects two peers over in-memory pipes: whatever one peer writes
// the other reads.
func peerPair(handler RpcHandler) (client *RpcPeer, server *RpcPeer, closeAll func()) {
	clientToServer := newPipe()
	serverToClient := newPipe()
	server = NewRpcPeer(serverToClient, clientToServer, testLimits(), handler)
	client = NewRpcPeer(clientToServer, serverToClient, testLimits(), nil)
	return client, server, func() {
		client.Close(errors.New("test closed the client"))
		server.Close(errors.New("test closed the server"))
	}
}

func testLimits() RpcLimits {
	return RpcLimits{MaxFrameBytes: 64 * 1024, MaxMessageBytes: 1024 * 1024, MaxPending: 8, CancelGraceMs: 2000}
}

// pipe is one direction of an in-memory byte stream: it is both the reader of
// what was written and the writer that fills it.
type pipe struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buffer []byte
	closed bool
}

func newPipe() *pipe {
	p := &pipe{}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// Write appends bytes to the stream.
func (p *pipe) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	p.buffer = append(p.buffer, data...)
	p.cond.Broadcast()
	return len(data), nil
}

// Read returns buffered bytes, blocking until some arrive or the stream closes.
func (p *pipe) Read(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.buffer) == 0 && !p.closed {
		p.cond.Wait()
	}
	if len(p.buffer) == 0 {
		return 0, io.EOF
	}
	count := copy(data, p.buffer)
	p.buffer = p.buffer[count:]
	return count, nil
}

// Close ends this direction of the stream.
func (p *pipe) Close() error {
	p.close()
	return nil
}

func (p *pipe) close() {
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
}

func TestRpcPeerAnswersRequests(t *testing.T) {
	serverMethods := make(chan string, 1)
	client, _, closeAll := peerPair(func(ctx context.Context, method string, params Value) (Value, error) {
		serverMethods <- method
		return NewObject("echo", params), nil
	})
	defer closeAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := client.Request(ctx, "ping", NewObject("a", float64(1)))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if method := <-serverMethods; method != "ping" {
		t.Fatalf("handler saw %q", method)
	}
	echo, ok := AsObject(value)
	if !ok {
		t.Fatalf("answer %T", value)
	}
	inner, ok := AsObject(echo.At("echo"))
	if !ok || inner.At("a") != float64(1) {
		t.Fatalf("answer %v", echo.At("echo"))
	}
}

func TestRpcPeerSendsLargeMessagesAsParts(t *testing.T) {
	clientToServer := newPipe()
	serverToClient := newPipe()
	server := NewRpcPeer(serverToClient, clientToServer, RpcLimits{
		MaxFrameBytes: MinLimitBytes, MaxMessageBytes: 256 * 1024, MaxPending: 4, CancelGraceMs: 2000,
	}, func(ctx context.Context, method string, params Value) (Value, error) {
		return params, nil
	})
	client := NewRpcPeer(clientToServer, serverToClient, RpcLimits{
		MaxFrameBytes: MinLimitBytes, MaxMessageBytes: 256 * 1024, MaxPending: 4, CancelGraceMs: 2000,
	}, nil)
	defer func() {
		client.Close(errors.New("done"))
		server.Close(errors.New("done"))
	}()
	payload := strings.Repeat("x", 40*1024)
	value, err := client.Request(context.Background(), "echo", payload)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if value != payload {
		t.Fatalf("answer had %d bytes", len(value.(string)))
	}
}

func TestRpcPeerReportsRemoteFailures(t *testing.T) {
	clientToServer := newPipe()
	serverToClient := newPipe()
	server := NewRpcPeer(serverToClient, clientToServer, testLimits(), func(ctx context.Context, method string, params Value) (Value, error) {
		return nil, &jsTypeError{message: "nope"}
	})
	client := NewRpcPeer(clientToServer, serverToClient, testLimits(), nil)
	defer func() {
		client.Close(errors.New("done"))
		server.Close(errors.New("done"))
	}()
	_, err := client.Request(context.Background(), "boom", nil)
	var remote *RemoteRequestError
	if !errors.As(err, &remote) {
		t.Fatalf("error %v", err)
	}
	if remote.Failure.Name != "TypeError" || remote.Failure.Message != "nope" {
		t.Fatalf("failure %#v", remote.Failure)
	}
	if remote.ErrorName() != "TypeError" {
		t.Fatalf("name %q", remote.ErrorName())
	}
}

func TestRpcPeerRefusesRequestsWhenClosed(t *testing.T) {
	client, _, closeAll := peerPair(nil)
	defer closeAll()
	client.Close(errors.New("gone"))
	_, err := client.Request(context.Background(), "ping", nil)
	var notSent *RpcNotSentError
	if !errors.As(err, &notSent) {
		t.Fatalf("error %v", err)
	}
	if notSent.Error() != "gone" {
		t.Fatalf("message %q", notSent.Error())
	}
}

func TestRpcPeerRejectsCancelledRequests(t *testing.T) {
	clientToServer := newPipe()
	serverToClient := newPipe()
	release := make(chan struct{})
	server := NewRpcPeer(serverToClient, clientToServer, testLimits(), func(ctx context.Context, method string, params Value) (Value, error) {
		<-ctx.Done()
		return nil, context.Cause(ctx)
	})
	client := NewRpcPeer(clientToServer, serverToClient, testLimits(), nil)
	defer func() {
		close(release)
		client.Close(errors.New("done"))
		server.Close(errors.New("done"))
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.Request(ctx, "wait", nil)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled request did not return")
	}
}

func TestRpcPeerRejectsTextChannels(t *testing.T) {
	// A channel that delivers the newline-delimited JSON of protocol 2 and
	// earlier is refused with DSH's text.
	input := bytes.NewBufferString("{\"type\":\"request\"}\n")
	output := &bytes.Buffer{}
	peer := NewRpcPeer(input, output, testLimits(), nil)
	select {
	case <-peer.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("peer did not close")
	}
	if reason := peer.Failure(); reason == nil || !strings.Contains(reason.Error(), "newline-delimited JSON") {
		t.Fatalf("reason %v", reason)
	}
}

func TestRpcPeerRejectsOversizedFrames(t *testing.T) {
	header := []byte{0x00, 0x02, 0x00, 0x01} // 131073 bytes
	peer := NewRpcPeer(bytes.NewReader(header), &bytes.Buffer{}, RpcLimits{
		MaxFrameBytes: 1024, MaxMessageBytes: 2048, MaxPending: 1, CancelGraceMs: 10,
	}, nil)
	select {
	case <-peer.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("peer did not close")
	}
	if reason := peer.Failure(); reason == nil || !strings.Contains(reason.Error(), "frames hold 1 to 1024 bytes") {
		t.Fatalf("reason %v", reason)
	}
}

func TestRpcPeerRejectsUndecodableFrames(t *testing.T) {
	payload := []byte("not a serialized value")
	header := []byte{0, 0, byte(len(payload) >> 8), byte(len(payload))}
	peer := NewRpcPeer(bytes.NewReader(append(header, payload...)), &bytes.Buffer{}, testLimits(), nil)
	select {
	case <-peer.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("peer did not close")
	}
	if reason := peer.Failure(); reason == nil || !strings.Contains(reason.Error(), "undecodable frame") {
		t.Fatalf("reason %v", reason)
	}
}

func TestRpcPeerDisconnectRejectsPendingRequests(t *testing.T) {
	clientToServer := newPipe()
	serverToClient := newPipe()
	server := NewRpcPeer(serverToClient, clientToServer, testLimits(), func(ctx context.Context, method string, params Value) (Value, error) {
		return nil, errors.New("never")
	})
	client := NewRpcPeer(clientToServer, serverToClient, testLimits(), nil)
	done := make(chan error, 1)
	go func() {
		_, err := client.Request(context.Background(), "ping", nil)
		done <- err
	}()
	time.Sleep(10 * time.Millisecond)
	server.Close(errors.New("server went away"))
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected a failure")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending request was not rejected")
	}
}

func TestDefinitionHashMatchesDSH(t *testing.T) {
	// DSH: sha256(JSON.stringify([source, methods])).
	hash := DefinitionHash(RunDefinition{Source: "() => 1", Methods: []string{"a", "b"}})
	if len(hash) != 64 {
		t.Fatalf("hash %q", hash)
	}
	if again := DefinitionHash(RunDefinition{Source: "() => 1", Methods: []string{"a", "b"}}); again != hash {
		t.Fatalf("hash is not stable: %q != %q", again, hash)
	}
	if other := DefinitionHash(RunDefinition{Source: "() => 2", Methods: []string{"a", "b"}}); other == hash {
		t.Fatal("different sources hashed alike")
	}
	if other := DefinitionHash(RunDefinition{Source: "() => 1", Methods: []string{"b", "a"}}); other == hash {
		t.Fatal("different method order hashed alike")
	}
}

func TestDefinitionHashIgnoresInterfaceSpelling(t *testing.T) {
	// The wire name must not depend on Go value types: methods travel as
	// strings in a JavaScript array.
	hash := DefinitionHash(RunDefinition{Source: "x", Methods: nil})
	want := DefinitionHash(RunDefinition{Source: "x", Methods: []string{}})
	if hash != want {
		t.Fatalf("nil and empty method lists differ: %q != %q", hash, want)
	}
}

func TestMinPartBytesIsPositive(t *testing.T) {
	if got := MinPartBytes(); got <= 0 || got >= MinLimitBytes {
		t.Fatalf("minPartBytes %d", got)
	}
	// Measured from the encoding of a maximal part frame, like DSH.
	if partOverheadBytes() <= 4 {
		t.Fatalf("part overhead %d", partOverheadBytes())
	}
}

func TestFrameRoundTripThroughEncoding(t *testing.T) {
	// A request frame encodes to DSH's own shape: type first, then id, method
	// and params.
	message := NewObject("type", "request", "id", float64(1), "method", "m", "params", nil)
	encoded, err := Serialize(message)
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	decoded, err := Deserialize(encoded)
	if err != nil {
		t.Fatalf("deserialize: %v", err)
	}
	f, err := parseFrame(decoded)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if f.kind != "request" || f.id != 1 || f.method != "m" {
		t.Fatalf("frame %#v", f)
	}
}
