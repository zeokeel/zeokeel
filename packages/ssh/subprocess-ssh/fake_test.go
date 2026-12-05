//go:build linux || darwin

// Shared scripted `ssh` connection for the ported subprocess-ssh specs
// (DSH provides a plain object as the `ssh` service; streams are real
// connected unix socket pairs standing in for node:stream duplexPair).

package subprocessssh

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

type fakeCall struct {
	method string
	params map[string]any
	wait   bool
}

type fakeSSH struct {
	mu        sync.Mutex
	calls     []fakeCall
	handler   func(ctx context.Context, method string, params map[string]any) (any, error)
	connect   func(ctx context.Context, endpoint ssh.SshStreamEndpoint) (net.Conn, error)
	disposeFn func() error
	disposes  int
}

func (f *fakeSSH) Request(ctx context.Context, method string, params any, wait bool) (json.RawMessage, error) {
	encoded, _ := json.Marshal(params)
	var decoded map[string]any
	_ = json.Unmarshal(encoded, &decoded)
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{method, decoded, wait})
	f.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	value, err := f.handler(ctx, method, decoded)
	if err != nil {
		return nil, err
	}
	if raw, ok := value.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(value)
}

func (f *fakeSSH) ConnectStream(ctx context.Context, endpoint ssh.SshStreamEndpoint) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return f.connect(ctx, endpoint)
}

func (f *fakeSSH) Dispose() error {
	f.mu.Lock()
	f.disposes++
	fn := f.disposeFn
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (f *fakeSSH) disposeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disposes
}

func (f *fakeSSH) snapshot() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall{}, f.calls...)
}

func (f *fakeSSH) count(method string) int {
	n := 0
	for _, call := range f.snapshot() {
		if call.method == method {
			n++
		}
	}
	return n
}

func (f *fakeSSH) find(method string) *fakeCall {
	for _, call := range f.snapshot() {
		if call.method == method {
			return &call
		}
	}
	return nil
}

func (f *fakeSSH) methods() []string {
	var out []string
	for _, call := range f.snapshot() {
		out = append(out, call.method)
	}
	return out
}

// probeConn records whether the provider destroyed its end.
type probeConn struct {
	*net.UnixConn
	mu     sync.Mutex
	closed bool
}

func (p *probeConn) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	return p.UnixConn.Close()
}

func (p *probeConn) destroyed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func socketPair(t *testing.T) (*probeConn, *probeConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]*probeConn, 2)
	for i, fd := range fds {
		file := os.NewFile(uintptr(fd), "socketpair")
		conn, err := net.FileConn(file)
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = &probeConn{UnixConn: conn.(*net.UnixConn)}
	}
	t.Cleanup(func() { _ = conns[0].Close(); _ = conns[1].Close() })
	return conns[0], conns[1]
}

// gate is one pausable stage.
type gate struct {
	entered     chan struct{}
	release     chan struct{}
	enterOnce   sync.Once
	releaseOnce sync.Once
}

func newGate() *gate { return &gate{entered: make(chan struct{}), release: make(chan struct{})} }

func (g *gate) enter() { g.enterOnce.Do(func() { close(g.entered) }) }
func (g *gate) open()  { g.releaseOnce.Do(func() { close(g.release) }) }

// pass waits for release; with a ctx it fails when ctx ends first.
func (g *gate) pass(ctx context.Context) error {
	g.enter()
	if ctx == nil {
		<-g.release
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("SSH operation cancelled")
	}
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return errors.New("SSH operation cancelled")
	}
}

// settle is a settle-once value (Promise.withResolvers).
type settle struct {
	once  sync.Once
	done  chan struct{}
	value any
	err   error
}

func newSettle() *settle { return &settle{done: make(chan struct{})} }

func (s *settle) resolve(value any) { s.once.Do(func() { s.value = value; close(s.done) }) }
func (s *settle) reject(err error)  { s.once.Do(func() { s.err = err; close(s.done) }) }
func (s *settle) wait() (any, error) {
	<-s.done
	return s.value, s.err
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func eventually(t *testing.T, check func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func jsonValue(value any) any {
	encoded, _ := json.Marshal(value)
	var decoded any
	_ = json.Unmarshal(encoded, &decoded)
	return decoded
}
