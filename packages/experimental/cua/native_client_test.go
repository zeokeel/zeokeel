// Port of DSH packages/experimental/cua/tests/native-client.spec.ts:
// controlled connection streams exercise the platform-independent native
// protocol client. Node streams become an io.Pipe stdout and a recording
// stdin writer; vitest fake timers become short real deadlines.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type ncOptions struct {
	maxRequestBytes     float64
	maxResponseBytes    float64
	timeoutMs           float64
	screenshotTimeoutMs float64
	graceMs             float64
	writeError          error
	cancelWriteError    error
	reportDiagnostic    func(message string)
}

type ncFrame struct {
	cancel bool
	id     string
	method string
	params map[string]any
}

type ncFixture struct {
	t             *testing.T
	client        *NativeClient
	config        NativeClientConfig
	options       ncOptions
	connects      int
	connectConfig NativeClientConfig

	mu           sync.Mutex
	frames       []ncFrame
	writeErr     error // replaces the configured write results ("throw" variants)
	diagnostics  []string
	closeCount   int
	waitCount    int
	doneErr      error
	goneErr      error
	stdinClosed  bool
	stdoutClosed bool

	pr *io.PipeReader
	pw *io.PipeWriter

	doneCh, goneCh, closedCh, waitingCh         chan struct{}
	doneOnce, goneOnce, closedOnce, waitingOnce sync.Once
}

type ncStdin struct{ f *ncFixture }
type ncStdout struct{ f *ncFixture }
type ncChannel struct{ f *ncFixture }

func (s ncStdin) Write(p []byte) (int, error) {
	f := s.f
	var raw map[string]any
	if err := json.Unmarshal(p, &raw); err != nil || len(p) == 0 || p[len(p)-1] != '\n' {
		f.t.Errorf("invalid native frame %q: %v", p, err)
	}
	frame := ncFrame{}
	if raw["type"] == "cancel" {
		if len(raw) != 2 {
			f.t.Errorf("cancel frame has extra fields: %s", p)
		}
		frame.cancel = true
		frame.id, _ = raw["id"].(string)
	} else {
		if len(raw) != 3 {
			f.t.Errorf("request frame has unexpected fields: %s", p)
		}
		frame.id, _ = raw["id"].(string)
		frame.method, _ = raw["method"].(string)
		frame.params, _ = raw["params"].(map[string]any)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames = append(f.frames, frame)
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if frame.cancel && f.options.cancelWriteError != nil {
		return 0, f.options.cancelWriteError
	}
	if !frame.cancel && f.options.writeError != nil {
		return 0, f.options.writeError
	}
	return len(p), nil
}

func (s ncStdin) Close() error {
	s.f.mu.Lock()
	s.f.stdinClosed = true
	s.f.mu.Unlock()
	return nil
}

func (s ncStdout) Read(p []byte) (int, error) { return s.f.pr.Read(p) }

func (s ncStdout) Close() error {
	s.f.mu.Lock()
	s.f.stdoutClosed = true
	s.f.mu.Unlock()
	return s.f.pr.Close()
}

func (c ncChannel) Stdin() io.Writer      { return ncStdin(c) }
func (c ncChannel) Stdout() io.Reader     { return ncStdout(c) }
func (c ncChannel) Done() <-chan struct{} { return c.f.doneCh }
func (c ncChannel) Err() error            { c.f.mu.Lock(); defer c.f.mu.Unlock(); return c.f.doneErr }
func (c ncChannel) Close() {
	c.f.mu.Lock()
	c.f.closeCount++
	c.f.mu.Unlock()
	c.f.closedOnce.Do(func() { close(c.f.closedCh) })
}
func (c ncChannel) WaitForClose() error {
	c.f.mu.Lock()
	c.f.waitCount++
	c.f.mu.Unlock()
	c.f.waitingOnce.Do(func() { close(c.f.waitingCh) })
	<-c.f.goneCh
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	return c.f.goneErr
}

func orDefault(value, fallback float64) float64 {
	if value == 0 {
		return fallback
	}
	return value
}

func newNC(t *testing.T, options ncOptions) *ncFixture {
	t.Helper()
	f := &ncFixture{t: t, options: options,
		doneCh: make(chan struct{}), goneCh: make(chan struct{}), closedCh: make(chan struct{}), waitingCh: make(chan struct{})}
	f.pr, f.pw = io.Pipe()
	f.config = NativeClientConfig{
		HelperPath: "/fixture/helper", Cwd: "/fixture", AxTimeoutMs: 321, TimeoutMs: orDefault(options.timeoutMs, 60_000),
		ConnectTimeoutMs: 5000, ScreenshotTimeoutMs: orDefault(options.screenshotTimeoutMs, 5000),
		MaxRequestBytes: orDefault(options.maxRequestBytes, 1024), MaxResponseBytes: orDefault(options.maxResponseBytes, 1024),
		GraceMs: orDefault(options.graceMs, 10), TextEventIntervalMs: 0.5, MaxClickHoldMs: 5000,
	}
	report := func(message string) {
		f.mu.Lock()
		f.diagnostics = append(f.diagnostics, message)
		f.mu.Unlock()
		if options.reportDiagnostic != nil {
			options.reportDiagnostic(message)
		}
	}
	client, err := NewNativeClient(cordis.Context{}, f.config, func(_ cordis.Context, config NativeClientConfig) (NativeChannel, error) {
		f.connects++
		f.connectConfig = config
		return ncChannel{f}, nil
	}, report)
	if err != nil {
		t.Fatal(err)
	}
	f.client = client
	t.Cleanup(func() {
		f.finish()
		disposed := make(chan struct{})
		go func() { _ = client.Dispose(); close(disposed) }()
		select {
		case <-disposed:
		case <-time.After(5 * time.Second):
			t.Error("fixture disposal did not settle")
		}
		_ = f.pw.Close()
	})
	return f
}

func (f *ncFixture) resolveDone(err error) {
	f.doneOnce.Do(func() {
		f.mu.Lock()
		f.doneErr = err
		f.mu.Unlock()
		close(f.doneCh)
	})
}

func (f *ncFixture) resolveGone(err error) {
	f.goneOnce.Do(func() {
		f.mu.Lock()
		f.goneErr = err
		f.mu.Unlock()
		close(f.goneCh)
	})
}

func (f *ncFixture) finish() { f.resolveDone(nil); f.resolveGone(nil) }

// write delivers helper output; it returns once the client read it.
func (f *ncFixture) write(data []byte) { _, _ = f.pw.Write(data) }

func (f *ncFixture) reply(value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(append(encoded, '\n'))
}

func (f *ncFixture) requests() []ncFrame {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ncFrame
	for _, frame := range f.frames {
		if !frame.cancel {
			out = append(out, frame)
		}
	}
	return out
}

func (f *ncFixture) cancellations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, frame := range f.frames {
		if frame.cancel {
			out = append(out, frame.id)
		}
	}
	return out
}

func (f *ncFixture) methods() []string {
	var out []string
	for _, request := range f.requests() {
		out = append(out, request.method)
	}
	return out
}

