package cuawindows

import (
	"io"
	"sync"
)

// bufferPipe is DSH's `PassThrough` for a connection's output: writes never
// block (the connection's reader keeps draining the pipe while the client
// consumes at its own pace), reads block until data or closure, and data
// written before closure is still read before the close error.
type bufferPipe struct {
	mu     sync.Mutex
	ready  *sync.Cond
	chunks [][]byte
	closed bool
	err    error
}

func newBufferPipe() *bufferPipe {
	pipe := &bufferPipe{}
	pipe.ready = sync.NewCond(&pipe.mu)
	return pipe
}

// Write queues one chunk.
func (p *bufferPipe) Write(chunk []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	p.chunks = append(p.chunks, append([]byte(nil), chunk...))
	p.ready.Broadcast()
	return len(chunk), nil
}

// Read returns queued bytes, keeping chunk boundaries when the buffer fits.
func (p *bufferPipe) Read(buffer []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.chunks) == 0 && !p.closed {
		p.ready.Wait()
	}
	if len(p.chunks) == 0 {
		return 0, p.err
	}
	count := copy(buffer, p.chunks[0])
	if count == len(p.chunks[0]) {
		p.chunks = p.chunks[1:]
	} else {
		p.chunks[0] = p.chunks[0][count:]
	}
	return count, nil
}

// CloseWithError ends the pipe; nil is EOF. Destroying with an error
// (DSH `stdout.destroy(error)`) discards unread data.
func (p *bufferPipe) CloseWithError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	p.err = io.EOF
	if err != nil {
		p.err = err
		p.chunks = nil
	}
	p.ready.Broadcast()
}

// Close is a reader-side close (the client releasing its stream).
func (p *bufferPipe) Close() error {
	p.CloseWithError(nil)
	return nil
}
