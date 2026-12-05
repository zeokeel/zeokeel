// Port of DSH packages/experimental/browser-use-stagehand-native/src/worker.ts:
// an isolated browser runtime that configures native inference.
//
// Replacement (PARITY.md `## 偏差`): DSH starts a `node:worker_threads` Worker
// with its own heap and no ambient environment. Go has no second JS runtime, so
// the "worker" is an in-process driver instance with the same ownership
// semantics: one instance per live Session, a validated configuration that
// never inherits ambient state, its own CDP connection, `ready`/`close`
// control frames, and termination that fails later calls. The JSON-RPC frame
// shapes are preserved by worker_rpc.go; only the structured-clone boundary is
// gone.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// WorkerData is the attachment worker's validated configuration (DSH
// worker.ts's zod objects over `workerData`).
type WorkerData struct {
	// Model is the explicit model configuration.
	Model StagehandModelConfig
	// Mode is "launch" or "attach".
	Mode string
	// CDPEndpoint is the resolved endpoint the worker connects to.
	CDPEndpoint string
	// ExecutablePath is the executable an owned browser would use (launch).
	ExecutablePath string
	// Headless hides an owned browser's window.
	Headless bool
	// OperationTimeoutMs bounds one browser operation.
	OperationTimeoutMs float64
	// ShutdownGraceMs is the SDK cleanup grace.
	ShutdownGraceMs float64
}

// NativeConfig projects the worker configuration for the native runtime.
func (d WorkerData) NativeConfig() NativeBrowserConfig {
	return NativeBrowserConfig{
		Model:              d.Model,
		Mode:               d.Mode,
		CDPEndpoint:        d.CDPEndpoint,
		ExecutablePath:     d.ExecutablePath,
		Headless:           d.Headless,
		OperationTimeoutMs: d.OperationTimeoutMs,
		ShutdownGraceMs:    d.ShutdownGraceMs,
	}
}

// ParseWorkerData validates one untrusted worker configuration (DSH worker.ts
// `z.object({...}).parse(workerData)`).
func ParseWorkerData(raw any) (WorkerData, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return WorkerData{}, errors.New("Stagehand Worker configuration must be an object")
	}
	model, err := ParseStagehandModel(object["model"])
	if err != nil {
		return WorkerData{}, err
	}
	data := WorkerData{Model: model}
	mode, present := object["mode"]
	text, isString := mode.(string)
	if !present || !isString || (text != ModeLaunch && text != ModeAttach) {
		return WorkerData{}, errors.New(`"mode" must be "launch" or "attach"`)
	}
	data.Mode = text
	if endpoint, present := object["cdpEndpoint"]; present {
		text, isString := endpoint.(string)
		if !isString {
			return WorkerData{}, errors.New(`"cdpEndpoint" must be a string`)
		}
		data.CDPEndpoint = text
	}
	if executable, present := object["executablePath"]; present {
		text, isString := executable.(string)
		if !isString {
			return WorkerData{}, errors.New(`"executablePath" must be a string`)
		}
		data.ExecutablePath = text
	}
	headless, present := object["headless"]
	flag, isBoolean := headless.(bool)
	if !present || !isBoolean {
		return WorkerData{}, errors.New(`"headless" must be a boolean`)
	}
	data.Headless = flag
	operationTimeout, err := positiveInteger(object, "operationTimeoutMs")
	if err != nil {
		return WorkerData{}, err
	}
	data.OperationTimeoutMs = operationTimeout
	shutdownGrace, err := positiveInteger(object, "shutdownGraceMs")
	if err != nil {
		return WorkerData{}, err
	}
	data.ShutdownGraceMs = shutdownGrace
	return data, nil
}

// positiveInteger reads one `z.number().int().positive()` member.
func positiveInteger(object map[string]any, name string) (float64, error) {
	raw, present := object[name]
	number, isNumber := numberOf(raw)
	if !present || !isNumber {
		return 0, fmt.Errorf("%q must be a number", name)
	}
	if number != float64(int64(number)) {
		return 0, fmt.Errorf("%q must be an integer", name)
	}
	if number <= 0 {
		return 0, fmt.Errorf("%q must be positive", name)
	}
	return number, nil
}

// numberOf reads one Go numeric value as a JSON number.
func numberOf(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	}
	return 0, false
}

// ModeLaunch launches a fresh browser for each live Session.
const ModeLaunch = "launch"

// ModeAttach attaches to an explicitly configured existing browser.
const ModeAttach = "attach"

// ProtocolFailurePrefix is DSH's worker stderr diagnostic for a broken frame.
const ProtocolFailurePrefix = "Stagehand Worker protocol failed:"

