// Port of @modelcontextprotocol/client's StdioClientTransport behaviour:
// spawn the server, write newline-delimited JSON-RPC on stdin, read it from
// stdout, and forward stderr as diagnostics.

package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

// maxStdioFrame bounds one newline-delimited frame (servers that emit a
// larger single object are not conforming; the SDK's reader is unbounded, so
// this is a safety net rather than a protocol limit).
const maxStdioFrame = 64 << 20

// stdioTransport is the child-process transport.
type stdioTransport struct {
	command string
	args    []string
	env     map[string]string
	cwd     string

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	started  bool
	closed   bool
	closeErr error

	// observers are wired by the owner before Start and read from the reader
	// goroutines and from a concurrent Close, so they have their own lock.
	observers observers
	// protocolMu guards protocol; SetProtocolVersion runs after the handshake
	// while the reader goroutines are already live.
	protocolMu    sync.Mutex
	protocol      string
	closeOnce     sync.Once
	doneOnce      sync.Once
	closeNotify   sync.Once
	closeTimedOut bool
	done          chan struct{}
}

func newStdioTransport(command string, args []string, env map[string]string, cwd string) *stdioTransport {
	return &stdioTransport{command: command, args: args, env: env, cwd: cwd, done: make(chan struct{})}
}

// Start spawns the server process and its reader goroutines.
func (t *stdioTransport) Start(ctx context.Context) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return fmt.Errorf("stdio transport already started")
	}
	// A concurrent Close may already have run while the connect path was
	// still wiring observers; starting would spawn a child nobody closes.
	if t.closed {
		t.mu.Unlock()
		return &ConnectionClosedError{}
	}
	cmd := exec.Command(t.command, t.args...)
	cmd.Env = flattenEnv(t.env)
	if t.cwd != "" {
		cmd.Dir = t.cwd
	}
	configureChild(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.mu.Unlock()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.mu.Unlock()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		t.mu.Unlock()
		return err
	}
	t.cmd = cmd
	t.stdin = stdin
	t.started = true
	t.mu.Unlock()

	// The reader and exit goroutines are started before the cancellation check:
	// Close waits on the exit barrier, whose only closer is the Wait goroutine,
	// so a close issued here would wait for a goroutine this function has not
	// started yet (and the killed child would never be reaped).
	go t.readLoop(stdout)
	go t.logLoop(stderr)
	go func() {
		err := cmd.Wait()
		t.mu.Lock()
		t.closeErr = err
		closed := t.closed
		t.mu.Unlock()
		// The reader goroutines may still be draining; the barrier is released
		// before the closure is emitted so a close that observes it can proceed.
		t.release()
		if err != nil && !closed {
			// A child that exited on its own is a failure; one Close killed is
			// not.
			t.emitError(fmt.Errorf("MCP stdio server exited: %w", err))
		}
		// Closure is emitted exactly once across this goroutine and Close, so
		// both may ask for it: gating one on t.closed would lose the event when
		// Close wins the flag race and then returns through the exit barrier.
		t.emitClose()
	}()
	if err := ctx.Err(); err != nil {
		_ = t.Close()
		return err
	}
	return nil
}

// Send writes one frame followed by a newline.
func (t *stdioTransport) Send(ctx context.Context, frame []byte) error {
	t.mu.Lock()
	stdin := t.stdin
	closed := t.closed
	t.mu.Unlock()
	if closed || stdin == nil {
		return &ConnectionClosedError{}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	line := make([]byte, 0, len(frame)+1)
	line = append(line, frame...)
	line = append(line, '\n')
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.stdin == nil {
		return &ConnectionClosedError{}
	}
	_, err := t.stdin.Write(line)
	if err != nil {
		return &ConnectionClosedError{Reason: err}
	}
	return nil
}

func (t *stdioTransport) readLoop(stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := readFrame(reader)
		if len(line) > 0 {
			if receiver := t.observers.messageSnapshot(); receiver != nil {
				receiver(line)
			}
		}
		if err != nil {
			if err != io.EOF {
				t.emitError(fmt.Errorf("MCP stdio read failed: %w", err))
			}
			return
		}
	}
}