func (f *ncFixture) counts() (closes, waits int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeCount, f.waitCount
}

func (f *ncFixture) diagnosticText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.diagnostics, "\n")
}

func (f *ncFixture) streamsClosed() (stdout, stdin bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stdoutClosed, f.stdinClosed
}

// waitRequests waits until n requests were dispatched and returns the last ID.
func (f *ncFixture) waitRequests(n int) string {
	f.t.Helper()
	eventually(f.t, "native requests dispatched", func() bool { return len(f.requests()) >= n })
	requests := f.requests()
	return requests[len(requests)-1].id
}

func (f *ncFixture) id() string {
	f.t.Helper()
	return f.waitRequests(1)
}

func (f *ncFixture) activeSettled() bool {
	f.client.mu.Lock()
	defer f.client.mu.Unlock()
	return f.client.active == nil
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

type ncResult struct {
	value json.RawMessage
	err   error
}

func ncGo(fn func() (json.RawMessage, error)) <-chan ncResult {
	ch := make(chan ncResult, 1)
	go func() {
		value, err := fn()
		ch <- ncResult{value, err}
	}()
	return ch
}

func ncGoErr(fn func() error) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	return ch
}

func ncAwait(t *testing.T, ch <-chan ncResult) ncResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("native operation did not settle")
		return ncResult{}
	}
}

func ncAwaitErr(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("native operation did not settle")
		return nil
	}
}

func (f *ncFixture) request(signal context.Context, method string, params map[string]any, callID string) <-chan ncResult {
	return ncGo(func() (json.RawMessage, error) { return f.client.Request(signal, method, params, callID) })
}

func (f *ncFixture) cleanup(method string, params map[string]any) <-chan ncResult {
	return ncGo(func() (json.RawMessage, error) { return f.client.RequestCleanup(method, params) })
}

func nativeCode(err error) string {
	if native, ok := AsNativeError(err); ok {
		return native.Code
	}
	return ""
}

func expectCode(t *testing.T, err error, code string) {
	t.Helper()
	if got := nativeCode(err); got != code {
		t.Fatalf("expected native code %s, got %q (%v)", code, got, err)
	}
}

func expectResult(t *testing.T, result ncResult, want string) {
	t.Helper()
	if result.err != nil {
		t.Fatalf("expected %s, got error %v", want, result.err)
	}
	var got, expected any
	if err := json.Unmarshal(result.value, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("expected %s, got %s", want, result.value)
	}
}

func expectPending(t *testing.T, ch <-chan ncResult) {
	t.Helper()
	time.Sleep(20 * time.Millisecond)
	select {
	case result := <-ch:
		t.Fatalf("operation settled early: %+v", result)
	default:
	}
}

func expectAggregate(t *testing.T, err error, errs ...error) *AggregateError {
	t.Helper()
	aggregate, ok := err.(*AggregateError)
	if !ok {
		t.Fatalf("both native and close failures must remain available, got %T %v", err, err)
	}
	if len(aggregate.Errors) != len(errs) {
		t.Fatalf("aggregate errors = %v, want %v", aggregate.Errors, errs)
	}
	for i := range errs {
		if errs[i] != nil && aggregate.Errors[i] != errs[i] {
			t.Fatalf("aggregate error %d = %v, want %v", i, aggregate.Errors[i], errs[i])
		}
	}
	return aggregate
}

type sharedRelease struct {
	once sync.Once
	err  error
	run  func() error
}

func (s *sharedRelease) call() error {
	s.once.Do(func() { s.err = s.run() })
	return s.err
}

func TestNativeClientWaitsForMouseReleaseBeforeNextRequest(t *testing.T) {
	f := newNC(t, ncOptions{})
	cleanup := f.cleanup("releaseSystemButton", map[string]any{})
	id := f.waitRequests(1)
	next := f.request(context.Background(), "getState", map[string]any{"appHandle": "retained-app"}, "")
	expectPending(t, next)
	if got := f.methods(); !reflect.DeepEqual(got, []string{"releaseSystemButton"}) {
		t.Fatalf("methods = %v", got)
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
	if result := ncAwait(t, cleanup); result.err != nil {
		t.Fatal(result.err)
	}
	id = f.waitRequests(2)
	if got := f.methods(); !reflect.DeepEqual(got, []string{"releaseSystemButton", "getState"}) {
		t.Fatalf("methods = %v", got)
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"snapshotId": "fresh"}})
	expectResult(t, ncAwait(t, next), `{"snapshotId":"fresh"}`)
}

func TestNativeClientCancelledDuringMouseReleaseStaysOffStream(t *testing.T) {
	f := newNC(t, ncOptions{})
	cleanup := f.cleanup("releaseSystemButton", map[string]any{})
	id := f.waitRequests(1)
	signal, cancel := context.WithCancel(context.Background())
	next := f.request(signal, "getState", map[string]any{}, "")
	expectPending(t, next)
	cancel()
	f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
	if result := ncAwait(t, cleanup); result.err != nil {
		t.Fatal(result.err)
	}
	expectCode(t, ncAwait(t, next).err, "NATIVE_CANCELLED")
	if got := f.methods(); !reflect.DeepEqual(got, []string{"releaseSystemButton"}) {
		t.Fatalf("methods = %v", got)
	}
	if len(f.cancellations()) != 0 || f.client.Disposed() {
		t.Fatal("a cancelled waiting request must not touch the connection")
	}
}

func TestNativeClientRefusesWaitingRequestWhenReleaseFails(t *testing.T) {
	f := newNC(t, ncOptions{})
	cleanup := f.cleanup("releaseSystemButton", map[string]any{})
	id := f.waitRequests(1)
	next := f.request(context.Background(), "getState", map[string]any{}, "")
	expectPending(t, next)
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "RELEASE_REFUSED", "message": "Release was not acknowledged"}})
	f.finish()
	expectCode(t, ncAwait(t, cleanup).err, "RELEASE_REFUSED")
	expectCode(t, ncAwait(t, next).err, "RELEASE_REFUSED")
	if got := f.methods(); !reflect.DeepEqual(got, []string{"releaseSystemButton"}) {
		t.Fatalf("methods = %v", got)
	}
	if !f.client.Disposed() {
		t.Fatal("a refused release must dispose the connection")
	}
}

func TestNativeClientCleanupAfterInterruptedRequest(t *testing.T) {
	f := newNC(t, ncOptions{})
	active := f.request(context.Background(), "getState", map[string]any{}, "")
	id := f.waitRequests(1)
	release := f.cleanup("releaseHeldKeys", map[string]any{"runId": "program"})
	expectPending(t, release)
	if len(f.requests()) != 1 {
		t.Fatal("cleanup must wait for the active request")
	}
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "paused"}})
	if err := ncAwait(t, active).err; err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("active request error = %v", err)
	}
	id = f.waitRequests(2)
	if got := f.methods(); !reflect.DeepEqual(got, []string{"getState", "releaseHeldKeys"}) {
		t.Fatalf("methods = %v", got)
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
	expectResult(t, ncAwait(t, release), `{"dispatched":true}`)
}

