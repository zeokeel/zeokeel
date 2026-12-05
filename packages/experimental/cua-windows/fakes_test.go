// Test doubles shared by the spec ports: a managed subprocess handle whose
// outcome, streams and collected output the test controls (DSH builds the same
// `SubprocessHandle` literals with `Promise.withResolvers`).

package cuawindows

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// textOutput is one collected output.
type textOutput struct{ text func() string }

func (o textOutput) ReadFromByte(int64) subprocess.OutputRead {
	text := o.text()
	return subprocess.OutputRead{Text: text, NextOffset: int64(len(text))}
}

// collectedText builds a collected output of a fixed text.
func collectedText(text string) subprocess.OutputReader {
	return textOutput{func() string { return text }}
}

// fakeHandle is a controllable subprocess.Handle.
type fakeHandle struct {
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	collected subprocess.CollectedOutputs

	once    sync.Once
	settled chan struct{}
	outcome subprocess.Outcome
	err     error

	terminated  atomic.Int32
	waits       atomic.Int32
	onTerminate func()
	waitForExit func() (bool, error)
}

func newFakeHandle() *fakeHandle { return &fakeHandle{settled: make(chan struct{})} }

func (h *fakeHandle) Stdin() io.WriteCloser                  { return h.stdin }
func (h *fakeHandle) Stdout() io.ReadCloser                  { return h.stdout }
func (h *fakeHandle) Stderr() io.ReadCloser                  { return nil }
func (h *fakeHandle) Control() io.ReadWriteCloser            { return nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs { return h.collected }
func (h *fakeHandle) Settled() <-chan struct{}               { return h.settled }

func (h *fakeHandle) Done() (subprocess.Outcome, error) {
	<-h.settled
	return h.outcome, h.err
}

// resolve settles the process with an exit code (nil = killed) and signal.
func (h *fakeHandle) resolve(code *int, signal string) {
	h.once.Do(func() {
		h.outcome = subprocess.Outcome{ExitCode: code, Signal: signal}
		close(h.settled)
	})
}

// reject settles the process outcome with a failure.
func (h *fakeHandle) reject(err error) {
	h.once.Do(func() {
		h.err = err
		close(h.settled)
	})
}

func (h *fakeHandle) Terminate() {
	h.terminated.Add(1)
	if h.onTerminate != nil {
		h.onTerminate()
	}
}

func (h *fakeHandle) WaitForExit(context.Context) (bool, error) {
	h.waits.Add(1)
	if h.waitForExit != nil {
		return h.waitForExit()
	}
	return true, nil
}

// exit is an exit code pointer.
func exit(code int) *int { return &code }

// spawnFunc adapts a function to Spawner.
type spawnFunc func(subprocess.SpawnSpec) (subprocess.Handle, error)

func (f spawnFunc) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) { return f(spec) }

// fakeRuntime is a subprocess.Runtime whose Spawn the test supplies.
type fakeRuntime struct {
	subprocess.Runtime
	spawn spawnFunc
}

func (r fakeRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	return r.spawn(spec)
}

// eventually polls a condition (DSH `vi.waitFor`).
func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// await receives one result with a deadline.
func await[T any](t *testing.T, what string, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

// async runs f and delivers its error.
func async(f func() error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- f() }()
	return result
}
