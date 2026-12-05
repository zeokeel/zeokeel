// Port of DSH packages/experimental/speech-to-text-sensevoice/tests/protocol.spec.ts:
// private worker readiness and response parsing stop on invalid process/wire
// output.

package speechtotextsensevoice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// childHandle is a handle whose stdout and exit the test drives.
type childHandle struct {
	subprocess.Handle
	stdout     io.ReadCloser
	writer     *io.PipeWriter
	settled    chan struct{}
	once       sync.Once
	outcomeErr error
	noStdout   bool
}

func child() *childHandle {
	reader, writer := io.Pipe()
	return &childHandle{stdout: reader, writer: writer, settled: make(chan struct{})}
}

func (c *childHandle) Stdout() io.ReadCloser {
	if c.noStdout {
		return nil
	}
	return c.stdout
}
func (c *childHandle) Settled() <-chan struct{} { return c.settled }
func (c *childHandle) Done() (subprocess.Outcome, error) {
	<-c.settled
	code := 0
	return subprocess.Outcome{ExitCode: &code}, c.outcomeErr
}
func (c *childHandle) Collected() subprocess.CollectedOutputs { return subprocess.CollectedOutputs{} }

func (c *childHandle) exit(err error) {
	c.once.Do(func() { c.outcomeErr = err; close(c.settled) })
}

func (c *childHandle) write(text string) {
	go func() { _, _ = c.writer.Write([]byte(text)) }()
}

func (c *childHandle) close() { c.exit(nil); _ = c.writer.Close() }

type readyOutcome struct {
	port int
	err  error
}

func readyAsync(handle subprocess.Handle, limit float64, signal context.Context) chan readyOutcome {
	result := make(chan readyOutcome, 1)
	go func() {
		port, err := ReadReady(handle, limit, signal)
		result <- readyOutcome{port, err}
	}()
	return result
}

func awaitReady(t *testing.T, result chan readyOutcome) readyOutcome {
	t.Helper()
	select {
	case outcome := <-result:
		return outcome
	case <-time.After(5 * time.Second):
		t.Fatal("readiness did not settle")
		return readyOutcome{}
	}
}

func TestReadsAFragmentedReadinessFrameThenDetachesItsListener(t *testing.T) {
	c := child()
	pending := readyAsync(c, 100, context.Background())
	_, _ = c.writer.Write([]byte(`{"port":`))
	_, _ = c.writer.Write([]byte("12345}\n"))
	if outcome := awaitReady(t, pending); outcome.err != nil || outcome.port != 12345 {
		t.Fatalf("outcome %+v", outcome)
	}
	// Detached readers keep draining: a later write does not block.
	done := make(chan struct{})
	go func() { _, _ = c.writer.Write([]byte("later output\n")); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stdout not drained after readiness")
	}
	c.close()
}

func TestRejectsMalformedOversizedAndInvalidPortReadinessFrames(t *testing.T) {
	for _, frame := range []string{"no JSON\n", `{"port":0}` + "\n", `{"port":99,"extra":1}` + "\n", strings.Repeat("x", 101)} {
		c := child()
		pending := readyAsync(c, 100, context.Background())
		c.write(frame)
		if outcome := awaitReady(t, pending); outcome.err == nil {
			t.Fatalf("%q accepted", frame)
		}
		c.close()
	}
}

func TestRejectsProcessExitSpawnFailureCancellationAndUnavailableOutput(t *testing.T) {
	exit := child()
	pending := readyAsync(exit, 100, context.Background())
	exit.exit(nil)
	expectError(t, awaitReady(t, pending).err, "before readiness")
	exit.close()
	spawn := child()
	failed := readyAsync(spawn, 100, context.Background())
	spawn.exit(errors.New("spawn failed"))
	expectError(t, awaitReady(t, failed).err, "spawn failed")
	spawn.close()
	c := child()
	signal, cancel := context.WithCancelCause(context.Background())
	cancelled := readyAsync(c, 100, signal)
	cancel(errors.New("cancelled"))
	expectError(t, awaitReady(t, cancelled).err, "cancelled")
	c.close()
	unavailable := child()
	unavailable.noStdout = true
	_, err := ReadReady(unavailable, 100, signal)
	expectError(t, err, "unavailable")
	before := child()
	_, err = ReadReady(before, 100, signal)
	expectError(t, err, "cancelled")
	before.close()
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func TestValidatesCompleteWorkerTranscriptsAndBoundedFailures(t *testing.T) {
	value := `{"text":"测试","audioSeconds":1,"inferenceSeconds":0.1}`
	transcript, err := ReadTranscript(jsonResponse(200, value), 100)
	if err != nil || transcript.Text != "测试" || transcript.AudioSeconds != 1 || transcript.InferenceSeconds != 0.1 {
		t.Fatalf("%+v %v", transcript, err)
	}
	_, err = ReadTranscript(&http.Response{StatusCode: 200, Body: http.NoBody}, 100)
	expectError(t, err, "no response")
	_, err = ReadTranscript(jsonResponse(200, value), 1)
	expectError(t, err, "byte limit")
	_, err = ReadTranscript(jsonResponse(400, `{"error":"unsupported language"}`), 100)
	expectError(t, err, "unsupported language")
	_, err = ReadTranscript(jsonResponse(200, `{"text":"测试","audioSeconds":1,"inferenceSeconds":-1}`), 100)
	expectError(t, err, "")
	_, err = ReadTranscript(jsonResponse(200, "broken"), 100)
	expectError(t, err, "")
}

func TestContainsStdoutFailuresWhileWaitingForReadiness(t *testing.T) {
	c := child()
	failed := readyAsync(c, 100, context.Background())
	_ = c.writer.CloseWithError(errors.New("pipe closed"))
	expectError(t, awaitReady(t, failed).err, "pipe closed")
	c.close()
}

func TestClassifiesMarkedInputFailuresOnlyOnInputStatuses(t *testing.T) {
	for _, status := range []int{400, 413, 500} {
		_, err := ReadTranscript(jsonResponse(status, `{"error":"rejected","code":"invalid-input"}`), 100)
		var input *SpeechInputError
		if err == nil || errors.As(err, &input) != (status != 500) {
			t.Fatalf("%d: %T %v", status, err, err)
		}
	}
}