func TestNativeClientSharedCleanupBeforeClosing(t *testing.T) {
	for _, trigger := range []string{"connection", "resource"} {
		t.Run(trigger, func(t *testing.T) {
			f := newNC(t, ncOptions{})
			entered := make(chan struct{})
			var enteredOnce sync.Once
			var remove func()
			release := &sharedRelease{}
			release.run = func() error {
				_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{"runId": "shared"})
				remove()
				return err
			}
			var err error
			remove, err = f.client.RegisterCleanup(func(canRequest bool) error {
				if !canRequest {
					t.Error("graceful disposal must allow cleanup requests")
				}
				enteredOnce.Do(func() { close(entered) })
				return release.call()
			})
			if err != nil {
				t.Fatal(err)
			}
			var pending <-chan error
			if trigger == "resource" {
				pending = ncGoErr(release.call)
				f.waitRequests(1)
			}
			closing := ncGoErr(f.client.Dispose)
			eventually(t, "disposal start", f.client.Disposed)
			second := ncGoErr(f.client.Dispose)
			denied := f.request(context.Background(), "click", map[string]any{}, "")
			if _, err := f.client.RegisterCleanup(func(bool) error { return nil }); err == nil || !strings.Contains(err.Error(), "closing helper") {
				t.Fatalf("registration during disposal = %v", err)
			}
			waitClosed(t, "cleanup entry", entered)
			id := f.waitRequests(1)
			if got := f.methods(); !reflect.DeepEqual(got, []string{"releaseHeldKeys"}) {
				t.Fatalf("methods = %v", got)
			}
			if len(f.cancellations()) != 0 {
				t.Fatal("no cancellation expected")
			}
			if closes, _ := f.counts(); closes != 0 {
				t.Fatal("connection closed before cleanup acknowledgement")
			}
			f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
			waitClosed(t, "transport close wait", f.waitingCh)
			if closes, _ := f.counts(); closes != 1 {
				t.Fatalf("close called %d times", closes)
			}
			if stdout, _ := f.streamsClosed(); stdout {
				t.Fatal("stdout destroyed before connection closure")
			}
			f.finish()
			if err := ncAwaitErr(t, closing); err != nil {
				t.Fatal(err)
			}
			if err := ncAwaitErr(t, second); err != nil {
				t.Fatal(err)
			}
			if pending != nil {
				if err := ncAwaitErr(t, pending); err != nil {
					t.Fatal(err)
				}
			}
			expectCode(t, ncAwait(t, denied).err, "NATIVE_CLOSED")
			if err := release.call(); err != nil {
				t.Fatal(err)
			}
			if len(f.requests()) != 1 {
				t.Fatal("cleanup must be shared")
			}
			if _, waits := f.counts(); waits != 1 {
				t.Fatalf("waitForClose called %d times", waits)
			}
			if stdout, stdin := f.streamsClosed(); !stdout || !stdin {
				t.Fatal("streams must be destroyed after closure")
			}
		})
	}
}

func TestNativeClientScreenshotDiagnosticsOnGracefulCancellation(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "graceful-capture")
	f.waitRequests(1)
	f.reply(map[string]any{"type": "diagnostic", "requestId": "graceful-capture", "stage": "capture-image.begin", "elapsedMs": 2})
	entered := make(chan struct{})
	if _, err := f.client.RegisterCleanup(func(bool) error {
		close(entered)
		_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{"runId": "graceful"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closing := ncGoErr(f.client.Dispose)
	waitClosed(t, "cleanup entry", entered)
	eventually(t, "cancellation", func() bool { return reflect.DeepEqual(f.cancellations(), []string{"graceful-capture"}) })
	f.reply(map[string]any{"id": "graceful-capture", "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "capture cancelled"}})
	id := f.waitRequests(2)
	if got := f.methods(); !reflect.DeepEqual(got, []string{"screenshot", "releaseHeldKeys"}) {
		t.Fatalf("methods = %v", got)
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
	waitClosed(t, "transport close wait", f.waitingCh)
	if strings.Contains(f.diagnosticText(), "host.settled") {
		t.Fatal("screenshot settled before disposal completed")
	}
	f.finish()
	if err := ncAwaitErr(t, closing); err != nil {
		t.Fatal(err)
	}
	failure := ncAwait(t, pending).err
	expectCode(t, failure, "NATIVE_CANCELLED")
	if !strings.Contains(failure.Error(), "capture-image.begin") || strings.Contains(failure.Error(), "NATIVE_DISPOSED") {
		t.Fatalf("failure message = %q", failure.Error())
	}
	if !strings.Contains(f.diagnosticText(), "host.settled") {
		t.Fatal("missing host.settled diagnostic")
	}
}

func TestNativeClientFatalCleanupSettlesWithoutRecursion(t *testing.T) {
	for _, kind := range []string{"write", "protocol", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			options := ncOptions{timeoutMs: 25, graceMs: 10}
			if kind != "timeout" {
				options.timeoutMs = 60_000
			}
			if kind == "write" {
				options.writeError = errors.New("cleanup pipe failed")
			}
			f := newNC(t, options)
			joined := make(chan struct{})
			var joinedOnce sync.Once
			release := &sharedRelease{run: func() error {
				_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{"runId": "failing"})
				return err
			}}
			if _, err := f.client.RegisterCleanup(func(bool) error {
				joinedOnce.Do(func() { close(joined) })
				return release.call()
			}); err != nil {
				t.Fatal(err)
			}
			pending := ncGoErr(release.call)
			f.waitRequests(1)
			closing := ncGoErr(f.client.Dispose)
			waitClosed(t, "cleanup join", joined)
			if kind == "protocol" {
				f.write([]byte("{invalid}\n"))
			}
			waitClosed(t, "connection close", f.closedCh)
			if closes, _ := f.counts(); closes != 1 {
				t.Fatalf("close called %d times", closes)
			}
			if len(f.cancellations()) != 0 {
				t.Fatal("fatal cleanup must not send cancellation")
			}
			f.finish()
			first, second := ncAwaitErr(t, pending), ncAwaitErr(t, closing)
			code := map[string]string{"write": "NATIVE_IO", "protocol": "NATIVE_PROTOCOL", "timeout": "NATIVE_TIMEOUT"}[kind]
			expectCode(t, first, code)
			expectCode(t, second, code)
			if first != second {
				t.Fatal("both cleanup callers must share one failure")
			}
			if stdout, stdin := f.streamsClosed(); !stdout || !stdin {
				t.Fatal("streams must be destroyed")
			}
		})
	}
}

func TestNativeClientStandaloneCleanupInvalidation(t *testing.T) {
	for _, kind := range []string{"refusal", "request-limit"} {
		t.Run(kind, func(t *testing.T) {
			options := ncOptions{}
			if kind == "request-limit" {
				options.maxRequestBytes = 32
			}
			f := newNC(t, options)
			cleanup := f.cleanup("releaseHeldKeys", map[string]any{"runId": "standalone"})
			want := "NATIVE_REQUEST_LIMIT"
			if kind == "refusal" {
				want = "RELEASE_REFUSED"
				f.reply(map[string]any{"id": f.id(), "error": map[string]any{"code": "RELEASE_REFUSED", "message": "release not acknowledged"}})
			}
			eventually(t, "connection close", func() bool { closes, _ := f.counts(); return closes == 1 })
			denied := f.request(context.Background(), "click", map[string]any{}, "")
			waitClosed(t, "transport close wait", f.waitingCh)
			wantRequests := 0
			if kind == "refusal" {
				wantRequests = 1
			}
			if got := len(f.requests()); got != wantRequests {
				t.Fatalf("requests = %d", got)
			}
			f.finish()
			expectCode(t, ncAwait(t, cleanup).err, want)
			expectCode(t, ncAwait(t, denied).err, "NATIVE_CLOSED")
		})
	}
}

func TestNativeClientTimedOutStandaloneCleanupIgnoresLateAck(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 25, graceMs: 10})
	cleanup := f.cleanup("releaseHeldKeys", map[string]any{"runId": "expired"})
	id := f.id()
	waitClosed(t, "connection close", f.closedCh)
	if closes, _ := f.counts(); closes != 1 || len(f.cancellations()) != 0 {
		t.Fatal("timed-out cleanup must close without cancellation")
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"dispatched": true}})
	f.finish()
	expectCode(t, ncAwait(t, cleanup).err, "NATIVE_TIMEOUT")
	if !f.client.Disposed() {
		t.Fatal("expected disposal")
	}
}

