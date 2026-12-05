// Port of DSH packages/experimental/browser-use-stagehand-native/tests/worker-client.spec.ts:
// the client pins explicit configuration, initialization, drainage, and
// termination. The Worker itself is DSH's fixture; here the peer is a fake that
// answers frames the way the in-process worker does.

package browserusestagehandnative

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePeer is one attachment worker stand-in with a scripted behavior.
type fakePeer struct {
	mu       sync.Mutex
	frames   []map[string]any
	behavior func(p *fakePeer, method string, args any, reply *Port) bool
	exit     chan struct{}
	exited   bool
	code     int
	failure  error
	// terminateErr rejects termination, as a failed Worker shutdown does.
	terminateErr error
	terminated   int
	warns        []string
}

// newFakePeer builds one peer with behavior.
func newFakePeer(behavior func(p *fakePeer, method string, args any, reply *Port) bool) *fakePeer {
	return &fakePeer{behavior: behavior, exit: make(chan struct{})}
}

// Send answers one request frame.
func (p *fakePeer) Send(frame any) error {
	request, ok := frame.(map[string]any)
	if !ok {
		return errors.New("the frame is not a request")
	}
	p.mu.Lock()
	terminated := p.exited
	if ok2 := !terminated; ok2 {
		p.frames = append(p.frames, request)
	}
	behavior := p.behavior
	p.mu.Unlock()
	if terminated {
		return errors.New("the Stagehand Worker exited")
	}
	method, _ := request["method"].(string)
	reply, _ := request["reply"].(*Port)
	args := request["args"]
	if behavior == nil {
		reply.Send(map[string]any{"ok": true, "value": nil})
		reply.Close()
		return nil
	}
	if answered := behavior(p, method, args, reply); !answered {
		return nil
	}
	reply.Close()
	return nil
}

// Terminate stops the peer.
func (p *fakePeer) Terminate() (int, error) {
	p.mu.Lock()
	if p.terminateErr != nil {
		err := p.terminateErr
		p.mu.Unlock()
		return 0, err
	}
	p.terminated++
	if !p.exited {
		p.exited = true
		p.code = 0
		close(p.exit)
	}
	code := p.code
	p.mu.Unlock()
	return code, nil
}

// Exit closes when the peer terminated.
func (p *fakePeer) Exit() <-chan struct{} { return p.exit }

// ExitCode is the exit code.
func (p *fakePeer) ExitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code
}

// ExitError is the uncaught failure.
func (p *fakePeer) ExitError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

// crash terminates the peer with an exit code and no cleanup.
func (p *fakePeer) crash(code int, failure error) {
	p.mu.Lock()
	if p.exited {
		p.mu.Unlock()
		return
	}
	p.exited = true
	p.code = code
	p.failure = failure
	close(p.exit)
	p.mu.Unlock()
}

// methods lists the received methods.
func (p *fakePeer) methods() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	methods := make([]string, 0, len(p.frames))
	for _, frame := range p.frames {
		method, _ := frame["method"].(string)
		methods = append(methods, method)
	}
	return methods
}

// install replaces the worker factory for one test.
func (p *fakePeer) install(t *testing.T) *fakePeer {
	t.Helper()
	previous := workerFactory
	workerFactory = func(data WorkerData, _ llmLookup) (WorkerPeer, error) { return p, nil }
	t.Cleanup(func() { workerFactory = previous })
	return p
}

// readyPeer answers every control frame successfully.
func readyPeer() *fakePeer {
	return newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		reply.Send(map[string]any{"ok": true, "value": "tabs-listed"})
		return true
	})
}

// fixtureWorkerConfig is one attach configuration.
func fixtureWorkerConfig(graceMs float64) NativeBrowserConfig {
	return NativeBrowserConfig{
		Model:              StagehandModelConfig{ModelName: "stagehand/fixture", APIKey: "fixture-model-key"},
		Mode:               ModeAttach,
		CDPEndpoint:        "http://fixture",
		Headless:           true,
		OperationTimeoutMs: 30000,
		ShutdownGraceMs:    graceMs,
	}
}

