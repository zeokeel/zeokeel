// Port of DSH packages/sdk/server/src/process-events.ts.
//
// Records the last process event seen before runtime teardown, for the SDK
// server's liveness failures. The launcher owns signal and failure handling;
// this module only observes.

package sdkserver

import (
	"io"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// Failure text copied into an SDK error message is limited to its first line
// and this many characters (DSH FAILURE_TEXT_LIMIT).
const failureTextLimit = 200

// RuntimeProcessEvent is a process event observed by the hosting plugin entry.
type RuntimeProcessEvent struct {
	// Description is the event name and, for a failure, the first line of its
	// message.
	Description string
	// At is when the event was observed.
	At time.Time
}

// RuntimeObservation is what the hosting plugin entry observes about the
// runtime that surrounds the server.
type RuntimeObservation interface {
	// Unloading reports whether disposal of the whole runtime is in progress,
	// which ends every plugin in the process.
	Unloading() bool
	// LastProcessEvent is the last process event recorded before that
	// disposal began; an observation, not an established cause.
	LastProcessEvent() *RuntimeProcessEvent
}

// runtimeObserver is the Go observation: the runtime fiber's state plus the
// input stream's end. Go's launcher owns SIGTERM/SIGINT and uncaught-failure
// handling (see PARITY deviation 6), so the Node-only listeners have no
// counterpart here; `stdin closed` is still recorded because it precedes a
// teardown the server can blame.
type runtimeObserver struct {
	unloading func() bool
	source    io.Reader

	mu   sync.Mutex
	last *RuntimeProcessEvent
}

// ObserveRuntime observes runtime disposal and input end until ctx is
// disposed. unloading reports whether the whole runtime is being torn down.
func ObserveRuntime(ctx cordis.Context, unloading func() bool, input io.Reader) (RuntimeObservation, error) {
	observer := &runtimeObserver{unloading: unloading}
	if unloading == nil {
		observer.unloading = func() bool { return false }
	}
	sniffer := &endSniffer{reader: input, onEnd: func() { observer.observe("stdin closed") }}
	observer.source = sniffer
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { sniffer.detach() })}
	}); err != nil {
		return nil, err
	}
	return observer, nil
}

// Input returns the wrapping reader that records the end of protocol input.
// The caller must consume the stream through this reader (DSH attaches its
// listeners to the same stream the transport reads); returning nil means the
// observation has no wrapped input and the caller keeps its own reader.
func (o *runtimeObserver) Input() io.Reader { return o.source }

// Unloading implements RuntimeObservation.
func (o *runtimeObserver) Unloading() bool { return o.unloading() }

// LastProcessEvent implements RuntimeObservation.
func (o *runtimeObserver) LastProcessEvent() *RuntimeProcessEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last
}

// observe records description unless runtime disposal already began, so an
// event caused by the teardown does not replace the one before it.
func (o *runtimeObserver) observe(description string) {
	if o.unloading() {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.last = &RuntimeProcessEvent{Description: description, At: time.Now()}
}

// endSniffer reports the first end of the wrapped reader. It never blocks a
// read and never changes the bytes.
type endSniffer struct {
	reader io.Reader
	onEnd  func()

	mu   sync.Mutex
	done bool
}

// Read implements io.Reader.
func (s *endSniffer) Read(p []byte) (int, error) {
	n, err := s.reader.Read(p)
	if err == io.EOF {
		s.mu.Lock()
		first := !s.done
		s.done = true
		s.mu.Unlock()
		if first {
			s.onEnd()
		}
	}
	return n, err
}

func (s *endSniffer) detach() {}