func TestNativeClientRetainsOriginalFailureWhenClosureFails(t *testing.T) {
	for _, kind := range []string{"request", "cleanup"} {
		t.Run(kind, func(t *testing.T) {
			f := newNC(t, ncOptions{})
			original := NewNativeError("NATIVE_IO", "original connection failure", nil)
			closeFailure := errors.New("connection close acknowledgement failed")
			var pending <-chan ncResult
			if kind == "request" {
				pending = f.request(context.Background(), "screenshot", map[string]any{}, "failed-capture")
			} else {
				pending = f.cleanup("releaseHeldKeys", map[string]any{"runId": "both-failed"})
			}
			f.waitRequests(1)
			if kind == "request" {
				f.reply(map[string]any{"type": "diagnostic", "requestId": "failed-capture", "stage": "capture-image.begin", "elapsedMs": 2})
			}
			_ = f.pw.CloseWithError(original)
			waitClosed(t, "transport close wait", f.waitingCh)
			if strings.Contains(f.diagnosticText(), "host.settled") {
				t.Fatal("settled before closure")
			}
			f.resolveGone(closeFailure)
			f.resolveDone(nil)
			failure := ncAwait(t, pending).err
			aggregate := expectAggregate(t, failure, original, closeFailure)
			if aggregate.Cause != original {
				t.Fatal("aggregate cause must be the original failure")
			}
			if kind == "request" {
				if !strings.Contains(original.Message, "capture-image.begin") {
					t.Fatalf("original message = %q", original.Message)
				}
				if !strings.Contains(f.diagnosticText(), "host.settled") {
					t.Fatal("missing host.settled")
				}
				// The tool pipeline renders this error's text.
				text := failure.Error()
				for _, part := range []string{"NATIVE_IO: original connection failure", "connection close acknowledgement failed", "capture-image.begin"} {
					if !strings.Contains(text, part) {
						t.Fatalf("model-visible failure lacks %q: %s", part, text)
					}
				}
			}
			if stdout, stdin := f.streamsClosed(); !stdout || !stdin {
				t.Fatal("streams must be destroyed")
			}
		})
	}
}

func TestNativeClientSharesAggregatedCleanupFailureWithDisposal(t *testing.T) {
	f := newNC(t, ncOptions{})
	original := NewNativeError("NATIVE_IO", "cleanup dispatch failed", nil)
	closeFailure := errors.New("transport close failed")
	release := &sharedRelease{run: func() error {
		_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{"runId": "shared-failure"})
		return err
	}}
	if _, err := f.client.RegisterCleanup(func(bool) error { return release.call() }); err != nil {
		t.Fatal(err)
	}
	pending := ncGoErr(release.call)
	f.waitRequests(1)
	closing := ncGoErr(f.client.Dispose)
	_ = f.pw.CloseWithError(original)
	waitClosed(t, "transport close wait", f.waitingCh)
	f.resolveGone(closeFailure)
	f.resolveDone(nil)
	first, second := ncAwaitErr(t, pending), ncAwaitErr(t, closing)
	aggregate := expectAggregate(t, first, original, closeFailure)
	if aggregate.Cause != original {
		t.Fatal("aggregate cause must be the original failure")
	}
	if second != first {
		t.Fatalf("disposal failure = %v, want the shared cleanup failure", second)
	}
	if closes, waits := f.counts(); closes != 1 || waits != 1 {
		t.Fatalf("close=%d waitForClose=%d", closes, waits)
	}
}

func TestNativeClientLocalCleanupAfterInvalidation(t *testing.T) {
	f := newNC(t, ncOptions{})
	entered := make(chan struct{})
	var modes []bool
	if _, err := f.client.RegisterCleanup(func(canRequest bool) error {
		modes = append(modes, canRequest)
		close(entered)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.client.Invalidate()
	if closes, _ := f.counts(); closes != 1 {
		t.Fatalf("close called %d times", closes)
	}
	closing := ncGoErr(f.client.Dispose)
	waitClosed(t, "cleanup entry", entered)
	if !reflect.DeepEqual(modes, []bool{false}) || len(f.requests()) != 0 {
		t.Fatalf("modes=%v requests=%d", modes, len(f.requests()))
	}
	f.finish()
	if err := ncAwaitErr(t, closing); err != nil {
		t.Fatal(err)
	}
	_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{})
	expectCode(t, err, "NATIVE_DISPOSED")
	if len(f.requests()) != 0 {
		t.Fatal("no native write expected")
	}
}

func TestNativeClientRetainsNativeFailureFromRegisteredCleanup(t *testing.T) {
	for _, kind := range []string{"same", "additional"} {
		t.Run(kind, func(t *testing.T) {
			f := newNC(t, ncOptions{})
			original := NewNativeError("NATIVE_IO", "transport failed", nil)
			local := errors.New("local resource cleanup failed")
			var combined error = original
			if kind == "additional" {
				combined = &AggregateError{Message: "Resource cleanup failed", Errors: []error{original, local}}
			}
			if _, err := f.client.RegisterCleanup(func(bool) error { return combined }); err != nil {
				t.Fatal(err)
			}
			pending := f.request(context.Background(), "getState", map[string]any{}, "")
			f.waitRequests(1)
			_ = f.pw.CloseWithError(original)
			waitClosed(t, "transport close wait", f.waitingCh)
			f.finish()
			if err := ncAwait(t, pending).err; err != combined {
				t.Fatalf("error = %v, want %v", err, combined)
			}
		})
	}
}

func TestNativeClientQueuedCleanupsSettleAfterRefusal(t *testing.T) {
	f := newNC(t, ncOptions{})
	var mu sync.Mutex
	var settled []string
	for _, runID := range []string{"first", "second"} {
		if _, err := f.client.RegisterCleanup(func(bool) error {
			defer func() { mu.Lock(); settled = append(settled, runID); mu.Unlock() }()
			_, err := f.client.RequestCleanup("releaseHeldKeys", map[string]any{"runId": runID})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	closing := ncGoErr(f.client.Dispose)
	id := f.waitRequests(1)
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "RELEASE_REFUSED", "message": "first release failed"}})
	eventually(t, "connection close", func() bool { closes, _ := f.counts(); return closes == 1 })
	f.finish()
	expectCode(t, ncAwaitErr(t, closing), "RELEASE_REFUSED")
	// Go runs the registered callbacks concurrently, so either one may be the
	// single dispatched release; the other settles without a write.
	if requests := f.requests(); len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(settled) != 2 {
		t.Fatalf("settled = %v", settled)
	}
}

func TestNativeClientSubmitsScreenshotBeforeSinkCancels(t *testing.T) {
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newNC(t, ncOptions{graceMs: 5000, reportDiagnostic: func(message string) {
		if strings.Contains(message, "host.dispatch") {
			cancel()
		}
	}})
	pending := f.request(signal, "screenshot", map[string]any{}, "")
	id := f.id()
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	f.mu.Lock()
	order := []bool{f.frames[0].cancel, f.frames[1].cancel}
	f.mu.Unlock()
	if !reflect.DeepEqual(order, []bool{false, true}) {
		t.Fatalf("frame order = %v", order)
	}
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "capture stopped"}})
	expectCode(t, ncAwait(t, pending).err, "NATIVE_CANCELLED")
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("cancellation must keep the connection")
	}
}