// readFrame reads one newline-delimited frame, skipping blank lines.
func readFrame(reader *bufio.Reader) ([]byte, error) {
	var buffer []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(buffer)+len(chunk) > maxStdioFrame {
			return nil, fmt.Errorf("MCP stdio frame exceeds %d bytes", maxStdioFrame)
		}
		buffer = append(buffer, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			trimmed := trimFrame(buffer)
			return trimmed, err
		}
		break
	}
	return trimFrame(buffer), nil
}

func trimFrame(buffer []byte) []byte {
	start := 0
	for start < len(buffer) && (buffer[start] == ' ' || buffer[start] == '\t' || buffer[start] == '\r' || buffer[start] == '\n') {
		start++
	}
	end := len(buffer)
	for end > start && (buffer[end-1] == '\r' || buffer[end-1] == '\n' || buffer[end-1] == ' ' || buffer[end-1] == '\t') {
		end--
	}
	if start >= end {
		return nil
	}
	if !json.Valid(buffer[start:end]) {
		// Non-JSON stdout lines are diagnostics the server wrote to the wrong
		// stream; the SDK's read loop would fail the transport, and so do we.
		return nil
	}
	return buffer[start:end]
}

func (t *stdioTransport) logLoop(stderr io.Reader) {
	reader := bufio.NewReaderSize(stderr, 16<<10)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			if observer := t.observers.diagSnapshot(); observer != nil {
				observer(trimTrailingNewline(line))
			}
		}
		if err != nil {
			return
		}
	}
}

func trimTrailingNewline(line string) string {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line
}

// SetLogger installs the stderr observer.
func (t *stdioTransport) SetLogger(observer func(line string)) { t.observers.setDiag(observer) }

// Close terminates the child and waits (bounded) for its reader goroutines.
func (t *stdioTransport) Close() error {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.closed = true
		stdin := t.stdin
		cmd := t.cmd
		started := t.started
		t.mu.Unlock()
		if stdin != nil {
			_ = stdin.Close()
		}
		if cmd != nil && cmd.Process != nil {
			killChild(cmd)
		}
		if started {
			// The exit goroutine emits closure once it has reaped the child and
			// released the barrier; it emits unconditionally, so returning here
			// cannot lose the event, and emitting here would re-enter the
			// observer that is closing us.
			select {
			case <-t.done:
				return
			case <-time.After(2 * time.Second):
				t.emitClose()
				t.closeTimedOut = true
			}
			return
		}
		t.emitClose()
	})
	if t.closeTimedOut {
		return fmt.Errorf("MCP stdio server did not exit")
	}
	return nil
}

// release closes the exit barrier exactly once.
func (t *stdioTransport) release() {
	t.doneOnce.Do(func() { close(t.done) })
}

// emitClose notifies the closure observer exactly once.
//
// The observer is claimed under the observer lock and invoked after releasing
// it: the observer closes the client, which may re-enter this transport.
func (t *stdioTransport) emitClose() {
	t.closeNotify.Do(func() {
		if observer := t.observers.takeClosed(); observer != nil {
			observer()
		}
	})
}

// SessionID is empty for stdio.
func (*stdioTransport) SessionID() string { return "" }

// SetProtocolVersion records the negotiated revision (stdio carries none).
func (t *stdioTransport) SetProtocolVersion(version string) {
	t.protocolMu.Lock()
	t.protocol = version
	t.protocolMu.Unlock()
}

// OnMessage installs the frame receiver.
func (t *stdioTransport) OnMessage(receiver func([]byte)) { t.observers.setMessage(receiver) }

// OnClose installs the closure observer.
//
// A closure that was emitted before this call is delivered immediately: Close
// runs concurrently with the connect path that installs this observer.
func (t *stdioTransport) OnClose(observer func()) {
	if pending := t.observers.setClosed(observer); pending != nil {
		pending()
	}
}

// OnError installs the failure observer.
func (t *stdioTransport) OnError(observer func(error)) { t.observers.setFailure(observer) }

func (t *stdioTransport) emitError(err error) {
	if observer := t.observers.failureSnapshot(); observer != nil {
		observer(err)
	}
}

// flattenEnv renders a map as the KEY=VALUE list os/exec expects, in stable
// order.
func flattenEnv(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sortStrings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}