// TestTheWorkerIsAwaitedDrainedAndTerminated covers DSH's happy path.
func TestTheWorkerIsAwaitedDrainedAndTerminated(t *testing.T) {
	peer := readyPeer().install(t)
	warns := []string{}
	runtime, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(1000), func(message string) {
		warns = append(warns, message)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	value, err := runtime.Execute(context.Background(), MethodTabs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if value != "tabs-listed" {
		t.Fatalf("value = %v", value)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings = %v", warns)
	}
	if _, err := runtime.Execute(context.Background(), MethodTabs, nil); err == nil ||
		!strings.Contains(err.Error(), WorkerClosedMessage) {
		t.Fatalf("error = %v", err)
	}
	methods := peer.methods()
	if len(methods) < 3 || methods[0] != "ready" || methods[1] != "tabs" || methods[2] != "close" {
		t.Fatalf("methods = %v", methods)
	}
}

// TestInitializationFailureIsPreservedAndTheWorkerTerminates covers DSH's
// failed start.
func TestInitializationFailureIsPreservedAndTheWorkerTerminates(t *testing.T) {
	peer := newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		reply.Send(map[string]any{"ok": false, "error": "Extension initialization failed"})
		return true
	}).install(t)
	_, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(1000), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Extension initialization failed") {
		t.Fatalf("error = %v", err)
	}
	select {
	case <-peer.exit:
	default:
		t.Fatal("the failed worker was not terminated")
	}
}

// TestCancellationDuringInitializationTerminatesTheWorker covers DSH's
// overlapping acquisition cancellation.
func TestCancellationDuringInitializationTerminatesTheWorker(t *testing.T) {
	peer := newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		return false // the ready frame never settles
	}).install(t)
	controller, cancel := context.WithCancelCause(context.Background())
	results := make(chan error, 1)
	go func() {
		_, err := OpenBrowserWorker(controller, fixtureWorkerConfig(1000), nil, nil)
		results <- err
	}()
	waitFor(t, func() bool { return len(peer.methods()) == 1 })
	cancel(errors.New("Acquisition canceled"))
	select {
	case err := <-results:
		if err == nil || err.Error() != "Acquisition canceled" {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the canceled acquisition did not return")
	}
	select {
	case <-peer.exit:
	default:
		t.Fatal("the canceled worker was not terminated")
	}
}

// TestACrashedWorkerFailsActiveAndLaterOperations covers DSH's exit
// classification.
func TestACrashedWorkerFailsActiveAndLaterOperations(t *testing.T) {
	newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		if method == "tabs" {
			p.crash(23, nil)
			return false
		}
		reply.Send(map[string]any{"ok": true, "value": nil})
		return true
	}).install(t)
	runtime, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(50), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Execute(context.Background(), MethodTabs, nil)
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeWorkerFailed ||
		!strings.Contains(stagehand.Message, "Worker exited (23)") {
		t.Fatalf("error = %v", err)
	}
	_, err = runtime.Execute(context.Background(), MethodTabs, nil)
	if !errors.As(err, &stagehand) || !strings.Contains(stagehand.Message, "Worker exited (23)") {
		t.Fatalf("second error = %v", err)
	}
	err = runtime.Close()
	var drain *StagehandDrainError
	if !errors.As(err, &drain) || drain.Code != CodeCleanupFailed || !strings.Contains(err.Error(), "Worker exited (23)") {
		t.Fatalf("close error = %v", err)
	}
}