func TestNativeClientPassesLimitsToChannel(t *testing.T) {
	f := newNC(t, ncOptions{maxRequestBytes: 4096, maxResponseBytes: 8192, timeoutMs: 1234})
	if f.connects != 1 || f.connectConfig != f.config {
		t.Fatalf("connects=%d config=%+v", f.connects, f.connectConfig)
	}
	if f.config.MaxRequestBytes != 4096 || f.config.MaxResponseBytes != 8192 || f.config.TimeoutMs != 1234 {
		t.Fatalf("config = %+v", f.config)
	}
}

func TestNativeClientUsesLoggedInvocationID(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "activate", map[string]any{"appHandle": "app-one"}, "foreground-call")
	if id := f.id(); id != "foreground-call" {
		t.Fatalf("id = %s", id)
	}
	f.reply(map[string]any{"id": "foreground-call", "result": map[string]any{"dispatched": true}})
	expectResult(t, ncAwait(t, pending), `{"dispatched":true}`)
}

func TestNativeClientSplitUTF8AndRefusalCodes(t *testing.T) {
	f := newNC(t, ncOptions{})
	first := f.request(context.Background(), "listApps", map[string]any{}, "")
	encoded, _ := json.Marshal(map[string]any{"id": f.id(), "result": []any{map[string]any{"name": "编辑器"}}})
	for _, b := range append(encoded, '\n') {
		f.write([]byte{b})
	}
	expectResult(t, ncAwait(t, first), `[{"name":"编辑器"}]`)
	second := f.request(context.Background(), "click", map[string]any{"appHandle": "app-one"}, "")
	f.reply(map[string]any{"id": f.waitRequests(2), "error": map[string]any{"code": "STALE_SNAPSHOT", "message": "Refresh observation"}})
	err := ncAwait(t, second).err
	native, ok := AsNativeError(err)
	if !ok || native.ErrorName() != "NativeError" || native.Code != "STALE_SNAPSHOT" || native.Error() != "STALE_SNAPSHOT: Refresh observation" {
		t.Fatalf("refusal = %#v", err)
	}
	if f.client.Disposed() {
		t.Fatal("a refusal must keep the connection")
	}
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("a refusal must not close")
	}
	third := f.request(context.Background(), "getCapabilities", map[string]any{}, "")
	f.reply(map[string]any{"id": f.waitRequests(3), "result": nil})
	expectResult(t, ncAwait(t, third), `null`)
	if f.connects != 1 {
		t.Fatal("expected one connection")
	}
}

func TestNativeClientInvalidResponsesInvalidateConnection(t *testing.T) {
	for _, kind := range []string{"malformed", "wrong-id", "both", "neither", "empty-code", "extra-field", "invalid-utf8", "extra-frame", "duplicate-reply"} {
		t.Run(kind, func(t *testing.T) {
			f := newNC(t, ncOptions{})
			pending := f.request(context.Background(), "listApps", map[string]any{}, "")
			id := f.id()
			valid, _ := json.Marshal(map[string]any{"id": id, "result": []any{}})
			switch kind {
			case "malformed":
				f.write([]byte("{broken}\n"))
			case "wrong-id":
				f.reply(map[string]any{"id": "not-active", "result": []any{}})
			case "both":
				f.reply(map[string]any{"id": id, "result": []any{}, "error": map[string]any{"code": "failure", "message": "bad"}})
			case "neither":
				f.reply(map[string]any{"id": id})
			case "empty-code":
				f.reply(map[string]any{"id": id, "error": map[string]any{"code": "", "message": "bad"}})
			case "extra-field":
				f.reply(map[string]any{"id": id, "result": []any{}, "extra": true})
			case "invalid-utf8":
				f.write([]byte(`{"id":"` + id + `","result":"` + "\xff" + "\"}\n"))
			case "extra-frame":
				f.write([]byte(string(valid) + "\n{}\n"))
			default:
				f.write([]byte(string(valid) + "\n" + string(valid) + "\n"))
			}
			eventually(t, "invalidation", func() bool { closes, _ := f.counts(); return closes == 1 && f.client.Disposed() })
			f.finish()
			expectCode(t, ncAwait(t, pending).err, "NATIVE_PROTOCOL")
			_, err := f.client.Request(context.Background(), "listApps", map[string]any{}, "")
			expectCode(t, err, "NATIVE_CLOSED")
			if len(f.requests()) != 1 {
				t.Fatal("no further request expected")
			}
		})
	}
}

func TestNativeClientResponseLimitCountsUTF8AndNewline(t *testing.T) {
	f := newNC(t, ncOptions{maxResponseBytes: 128})
	first := f.request(context.Background(), "listApps", map[string]any{}, "")
	id := f.id()
	base := stringifyJS(newObject("id", id, "result", "")) + "\n"
	value := strings.Repeat("x", 128-len(base))
	f.write([]byte(stringifyJS(newObject("id", id, "result", value)) + "\n"))
	expectResult(t, ncAwait(t, first), `"`+value+`"`)
	second := f.request(context.Background(), "listApps", map[string]any{}, "")
	id = f.waitRequests(2)
	bytes := []byte(stringifyJS(newObject("id", id, "result", value[1:]+"é")) + "\n")
	if len(bytes) != 129 {
		t.Fatalf("frame length = %d", len(bytes))
	}
	f.write(bytes[:90])
	f.write(bytes[90:])
	f.finish()
	expectCode(t, ncAwait(t, second).err, "NATIVE_RESPONSE_LIMIT")
}

