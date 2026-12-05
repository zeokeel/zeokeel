// Port of DSH packages/ssh/ssh/tests/stream-lifetime.spec.ts: cancellation
// stays with TLS after it takes ownership of the underlying socket, and an
// already-aborted caller reason is preserved while the transport is destroyed.

//go:build linux || darwin

package ssh

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// expectsClosed proves a stream or transport refuses further writes.
func expectsClosed(t *testing.T, conn net.Conn, what string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_ = conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
		if _, err := conn.Write([]byte("probe")); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s still accepts writes after its owning cancellation", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestCancellingAnAuthenticatedStreamDestroysItsTransport pins that the
// caller's signal still owns the stream once authentication completed: the
// authenticated stream and the raw socket underneath it are both destroyed.
func TestCancellingAnAuthenticatedStreamDestroysItsTransport(t *testing.T) {
	key, capability := randomKey(t)
	rawServer, rawClient := net.Pipe()
	serving := make(chan net.Conn, 1)
	go func() {
		conn, err := AcceptStream(rawServer, key, 5*time.Second)
		if err != nil {
			serving <- nil
			return
		}
		serving <- conn
	}()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stream, err := AuthenticateStream(ctx, rawClient, capability, 5000)
	if err != nil {
		t.Fatal(err)
	}
	server := <-serving
	if server == nil {
		t.Fatal("the server side rejected the authenticated stream")
	}
	// A live stream carries data in both directions before the cancellation.
	written := make(chan error, 1)
	go func() {
		_, err := stream.Write([]byte("before"))
		written <- err
	}()
	received := make([]byte, 6)
	if _, err := readFull(server, received); err != nil || string(received) != "before" {
		t.Fatal(string(received), err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	cancel(errors.New("stream lifetime ended"))
	expectsClosed(t, stream, "the authenticated stream")
	expectsClosed(t, rawClient, "the underlying transport")
}

// TestCancelsTLSWithAnArbitraryCallerReason pins DSH's `throwIfAborted`
// contract: a caller reason (already aborted or aborted later) is the exact
// rejection, and the socket is destroyed instead of authenticating.
func TestCancelsTLSWithAnArbitraryCallerReason(t *testing.T) {
	reason := errors.New("caller stopped")
	for _, alreadyAborted := range []bool{false, true} {
		_, capability := randomKey(t)
		rawServer, rawClient := net.Pipe()
		// A peer that never authenticates: only the caller's cancellation can
		// settle this handshake.
		go func() { _, _ = io.Copy(io.Discard, rawServer) }()
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		if alreadyAborted {
			cancel(reason)
		}
		rejected := make(chan error, 1)
		go func() {
			_, err := AuthenticateStream(ctx, rawClient, capability, 5000)
			rejected <- err
		}()
		if !alreadyAborted {
			cancel(reason)
		}
		if err := <-rejected; err != reason {
			t.Fatalf("already aborted %v: %v", alreadyAborted, err)
		}
		expectsClosed(t, rawClient, "the transport of a cancelled authentication")
	}
}

func readFull(conn net.Conn, buffer []byte) (int, error) {
	read := 0
	for read < len(buffer) {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := conn.Read(buffer[read:])
		read += n
		if err != nil {
			return read, err
		}
	}
	return read, nil
}