// TestUndrainedCleanupIsADrainFailure covers DSH's shutdown grace.
func TestUndrainedCleanupIsADrainFailure(t *testing.T) {
	peer := newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		if method == "close" {
			return false // the close frame never settles
		}
		reply.Send(map[string]any{"ok": true, "value": nil})
		return true
	}).install(t)
	warns := []string{}
	runtime, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(20), func(message string) {
		warns = append(warns, message)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = runtime.Close()
	var drain *StagehandDrainError
	if !errors.As(err, &drain) || drain.Code != CodeCleanupFailed {
		t.Fatalf("close error = %v", err)
	}
	if !strings.Contains(err.Error(), CleanupTimedOutMessage) {
		t.Fatalf("close message = %q", err.Error())
	}
	if len(warns) != 1 || !strings.Contains(warns[0], strings.TrimSuffix(CleanupWarningPrefix, ": ")) {
		t.Fatalf("warnings = %v", warns)
	}
	if _, err := runtime.Execute(context.Background(), MethodTabs, nil); err == nil ||
		!strings.Contains(err.Error(), WorkerClosedMessage) {
		t.Fatalf("error = %v", err)
	}
	select {
	case <-peer.exit:
	default:
		t.Fatal("the undrained worker was not terminated")
	}
	if err := runtime.Close(); err == nil {
		t.Fatal("a repeated close reported success")
	}
}

// TestATerminationFailureReplacesTheDrainFailure covers DSH's cleanup ordering.
func TestATerminationFailureReplacesTheDrainFailure(t *testing.T) {
	peer := newFakePeer(func(p *fakePeer, method string, args any, reply *Port) bool {
		reply.Send(map[string]any{"ok": true, "value": nil})
		return true
	})
	peer.terminateErr = errors.New("Worker shutdown refused")
	peer.install(t)
	runtime, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(1000), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(); err == nil || !strings.Contains(err.Error(), "Worker shutdown refused") {
		t.Fatalf("close error = %v", err)
	}
}

// TestAnUncaughtWorkerFailureAbortsTheLifetime covers DSH's `error` event.
func TestAnUncaughtWorkerFailureAbortsTheLifetime(t *testing.T) {
	peer := readyPeer().install(t)
	runtime, err := OpenBrowserWorker(context.Background(), fixtureWorkerConfig(1000), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	peer.crash(1, errors.New("Fixture worker crashed"))
	waitFor(t, func() bool {
		_, err := runtime.Execute(context.Background(), MethodTabs, nil)
		return err != nil
	})
	_, err = runtime.Execute(context.Background(), MethodTabs, nil)
	var stagehand *StagehandError
	if !errors.As(err, &stagehand) || stagehand.Code != CodeWorkerFailed {
		t.Fatalf("error = %v", err)
	}
	// DSH's spec matches any message here (`workerFailed(/./u)`): the lifetime
	// abort races the transport failure, so the reported text is either the
	// exit reason ("Fixture worker crashed") or the transport failure that raced
	// it ("Stagehand Worker reply channel closed"). Only the code is pinned.
	if stagehand.Message == "" {
		t.Fatalf("message = %q", stagehand.Message)
	}
}

// TestTheWorkerConfigurationIsValidatedAtTheBoundary covers DSH's
// `workerData` parse.
func TestTheWorkerConfigurationIsValidatedAtTheBoundary(t *testing.T) {
	valid := map[string]any{
		"model":              map[string]any{"modelName": "stagehand/fixture", "apiKey": "k"},
		"mode":               ModeAttach,
		"cdpEndpoint":        "http://fixture",
		"headless":           true,
		"operationTimeoutMs": 30000,
		"shutdownGraceMs":    5000,
	}
	data, err := ParseWorkerData(valid)
	if err != nil {
		t.Fatal(err)
	}
	if data.Mode != ModeAttach || data.CDPEndpoint != "http://fixture" || data.ShutdownGraceMs != 5000 {
		t.Fatalf("data = %+v", data)
	}
	for name, broken := range map[string]func(map[string]any){
		"unknown mode":     func(value map[string]any) { value["mode"] = "connect" },
		"zero timeout":     func(value map[string]any) { value["operationTimeoutMs"] = 0 },
		"fractional grace": func(value map[string]any) { value["shutdownGraceMs"] = 1.5 },
		"missing headless": func(value map[string]any) { delete(value, "headless") },
		"missing model":    func(value map[string]any) { delete(value, "model") },
	} {
		copied := map[string]any{}
		for key, item := range valid {
			copied[key] = item
		}
		broken(copied)
		if _, err := ParseWorkerData(copied); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}