func TestNativeClientAssemblesFragmentedLargeResponse(t *testing.T) {
	f := newNC(t, ncOptions{maxResponseBytes: 1024 * 1024})
	pending := f.request(context.Background(), "listApps", map[string]any{}, "")
	value := strings.Repeat("x", 512*1024)
	bytes := []byte(stringifyJS(newObject("id", f.id(), "result", value)) + "\n")
	f.write([]byte{})
	for offset := 0; offset < len(bytes); offset += 64 * 1024 {
		f.write(bytes[offset:min(offset+64*1024, len(bytes))])
	}
	result := ncAwait(t, pending)
	if result.err != nil || string(result.value) != `"`+value+`"` {
		t.Fatalf("large response not assembled: %v", result.err)
	}
	if f.client.Disposed() {
		t.Fatal("expected the connection to survive")
	}
}

func TestNativeClientBoundsRequestBytes(t *testing.T) {
	f := newNC(t, ncOptions{maxRequestBytes: 128})
	envelope := stringifyJS(newObject("id", strings.Repeat("0", 36), "method", "typeText", "params", newObject("text", ""))) + "\n"
	text := strings.Repeat("x", 128-len(envelope))
	first := f.request(context.Background(), "typeText", map[string]any{"text": text}, "")
	f.reply(map[string]any{"id": f.id(), "result": map[string]any{"dispatched": true}})
	expectResult(t, ncAwait(t, first), `{"dispatched":true}`)
	_, err := f.client.Request(context.Background(), "typeText", map[string]any{"text": text[1:] + "é"}, "")
	expectCode(t, err, "NATIVE_REQUEST_LIMIT")
	if len(f.requests()) != 1 || f.client.Disposed() {
		t.Fatal("an oversized request must not be written or invalidate the connection")
	}
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("unexpected close")
	}
	next := f.request(context.Background(), "listApps", map[string]any{}, "")
	f.reply(map[string]any{"id": f.waitRequests(2), "result": []any{}})
	expectResult(t, ncAwait(t, next), `[]`)
}

func TestNativeClientRejectsOversizedUnterminatedResponse(t *testing.T) {
	f := newNC(t, ncOptions{maxResponseBytes: 64})
	pending := f.request(context.Background(), "listApps", map[string]any{}, "")
	f.id()
	f.write([]byte(strings.Repeat("x", 65)))
	f.write([]byte("late output"))
	f.finish()
	expectCode(t, ncAwait(t, pending).err, "NATIVE_RESPONSE_LIMIT")
	if closes, _ := f.counts(); closes != 1 {
		t.Fatalf("close called %d times", closes)
	}
}

func TestNativeClientProducerResponseLimitInvalidates(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "")
	f.reply(map[string]any{"id": f.id(), "error": map[string]any{"code": "NATIVE_RESPONSE_LIMIT", "message": "Reply exceeded helper byte limit"}})
	eventually(t, "invalidation", func() bool { closes, _ := f.counts(); return closes == 1 && f.client.Disposed() })
	f.finish()
	expectCode(t, ncAwait(t, pending).err, "NATIVE_RESPONSE_LIMIT")
}

func TestNativeClientWaitsForCancellationAcknowledgement(t *testing.T) {
	f := newNC(t, ncOptions{graceMs: 5000})
	signal, cancel := context.WithCancel(context.Background())
	pending := f.request(signal, "screenshot", map[string]any{"appHandle": "retained-app"}, "")
	id := f.id()
	cancel()
	eventually(t, "cancel frame", func() bool { return reflect.DeepEqual(f.cancellations(), []string{id}) })
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("cancellation must not close")
	}
	expectPending(t, pending)
	_, err := f.client.Request(context.Background(), "getState", map[string]any{}, "")
	expectCode(t, err, "NATIVE_BUSY")
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Capture stopped"}})
	expectCode(t, ncAwait(t, pending).err, "NATIVE_CANCELLED")
	if f.client.Disposed() {
		t.Fatal("acknowledged cancellation keeps the connection")
	}
	next := f.request(context.Background(), "getState", map[string]any{"appHandle": "retained-app"}, "")
	f.reply(map[string]any{"id": f.waitRequests(2), "result": map[string]any{"snapshotId": "fresh"}})
	expectResult(t, ncAwait(t, next), `{"snapshotId":"fresh"}`)
	if stdout, _ := f.streamsClosed(); f.connects != 1 || stdout {
		t.Fatal("the same connection must remain open")
	}
}

func TestNativeClientPreCancelledOperation(t *testing.T) {
	f := newNC(t, ncOptions{})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.client.Request(signal, "click", map[string]any{}, "")
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) {
		t.Fatalf("expected a HarnessError, got %T", err)
	}
	native, ok := AsNativeError(err)
	if !ok || native.ErrorName() != "NativeError" || native.Code != "NATIVE_CANCELLED" {
		t.Fatalf("error = %v", err)
	}
	if len(f.requests()) != 0 || f.client.Disposed() {
		t.Fatal("a pre-cancelled operation must not write or invalidate")
	}
}

func TestNativeClientRefusesOverlappingOperations(t *testing.T) {
	f := newNC(t, ncOptions{})
	first := f.request(context.Background(), "getState", map[string]any{}, "")
	id := f.id()
	_, err := f.client.Request(context.Background(), "click", map[string]any{}, "")
	expectCode(t, err, "NATIVE_BUSY")
	if len(f.requests()) != 1 {
		t.Fatal("the overlapping request must not be written")
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"snapshotId": "one"}})
	expectResult(t, ncAwait(t, first), `{"snapshotId":"one"}`)
}

func TestNativeClientCompletedReplyBeforeCancellation(t *testing.T) {
	f := newNC(t, ncOptions{})
	signal, cancel := context.WithCancel(context.Background())
	pending := f.request(signal, "click", map[string]any{}, "")
	f.reply(map[string]any{"id": f.id(), "result": map[string]any{"dispatched": true}})
	eventually(t, "reply delivery", f.activeSettled)
	cancel()
	expectResult(t, ncAwait(t, pending), `{"dispatched":true}`)
	if len(f.cancellations()) != 0 || f.client.Disposed() {
		t.Fatal("a completed reply must not be cancelled")
	}
}

func TestNativeClientSuccessfulReplyAcknowledgesCancellation(t *testing.T) {
	f := newNC(t, ncOptions{graceMs: 5000})
	signal, cancel := context.WithCancel(context.Background())
	pending := f.request(signal, "screenshot", map[string]any{}, "")
	id := f.id()
	cancel()
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	f.reply(map[string]any{"id": id, "result": map[string]any{"data": "late-image"}})
	expectCode(t, ncAwait(t, pending).err, "NATIVE_CANCELLED")
	if closes, _ := f.counts(); closes != 0 || f.client.Disposed() {
		t.Fatal("the acknowledged connection must survive")
	}
}

