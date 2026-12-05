// Go-only: @modelcontextprotocol/server 2.2.0 `StdioServerTransport`
// (src/server/stdio.ts) and the stdin end signal DSH gets from Node's
// `process.stdin` 'end' event (packages/boot/cmdline `internals.stdin`).

package cuamcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

// STDIO_DEFAULT_MAX_BUFFER_SIZE bounds one unterminated inbound line (SDK
// ReadBuffer); a longer line closes the transport.
const STDIO_DEFAULT_MAX_BUFFER_SIZE = 10 * 1024 * 1024

// StdioServerTransport reads newline-delimited JSON-RPC from in and writes it
// to out. End of input closes the transport; requests still in flight are
// then aborted and not answered.
type StdioServerTransport struct {
	in  io.Reader
	out io.Writer

	mu      sync.Mutex
	writeMu sync.Mutex
	started bool
	closed  bool
	onClose func()
}

// NewStdioServerTransport creates the transport over in and out.
func NewStdioServerTransport(in io.Reader, out io.Writer) *StdioServerTransport {
	return &StdioServerTransport{in: in, out: out}
}

// Start implements Transport.
func (t *StdioServerTransport) Start(onMessage func(raw json.RawMessage), onClose func()) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return errors.New("StdioServerTransport already started! If using Server class, note that connect() calls start() automatically.")
	}
	t.started = true
	t.onClose = onClose
	t.mu.Unlock()
	go t.read(onMessage)
	return nil
}

func (t *StdioServerTransport) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func (t *StdioServerTransport) read(onMessage func(raw json.RawMessage)) {
	reader := bufio.NewReader(t.in)
	var buffer []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(buffer)+len(chunk) > STDIO_DEFAULT_MAX_BUFFER_SIZE {
			_ = t.Close()
			return
		}
		buffer = append(buffer, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == nil {
			line := bytes.TrimSuffix(buffer[:len(buffer)-1], []byte("\r"))
			buffer = nil
			if t.isClosed() {
				return
			}
			// A line that is not JSON is skipped (SDK ReadBuffer).
			if json.Valid(line) {
				onMessage(append(json.RawMessage(nil), line...))
			}
			continue
		}
		_ = t.Close()
		return
	}
}

// Send implements Transport: one JSON line, as JSON.stringify writes it.
func (t *StdioServerTransport) Send(message any) error {
	if t.isClosed() {
		return errors.New("StdioServerTransport is closed")
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(message); err != nil {
		return err
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_, err := t.out.Write(encoded.Bytes())
	return err
}

// Close implements Transport.
func (t *StdioServerTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	onClose := t.onClose
	t.mu.Unlock()
	if onClose != nil {
		onClose()
	}
	return nil
}

// EndNotifyingReader is a readable stdin that reports its end of input the
// way Node's `process.stdin` emits 'end': once a reader consumes EOF. It
// implements cmdline.AppStdin, so the launcher's stdin-EOF shutdown and the
// MCP transport observe the same stream.
type EndNotifyingReader struct {
	in io.Reader

	mu        sync.Mutex
	ended     bool
	listeners map[int]func()
	next      int
}

// NewEndNotifyingReader wraps in.
func NewEndNotifyingReader(in io.Reader) *EndNotifyingReader {
	return &EndNotifyingReader{in: in, listeners: map[int]func(){}}
}

// Read implements io.Reader; EOF fires the end listeners once.
func (r *EndNotifyingReader) Read(p []byte) (int, error) {
	n, err := r.in.Read(p)
	if err == io.EOF {
		r.end()
	}
	return n, err
}

func (r *EndNotifyingReader) end() {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	listeners := make([]func(), 0, len(r.listeners))
	for _, listener := range r.listeners {
		listeners = append(listeners, listener)
	}
	r.listeners = map[int]func(){}
	r.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// ReadableEnded implements cmdline.AppStdin.
func (r *EndNotifyingReader) ReadableEnded() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ended
}

// OnceEnd implements cmdline.AppStdin.
func (r *EndNotifyingReader) OnceEnd(listener func()) (off func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.next
	r.next++
	r.listeners[id] = listener
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.listeners, id)
	}
}

var (
	processStdinOnce sync.Once
	processStdin     *EndNotifyingReader
)

// stdioStreams returns the stream the MCP transport reads and the one it
// writes. DSH's transport reads `process.stdin` and writes `process.stdout`,
// and `internals.stdin` is that same `process.stdin`; here a readable
// cmdline.Internals().Stdin is used, and when the launcher installed none,
// the process stdin is wrapped once and installed so that the stdin-EOF
// shutdown observes the stream the transport consumes. restore undoes that
// installation.
func stdioStreams() (in io.Reader, out io.Writer, restore func(), err error) {
	streams := cmdline.Internals()
	restore = func() {}
	if streams.Stdin == nil {
		processStdinOnce.Do(func() { processStdin = NewEndNotifyingReader(os.Stdin) })
		restore = cmdline.SetInternals(cmdline.Streams{Stdin: processStdin, Stdout: streams.Stdout, Stderr: streams.Stderr})
		streams.Stdin = processStdin
	}
	reader, ok := streams.Stdin.(io.Reader)
	if !ok {
		restore()
		return nil, nil, nil, fmt.Errorf("stdio app: stdin %T is not readable", streams.Stdin)
	}
	out = streams.Stdout
	if out == nil {
		out = os.Stdout
	}
	return reader, out, restore, nil
}
