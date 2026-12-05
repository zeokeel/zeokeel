// Port of DSH packages/experimental/cua-windows/src/native-transport.ts:
// direct Windows pipes and WSL subprocess streams for the native protocol.

package cuawindows

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// WindowsTransport is the transport selected from the resolved Host.
type WindowsTransport string

// Transport kinds.
const (
	TransportPipe  WindowsTransport = "pipe"
	TransportStdio WindowsTransport = "stdio"
)

// Spawner is the managed process owner (DSH `Pick<SubprocessRuntime, 'spawn'>`).
type Spawner interface {
	Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error)
}

// errDestroyed is a write after the stream was destroyed.
var errDestroyed = errors.New("Cannot call write after a stream was destroyed")

// WindowsStream is one connection's byte stream (DSH `net.Socket` or the
// bridge `Duplex`). Destroy closes it with an optional failure that the
// connection reports as the stream's `error` event.
type WindowsStream struct {
	reader  io.Reader
	writer  io.Writer
	release func()
	// ended runs once when the readable side reaches EOF (DSH ends the
	// bridge's writable half then).
	ended func()

	writeMu   sync.Mutex
	mu        sync.Mutex
	destroyed bool
	err       error
	endOnce   sync.Once
}

// Read implements io.Reader.
func (s *WindowsStream) Read(buffer []byte) (int, error) {
	count, err := s.reader.Read(buffer)
	if errors.Is(err, io.EOF) && s.ended != nil {
		s.endOnce.Do(s.ended)
	}
	return count, err
}

// Write implements io.Writer; whole writes never interleave.
func (s *WindowsStream) Write(buffer []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.Destroyed() {
		return 0, errDestroyed
	}
	return s.writer.Write(buffer)
}

// Destroy closes the stream; the first non-nil failure is kept.
func (s *WindowsStream) Destroy(err error) {
	s.mu.Lock()
	if s.destroyed {
		s.mu.Unlock()
		return
	}
	s.destroyed = true
	s.err = err
	s.mu.Unlock()
	s.release()
}

// Destroyed reports whether Destroy ran.
func (s *WindowsStream) Destroyed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed
}

// Err is the failure the stream was destroyed with.
func (s *WindowsStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// WindowsConnection owns its stream and, for WSL, a Windows bridge process.
type WindowsConnection struct {
	Stream *WindowsStream
	// Dispose joins the bridge process after stream closure.
	Dispose func() error
}

// ConnectWindowsPipe connects to a Windows desktop service without a network
// listener. endpoint is the named pipe reported by the verified service
// lease; runtimeKey is the helper digest the bridge verifies again. A pipe
// connection failure (DSH's rejected `connected`) is returned as the error.
func ConnectWindowsPipe(signal context.Context, owner Spawner, config cua.NativeClientConfig,
	endpoint, runtimeKey string, transport WindowsTransport) (*WindowsConnection, error) {
	if transport == TransportPipe {
		if signal == nil {
			signal = context.Background()
		}
		conn, err := dialPipe(signal, endpoint)
		if err != nil {
			return nil, connectError(endpoint, err)
		}
		stream := &WindowsStream{reader: conn, writer: conn, release: func() { _ = conn.Close() }}
		return &WindowsConnection{Stream: stream, Dispose: func() error { return nil }}, nil
	}
	handle, err := owner.Spawn(subprocess.SpawnSpec{
		Argv: []string{config.HelperPath, "--bridge", "--runtime-key", runtimeKey,
			"--connect-timeout-ms", formatMs(config.ConnectTimeoutMs), "--grace-ms", formatMs(config.GraceMs)},
		Cwd: config.Cwd, GraceMs: config.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 65536}),
		},
	})
	if err != nil {
		return nil, err
	}
	stdin, stdout := handle.Stdin(), handle.Stdout()
	if stdin == nil || stdout == nil {
		return nil, errors.New("The Windows bridge requires standard input and output")
	}
	stream := &WindowsStream{reader: stdout, writer: stdin, release: func() {
		_ = stdin.Close()
		_ = stdout.Close()
	}, ended: func() { _ = stdin.Close() }}
	go func() {
		outcome, doneErr := handle.Done()
		if doneErr != nil {
			stream.Destroy(doneErr)
			return
		}
		if !succeeded(outcome) {
			detail := formatExit(outcome.ExitCode)
			if stderr := handle.Collected().Stderr; stderr != nil {
				detail = stderr.ReadFromByte(0).Text
			}
			stream.Destroy(cua.NewNativeError("NATIVE_EXITED", "Windows bridge failed: "+detail, nil))
		}
	}()
	return &WindowsConnection{Stream: stream, Dispose: func() error {
		_ = stdin.Close()
		timer := time.AfterFunc(msDuration(config.GraceMs), handle.Terminate)
		defer timer.Stop()
		outcome, doneErr := handle.Done()
		if doneErr != nil {
			return doneErr
		}
		exited, waitErr := handle.WaitForExit(context.Background())
		if waitErr != nil {
			return waitErr
		}
		if !exited {
			return cua.NewNativeError("NATIVE_CLEANUP", "Windows bridge process did not exit", nil)
		}
		if !succeeded(outcome) {
			return cua.NewNativeError("NATIVE_CLEANUP",
				"Windows bridge exited unsuccessfully ("+formatExit(outcome.ExitCode)+", "+formatSignal(outcome.Signal)+")", nil)
		}
		return nil
	}}, nil
}

// connectError renders a pipe connection failure the way Node reports it
// (`connect ENOENT <path>`, with the errno as its code).
func connectError(endpoint string, err error) error {
	code := errnoCode(err)
	if code == "" {
		return err
	}
	return &nodeError{code: code, message: "connect " + code + " " + endpoint, cause: err}
}

// succeeded reports a zero exit without a signal.
func succeeded(outcome subprocess.Outcome) bool {
	return outcome.ExitCode != nil && *outcome.ExitCode == 0 && outcome.Signal == ""
}

// formatMs renders a millisecond budget as JavaScript's String(number).
func formatMs(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// msDuration converts milliseconds.
func msDuration(value float64) time.Duration { return time.Duration(value * float64(time.Millisecond)) }

// formatExit renders an exit code the way Node prints it.
func formatExit(code *int) string {
	if code == nil {
		return "null"
	}
	return strconv.Itoa(*code)
}

// formatSignal renders a signal name the way Node prints it.
func formatSignal(signal string) string {
	if signal == "" {
		return "null"
	}
	return signal
}