func TestNativeClientDeadlineWithoutClosingAcknowledgedConnection(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 25, graceMs: 5000})
	pending := f.request(context.Background(), "getState", map[string]any{}, "")
	id := f.id()
	eventually(t, "cancel frame", func() bool { return reflect.DeepEqual(f.cancellations(), []string{id}) })
	if f.client.Disposed() {
		t.Fatal("deadline must not dispose before the grace period")
	}
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Request cancelled"}})
	expectCode(t, ncAwait(t, pending).err, "NATIVE_TIMEOUT")
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("unexpected close")
	}
}

func TestNativeClientClosesAfterCancellationGrace(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 25, graceMs: 150})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "")
	f.reply(map[string]any{"type": "diagnostic", "requestId": f.id(), "stage": "capture-image.begin", "elapsedMs": 1})
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("closed before the grace expired")
	}
	waitClosed(t, "connection close", f.closedCh)
	f.finish()
	failure := ncAwait(t, pending).err
	expectCode(t, failure, "NATIVE_CLEANUP")
	native, _ := AsNativeError(failure)
	cause, ok := AsNativeError(native.Cause)
	if !ok || cause.Code != "NATIVE_TIMEOUT" {
		t.Fatalf("cause = %v", native.Cause)
	}
	if !strings.Contains(native.Message, "capture-image.begin") || strings.Contains(cause.Message, "Screenshot diagnostics") {
		t.Fatalf("messages: %q / %q", native.Message, cause.Message)
	}
	if !f.client.Disposed() {
		t.Fatal("expected disposal")
	}
}

func TestNativeClientSendsCancellationOnce(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 25, graceMs: 5000})
	signal, cancel := context.WithCancel(context.Background())
	pending := f.request(signal, "screenshot", map[string]any{}, "")
	id := f.id()
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	cancel()
	time.Sleep(10 * time.Millisecond)
	if got := f.cancellations(); !reflect.DeepEqual(got, []string{id}) {
		t.Fatalf("cancellations = %v", got)
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{"data": "late-image"}})
	expectCode(t, ncAwait(t, pending).err, "NATIVE_TIMEOUT")
	if f.client.Disposed() {
		t.Fatal("the acknowledged connection must survive")
	}
}

func TestNativeClientCancellationWriteFailureCloses(t *testing.T) {
	// DSH distinguishes a throwing write from a failing write callback; a Go
	// io.Writer reports both as the returned error.
	for _, kind := range []string{"throw", "callback"} {
		t.Run(kind, func(t *testing.T) {
			failure := errors.New("cancel write failed")
			options := ncOptions{}
			if kind == "callback" {
				options.cancelWriteError = failure
			}
			f := newNC(t, options)
			signal, cancel := context.WithCancel(context.Background())
			pending := f.request(signal, "screenshot", map[string]any{}, "")
			f.id()
			if kind == "throw" {
				f.mu.Lock()
				f.writeErr = failure
				f.mu.Unlock()
			}
			cancel()
			waitClosed(t, "connection close", f.closedCh)
			f.finish()
			err := ncAwait(t, pending).err
			expectCode(t, err, "NATIVE_IO")
			if native, _ := AsNativeError(err); native.Cause != failure {
				t.Fatalf("cause = %v", native.Cause)
			}
		})
	}
}

func TestNativeClientContainsTransportEndsWhilePending(t *testing.T) {
	// stdout `end` and `close` are both io.EOF on a Go reader.
	for _, kind := range []string{"stdout-error", "stdout-end", "connection-exit", "connection-rejection"} {
		t.Run(kind, func(t *testing.T) {
			f := newNC(t, ncOptions{})
			pending := f.request(context.Background(), "getState", map[string]any{}, "")
			f.id()
			code := map[string]string{"stdout-error": "NATIVE_IO", "stdout-end": "NATIVE_EOF", "connection-exit": "NATIVE_EXITED", "connection-rejection": "NATIVE_EXITED"}[kind]
			switch kind {
			case "stdout-error":
				_ = f.pw.CloseWithError(errors.New("read failed"))
			case "stdout-end":
				_ = f.pw.Close()
			case "connection-exit":
				f.resolveDone(nil)
			default:
				f.resolveDone(errors.New("connection failed"))
			}
			eventually(t, "invalidation", f.client.Disposed)
			f.resolveGone(nil)
			f.resolveDone(nil)
			expectCode(t, ncAwait(t, pending).err, code)
			if closes, _ := f.counts(); closes != 1 {
				t.Fatalf("close called %d times", closes)
			}
		})
	}
}

func TestNativeClientWriteFailureInvalidates(t *testing.T) {
	for _, kind := range []string{"throw", "callback"} {
		t.Run(kind, func(t *testing.T) {
			failure := errors.New("pipe failed")
			options := ncOptions{}
			if kind == "callback" {
				options.writeError = failure
			}
			f := newNC(t, options)
			if kind == "throw" {
				f.writeErr = failure
			}
			pending := f.request(context.Background(), "click", map[string]any{}, "")
			waitClosed(t, "connection close", f.closedCh)
			f.finish()
			err := ncAwait(t, pending).err
			expectCode(t, err, "NATIVE_IO")
			if native, _ := AsNativeError(err); native.Cause != failure {
				t.Fatalf("cause = %v", native.Cause)
			}
			if closes, _ := f.counts(); closes != 1 || !f.client.Disposed() {
				t.Fatal("expected one close and disposal")
			}
		})
	}
}

func TestNativeClientPreservesStartupDiagnostic(t *testing.T) {
	for _, kind := range []string{"throw", "callback", "stdout", "done"} {
		t.Run(kind, func(t *testing.T) {
			failure := NewNativeError("NATIVE_STARTUP", "Windows refused the helper; check application-control policy", nil)
			options := ncOptions{}
			if kind == "callback" {
				options.writeError = failure
			}
			f := newNC(t, options)
			if kind == "throw" {
				f.writeErr = failure
			}
			pending := f.request(context.Background(), "getCapabilities", map[string]any{}, "")
			f.id()
			if kind == "stdout" {
				_ = f.pw.CloseWithError(failure)
			}
			if kind == "done" {
				f.resolveDone(failure)
			}
			waitClosed(t, "connection close", f.closedCh)
			f.finish()
			if err := ncAwait(t, pending).err; err != failure {
				t.Fatalf("error = %v", err)
			}
			if !f.client.Disposed() {
				t.Fatal("expected disposal")
			}
		})
	}
}

func TestNativeClientUnsolicitedReplyAndSharedDisposal(t *testing.T) {
	f := newNC(t, ncOptions{})
	f.reply(map[string]any{"id": "unsolicited", "result": []any{}})
	eventually(t, "invalidation", f.client.Disposed)
	first := ncGoErr(f.client.Dispose)
	second := ncGoErr(f.client.Dispose)
	waitClosed(t, "transport close wait", f.waitingCh)
	time.Sleep(10 * time.Millisecond)
	if _, waits := f.counts(); waits != 1 {
		t.Fatalf("waitForClose called %d times", waits)
	}
	f.finish()
	if err := ncAwaitErr(t, first); err != nil {
		t.Fatal(err)
	}
	if err := ncAwaitErr(t, second); err != nil {
		t.Fatal(err)
	}
	_ = f.pw.CloseWithError(errors.New("late read error"))
	if closes, _ := f.counts(); closes != 1 {
		t.Fatalf("close called %d times", closes)
	}
}