// WorkerProcess is the in-process attachment worker (DSH src/worker.ts).
type WorkerProcess struct {
	data    WorkerData
	lookup  llmLookup
	inbox   chan any
	exit    chan struct{}
	opening *promise[NativeBrowserRuntime]

	mu          sync.Mutex
	diagnostics strings.Builder
	terminated  bool
	exitCode    int
	exitErr     error
}

// StartWorker starts one attachment worker and its browser initialization.
func StartWorker(data WorkerData, lookup llmLookup) (*WorkerProcess, error) {
	worker := &WorkerProcess{
		data:    data,
		lookup:  lookup,
		inbox:   make(chan any, 8),
		exit:    make(chan struct{}),
		opening: newPromise[NativeBrowserRuntime](),
	}
	go worker.openRuntime()
	go worker.serve()
	return worker, nil
}

// openRuntime initializes the native runtime. An initialization failure stays
// observable through the host's `ready` request (DSH `void opening.catch(...)`).
func (w *WorkerProcess) openRuntime() {
	runtime, err := OpenNativeBrowser(context.Background(), w.data.NativeConfig(), w.lookup)
	if err != nil {
		w.opening.reject(err)
		return
	}
	w.opening.resolve(runtime)
}

// serve answers frames until the worker is terminated (DSH
// `port.on('message', ...)`).
func (w *WorkerProcess) serve() {
	for {
		select {
		case <-w.exit:
			return
		case raw := <-w.inbox:
			if err := Answer(raw, w.execute); err != nil {
				w.fail(fmt.Sprintf("%s %s", ProtocolFailurePrefix, err.Error()))
				return
			}
		}
	}
}

// execute dispatches one validated frame (DSH worker's `answer` callback).
func (w *WorkerProcess) execute(method string, args any) (any, error) {
	runtime, err := w.opening.await()
	if err != nil {
		return nil, err
	}
	switch method {
	case "ready":
		return nil, nil
	case "close":
		return nil, runtime.Close(context.Background())
	}
	parsed, err := parseBrowserMethod(method)
	if err != nil {
		return nil, err
	}
	return runtime.Execute(context.Background(), parsed, encodeArguments(args))
}

// encodeArguments renders one transported argument value as JSON.
func encodeArguments(args any) json.RawMessage {
	if args == nil {
		return nil
	}
	if raw, ok := args.(json.RawMessage); ok {
		return raw
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	return encoded
}

// parseBrowserMethod narrows one transported method name (DSH
// `methodSchema.parse`).
func parseBrowserMethod(method string) (BrowserMethod, error) {
	for _, candidate := range BrowserMethods {
		if string(candidate) == method {
			return candidate, nil
		}
	}
	return "", NewStagehandError(
		fmt.Sprintf("Invalid option: expected one of %s, received %q", methodOptions(), method), CodeOperationFailed, nil)
}

// fail records one protocol diagnostic and terminates with exit code 1 (DSH
// `console.error(...); process.exit(1)`).
func (w *WorkerProcess) fail(diagnostic string) {
	w.mu.Lock()
	if w.terminated {
		w.mu.Unlock()
		return
	}
	w.terminated = true
	w.exitCode = 1
	w.diagnostics.WriteString(diagnostic)
	w.mu.Unlock()
	close(w.exit)
}

// Diagnostics is the worker's recorded protocol diagnostic (DSH's stderr).
func (w *WorkerProcess) Diagnostics() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.diagnostics.String()
}

// Send posts one frame to the worker (DSH `worker.postMessage`).
func (w *WorkerProcess) Send(frame any) error {
	select {
	case <-w.exit:
		return errors.New("the Stagehand Worker exited")
	default:
	}
	select {
	case w.inbox <- frame:
		return nil
	case <-w.exit:
		return errors.New("the Stagehand Worker exited")
	}
}

// Terminate stops the worker and releases its browser connection (DSH
// `worker.terminate()`).
func (w *WorkerProcess) Terminate() (int, error) {
	w.mu.Lock()
	if w.terminated {
		code := w.exitCode
		w.mu.Unlock()
		return code, nil
	}
	w.terminated = true
	w.exitCode = 0
	w.mu.Unlock()
	close(w.exit)
	if w.opening.settled() {
		if runtime, err := w.opening.result(); err == nil && runtime != nil {
			_ = runtime.Close(context.Background())
		}
	}
	return 0, nil
}

// Exit closes when the worker terminated (DSH's `exit` event).
func (w *WorkerProcess) Exit() <-chan struct{} { return w.exit }

// ExitCode is the worker's exit code once Exit closed.
func (w *WorkerProcess) ExitCode() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.exitCode
}

// ExitError is the worker's uncaught failure, when it had one (DSH's `error`
// event; an in-process worker never produces one).
func (w *WorkerProcess) ExitError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.exitErr
}
