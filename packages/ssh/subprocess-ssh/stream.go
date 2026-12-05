// Go-only (no DSH file): the buffered in-process stream that stands in for
// Node's PassThrough in src/index.ts. Writes never block (the caller may
// write stdin or control bytes before the SSH stream exists), ending the
// writer delivers EOF after buffered bytes, and destroying the stream with
// an error makes reads fail with it.

package subprocessssh

import (
	"io"
	"net"
	"sync"
)

type passThrough struct {
	mu        sync.Mutex
	cond      *sync.Cond
	buf       []byte
	ended     bool
	destroyed bool
	err       error
	// endedCh closes once the writable side ended or the stream was destroyed.
	endedCh chan struct{}
	// onDestroy runs once when a consumer destroys the stream.
	onDestroy func()
}

func newPassThrough() *passThrough {
	p := &passThrough{endedCh: make(chan struct{})}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *passThrough) finishLocked() {
	if !p.ended {
		p.ended = true
		close(p.endedCh)
	}
	p.cond.Broadcast()
}

// Write appends bytes; it fails once the writable side ended.
func (p *passThrough) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		return 0, io.ErrClosedPipe
	}
	p.buf = append(p.buf, data...)
	p.cond.Broadcast()
	return len(data), nil
}

// End is Node `end()`: readers see EOF after buffered bytes.
func (p *passThrough) End() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finishLocked()
}

// Read blocks until bytes, EOF, or destruction.
func (p *passThrough) Read(out []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.buf) == 0 && !p.ended {
		p.cond.Wait()
	}
	if p.destroyed {
		if p.err != nil {
			return 0, p.err
		}
		return 0, io.ErrClosedPipe
	}
	if len(p.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(out, p.buf)
	p.buf = p.buf[n:]
	return n, nil
}

// destroy is Node `destroy(error?)`: buffered bytes are discarded and both
// sides stop.
func (p *passThrough) destroy(err error) {
	p.mu.Lock()
	if p.destroyed {
		p.mu.Unlock()
		return
	}
	p.destroyed, p.err, p.buf = true, err, nil
	p.finishLocked()
	hook := p.onDestroy
	p.onDestroy = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
}

// Close is the consumer's `destroy()`.
func (p *passThrough) Close() error {
	p.destroy(nil)
	return nil
}

// CloseWrite is the producer's `end()` (for stdin and control writers).
func (p *passThrough) CloseWrite() error {
	p.End()
	return nil
}

func (p *passThrough) isDestroyed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.destroyed
}

// attach runs hook when the stream is destroyed; it runs immediately when
// the stream was destroyed already (closure remembered across allocation).
func (p *passThrough) attach(hook func()) {
	p.mu.Lock()
	if p.destroyed {
		p.mu.Unlock()
		hook()
		return
	}
	p.onDestroy = hook
	p.mu.Unlock()
}

// controlChannel is the caller's duplex: writes reach the remote control
// stream, reads come from it. Close destroys both directions; CloseWrite
// ends only the outgoing half.
type controlChannel struct {
	outgoing *passThrough
	incoming *passThrough
}

func (c *controlChannel) Read(p []byte) (int, error)  { return c.incoming.Read(p) }
func (c *controlChannel) Write(p []byte) (int, error) { return c.outgoing.Write(p) }
func (c *controlChannel) CloseWrite() error           { c.outgoing.End(); return nil }
func (c *controlChannel) Close() error {
	c.outgoing.destroy(nil)
	c.incoming.destroy(nil)
	return nil
}

// endSocket is Node `socket.end()`: half-close the outgoing direction.
func endSocket(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}

// trackedSocket records its own closure (Node's socket `close` event).
type trackedSocket struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func track(conn net.Conn) *trackedSocket {
	return &trackedSocket{Conn: conn, closed: make(chan struct{})}
}

func (s *trackedSocket) Close() error {
	var err error
	s.once.Do(func() {
		err = s.Conn.Close()
		close(s.closed)
	})
	return err
}

func (s *trackedSocket) CloseWrite() error {
	endSocket(s.Conn)
	return nil
}