func TestNativeClientDisposalRejectsPendingWhenCloseFails(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "getState", map[string]any{}, "")
	f.id()
	failure := errors.New("cannot close connection")
	disposing := ncGoErr(f.client.Dispose)
	f.resolveGone(failure)
	if err := ncAwaitErr(t, disposing); err != failure {
		t.Fatalf("disposal error = %v", err)
	}
	aggregate := expectAggregate(t, ncAwait(t, pending).err, nil, failure)
	expectCode(t, aggregate.Errors[0], "NATIVE_DISPOSED")
	if stdout, stdin := f.streamsClosed(); !stdout || !stdin {
		t.Fatal("streams must be released")
	}
}

func TestNativeClientNativeErrorShape(t *testing.T) {
	err := NewNativeError("PERMISSION_DENIED", "Enable Accessibility", nil)
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) {
		t.Fatal("NativeError must be a HarnessError")
	}
	if err.ErrorName() != "NativeError" || err.Code != "PERMISSION_DENIED" || err.Error() != "PERMISSION_DENIED: Enable Accessibility" {
		t.Fatalf("error = %#v", err)
	}
}

func TestNativeClientShorterScreenshotDeadline(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 300, screenshotTimeoutMs: 25, graceMs: 5000})
	ordinary := f.request(context.Background(), "getState", map[string]any{}, "")
	id := f.id()
	time.Sleep(50 * time.Millisecond)
	if f.client.Disposed() || len(f.cancellations()) != 0 {
		t.Fatal("ordinary operations keep the configured deadline")
	}
	f.reply(map[string]any{"id": id, "result": map[string]any{}})
	if result := ncAwait(t, ordinary); result.err != nil {
		t.Fatal(result.err)
	}
	screenshot := f.request(context.Background(), "screenshot", map[string]any{}, "")
	id = f.waitRequests(2)
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	f.reply(map[string]any{"id": id, "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Capture stopped"}})
	err := ncAwait(t, screenshot).err
	expectCode(t, err, "NATIVE_TIMEOUT")
	if err.Error() != "NATIVE_TIMEOUT: Operation exceeded 25ms" {
		t.Fatalf("message = %q", err.Error())
	}
	if f.client.Disposed() {
		t.Fatal("acknowledged timeout keeps the connection")
	}
	next := f.request(context.Background(), "getState", map[string]any{"appHandle": "retained-app"}, "")
	f.reply(map[string]any{"id": f.waitRequests(3), "result": map[string]any{"snapshotId": "after-timeout"}})
	expectResult(t, ncAwait(t, next), `{"snapshotId":"after-timeout"}`)
	if closes, _ := f.counts(); closes != 0 {
		t.Fatal("unexpected close")
	}
}

func TestNativeClientRetainsScreenshotPhaseAfterTimeout(t *testing.T) {
	f := newNC(t, ncOptions{timeoutMs: 100, graceMs: 5000})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "capture-timeout")
	f.id()
	f.reply(map[string]any{"type": "diagnostic", "requestId": "capture-timeout", "stage": "capture-image.begin", "elapsedMs": 2})
	eventually(t, "cancel frame", func() bool { return len(f.cancellations()) == 1 })
	f.reply(map[string]any{"id": "capture-timeout", "error": map[string]any{"code": "NATIVE_CANCELLED", "message": "Capture stopped"}})
	err := ncAwait(t, pending).err
	expectCode(t, err, "NATIVE_TIMEOUT")
	if !strings.Contains(err.Error(), `"stage":"capture-image.begin"`) {
		t.Fatalf("message = %q", err.Error())
	}
	if f.client.Disposed() || !strings.Contains(f.diagnosticText(), "host.settled") {
		t.Fatal("expected a surviving connection and host.settled")
	}
}

func TestNativeClientDiagnosticAndResultFramesInOneChunk(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "current")
	f.id()
	f.write([]byte(`{"type":"diagnostic","requestId":"previous","stage":"old.begin","elapsedMs":1}` + "\n" +
		`{"type":"diagnostic","requestId":"current","stage":"ax-geometry.begin","elapsedMs":3,"title":"private"}` + "\n" +
		`{"id":"current","error":{"code":"WINDOW_CHANGED","message":"Window changed"}}` + "\n"))
	err := ncAwait(t, pending).err
	expectCode(t, err, "WINDOW_CHANGED")
	want := "WINDOW_CHANGED: Window changed\nScreenshot diagnostics:\n" +
		`[cua-screenshot] {"requestId":"current","stage":"ax-geometry.begin","elapsedMs":3}`
	if err.Error() != want {
		t.Fatalf("message = %q", err.Error())
	}
	if f.client.Disposed() {
		t.Fatal("a refusal keeps the connection")
	}
}

func TestNativeClientRejectsMalformedDiagnostic(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "")
	f.reply(map[string]any{"type": "diagnostic", "requestId": f.id(), "stage": "capture-image.begin", "elapsedMs": "invalid"})
	eventually(t, "invalidation", f.client.Disposed)
	f.finish()
	expectCode(t, ncAwait(t, pending).err, "NATIVE_PROTOCOL")
	if closes, _ := f.counts(); closes != 1 {
		t.Fatalf("close called %d times", closes)
	}
}

func TestNativeClientBoundsRetainedDiagnostics(t *testing.T) {
	f := newNC(t, ncOptions{})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "capture")
	f.id()
	for index := 0; index < 200; index++ {
		f.reply(map[string]any{"type": "diagnostic", "requestId": "capture", "stage": "phase-" + jsNumber(float64(index)), "elapsedMs": index})
	}
	f.reply(map[string]any{"id": "capture", "result": map[string]any{"data": "image"}})
	expectResult(t, ncAwait(t, pending), `{"data":"image"}`)
	f.mu.Lock()
	var retained string
	for _, message := range f.diagnostics {
		if strings.Contains(message, "discarded") {
			retained = message
			break
		}
	}
	f.mu.Unlock()
	if !strings.Contains(retained, "Earlier screenshot diagnostic records were discarded") ||
		strings.Contains(retained, `"stage":"phase-0"`) || !strings.Contains(retained, `"stage":"phase-199"`) {
		t.Fatalf("retained = %q", retained)
	}
	if size := len(strings.Join(strings.Split(retained, "\n")[1:], "")); size > 8192 {
		t.Fatalf("retained %d bytes", size)
	}
	if !strings.Contains(f.diagnosticText(), "host.reply") {
		t.Fatal("missing host.reply")
	}
}

func TestNativeClientDiagnosticSinkCannotReplaceResult(t *testing.T) {
	f := newNC(t, ncOptions{reportDiagnostic: func(string) { panic("log sink failed") }})
	pending := f.request(context.Background(), "screenshot", map[string]any{}, "")
	f.reply(map[string]any{"id": f.id(), "result": map[string]any{"data": "image"}})
	expectResult(t, ncAwait(t, pending), `{"data":"image"}`)
}
