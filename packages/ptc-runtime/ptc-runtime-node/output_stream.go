// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/output-stream.ts.
//
// Bounded drainage for raw process output after managed execution ends. A
// Node Readable with setEncoding('utf8') becomes an outputStream: one reader
// goroutine decoding UTF-8 across chunk boundaries (an incomplete final
// sequence becomes U+FFFD at end, as Node's StringDecoder does) and
// recording whether the stream ended cleanly.

package ptcruntimenode

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// outputStream reads one raw process pipe.
type outputStream struct {
	reader io.ReadCloser
	file   *os.File

	busy      atomic.Bool
	done      chan struct{}
	mu        sync.Mutex
	ended     bool
	destroyed bool
	err       error
}

// newOutputStream starts reading; onText receives decoded text and onError
// the first transport error.
func newOutputStream(reader io.ReadCloser, onText func(string), onError func(error)) *outputStream {
	stream := &outputStream{reader: reader, done: make(chan struct{})}
	stream.file, _ = reader.(*os.File)
	go stream.loop(onText, onError)
	return stream
}

func (s *outputStream) loop(onText func(string), onError func(error)) {
	defer close(s.done)
	var carry []byte
	chunk := make([]byte, 64*1024)
	for {
		n, err := s.reader.Read(chunk)
		if n > 0 {
			s.busy.Store(true)
			data := append(carry, chunk[:n]...)
			cut := completeUTF8Prefix(data)
			carry = append([]byte(nil), data[cut:]...)
			if cut > 0 {
				onText(strings.ToValidUTF8(string(data[:cut]), "\uFFFD"))
			}
			s.busy.Store(false)
		}
		if err != nil {
			s.mu.Lock()
			destroyed := s.destroyed
			s.mu.Unlock()
			if errors.Is(err, io.EOF) && !destroyed {
				if len(carry) > 0 {
					onText("\uFFFD")
				}
				s.mu.Lock()
				s.ended = true
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			s.err = err
			s.mu.Unlock()
			if !destroyed {
				onError(err)
			}
			return
		}
	}
}

// completeUTF8Prefix is the length of data without a trailing incomplete
// UTF-8 sequence (invalid bytes are passed through and replaced on decode).
func completeUTF8Prefix(data []byte) int {
	for back := 1; back <= 3 && back <= len(data); back++ {
		start := len(data) - back
		b := data[start]
		if b < 0x80 {
			return len(data)
		}
		if b >= 0xC0 {
			need := 0
			switch {
			case b >= 0xF0:
				need = 4
			case b >= 0xE0:
				need = 3
			default:
				need = 2
			}
			if back < need && !utf8.FullRune(data[start:]) {
				return start
			}
			return len(data)
		}
	}
	return len(data)
}

// destroy closes the pipe (DSH `stream.destroy()`).
func (s *outputStream) destroy() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.destroyed = true
	s.mu.Unlock()
	_ = s.reader.Close()
}

// DrainOutput waits for queued bytes without letting an inherited descriptor
// retain a run forever; it reports whether the complete stream ended
// without a transport error.
func drainOutput(stream *outputStream, graceMs float64) bool {
	if stream == nil {
		return true
	}
	stream.mu.Lock()
	ended, destroyed, failed := stream.ended, stream.destroyed, stream.err != nil
	stream.mu.Unlock()
	if ended {
		return true
	}
	// A transport error was already reported to the active evaluation, and the
	// reader stopped on it: like DSH's stream that ends after the error, there
	// are no queued bytes left, so the original failure stays the diagnostic
	// instead of being replaced by the drain message.
	if failed {
		return true
	}
	if destroyed {
		return false
	}
	timer := time.NewTimer(millis(graceMs))
	defer timer.Stop()
	select {
	case <-stream.done:
		stream.mu.Lock()
		defer stream.mu.Unlock()
		return stream.ended
	case <-timer.C:
		return false
	}
}

func millis(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// quiesce waits briefly until bytes already written to the pipe have been
// read and delivered: the Go stand-in for Node delivering every ready pipe in
// one event-loop turn before a setImmediate callback.
func (s *outputStream) quiesce(deadline time.Time) {
	if s == nil {
		return
	}
	for time.Now().Before(deadline) {
		select {
		case <-s.done:
			return
		default:
		}
		if !s.busy.Load() {
			available, known := pipeAvailable(s.file)
			if !known {
				time.Sleep(2 * time.Millisecond)
				if !s.busy.Load() {
					return
				}
				continue
			}
			if available == 0 && !s.busy.Load() {
				return
			}
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// terminateProcess terminates a managed process and drains its pipes; it
// reports whether both output streams ended cleanly.
func terminateProcess(handle subprocess.Handle, graceMs float64, stdout, stderr *outputStream) (bool, error) {
	defer func() {
		stdout.destroy()
		stderr.destroy()
		if stdout == nil && handle.Stdout() != nil {
			_ = handle.Stdout().Close()
		}
		if stderr == nil && handle.Stderr() != nil {
			_ = handle.Stderr().Close()
		}
	}()
	handle.Terminate()
	_, _ = handle.Done()
	if _, err := handle.WaitForExit(context.Background()); err != nil {
		return false, err
	}
	out := drainOutput(stdout, graceMs)
	errOut := drainOutput(stderr, graceMs)
	return out && errOut, nil
}
