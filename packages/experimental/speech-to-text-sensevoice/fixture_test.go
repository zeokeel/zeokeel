// Shared test fixtures: the protocol worker of DSH
// tests/worker.fixture.mjs (this test binary re-executed), a spying
// subprocess service, and the runtime mocks of DSH
// `vi.mock('../src/runtime.ts')`.

package speechtotextsensevoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

const (
	fixtureWorkerCommand = "sensevoice-fixture-worker"
	exitWorkerCommand    = "sensevoice-exit-worker"
	gatedWorkerCommand   = "sensevoice-gated-worker"
)

// TestMain lets this binary act as the worker process and as the Linux scope
// bootstrap, and uses deterministic process-group containment.
func TestMain(m *testing.M) {
	if code, handled := subprocesslocal.ScopeBootstrapHiddenCommand(os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case fixtureWorkerCommand:
			runFixtureWorker(os.Args[len(os.Args)-1])
		case gatedWorkerCommand:
			if response, err := http.Get(os.Args[2]); err == nil {
				_ = response.Body.Close()
			}
			runFixtureWorker(os.Args[len(os.Args)-1])
		case exitWorkerCommand:
			fmt.Fprintln(os.Stderr, "Cannot find worker")
			os.Exit(1)
		}
	}
	_ = os.Unsetenv("XDG_RUNTIME_DIR")
	os.Exit(m.Run())
}

// runFixtureWorker is the protocol fixture replacing the native recognizer,
// with real process and HTTP lifetimes.
func runFixtureWorker(launchJSON string) {
	var launch struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(launchJSON), &launch); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	token := os.Getenv("DSH_SPEECH_TOKEN")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		language := r.URL.Query().Get("language")
		if file, err := os.OpenFile(filepath.Join(launch.Model, "requests"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = file.WriteString(language + "\n")
			_ = file.Close()
		}
		_, _ = r.Body.Read(make([]byte, 1<<16))
		switch language {
		case "hold":
			<-r.Context().Done()
			select {}
		case "crash":
			os.Exit(1)
		case "invalid-input":
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid input","code":"invalid-input"}`))
		case "error":
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"provider failed"}`))
		default:
			w.Header().Set("content-type", "application/json")
			data, _ := json.Marshal(map[string]any{"text": language, "audioSeconds": 1, "inferenceSeconds": 0.1})
			_, _ = w.Write(data)
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stdout, "{\"port\":%d}\n", listener.Addr().(*net.TCPAddr).Port)
	_ = http.Serve(listener, handler)
	os.Exit(0)
}

func testBinary(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func fixtureWorker(t *testing.T) []string { return []string{testBinary(t), fixtureWorkerCommand} }

// spyHandle lets a test fail the next WaitForExit.
type spyHandle struct {
	subprocess.Handle
	mu       sync.Mutex
	waitFail []error
	waits    []bool
}

func (h *spyHandle) WaitForExit(ctx context.Context) (bool, error) {
	h.mu.Lock()
	if len(h.waitFail) > 0 {
		err := h.waitFail[0]
		h.waitFail = h.waitFail[1:]
		h.mu.Unlock()
		return false, err
	}
	h.mu.Unlock()
	exited, err := h.Handle.WaitForExit(ctx)
	h.mu.Lock()
	h.waits = append(h.waits, exited)
	h.mu.Unlock()
	return exited, err
}

func (h *spyHandle) failNextWait(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waitFail = append(h.waitFail, err)
}

// spyRuntime records spawns of the real local subprocess service.
type spyRuntime struct {
	subprocess.Runtime
	mu     sync.Mutex
	specs  []subprocess.SpawnSpec
	spawns []*spyHandle
}

func (r *spyRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	handle, err := r.Runtime.Spawn(spec)
	if err != nil {
		return nil, err
	}
	spy := &spyHandle{Handle: handle}
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.spawns = append(r.spawns, spy)
	r.mu.Unlock()
	return spy, nil
}

func (r *spyRuntime) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.spawns)
}

func (r *spyRuntime) handle(index int) *spyHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.spawns[index]
}

// spyPlugin mounts the local subprocess service behind spyRuntime.
type spyPlugin struct{ spy *spyRuntime }

func (spyPlugin) Name() string { return "subprocess-spy" }

func (p spyPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	local := subprocesslocal.NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = local.DisposeManagedProcesses() })}
	}); err != nil {
		return err
	}
	p.spy.Runtime = local
	_, err := ctx.Provide(subprocess.Key, subprocess.Runtime(p.spy))
	return err
}

func activate(t *testing.T, root cordis.Context, plugin cordis.Plugin, config any) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

// runtimeMock is the mocked runtime module: queued one-shot implementations,
// then the default.
type runtimeMock struct {
	mu            sync.Mutex
	prepareCalls  []PluginConfig
	inspectCalls  int
	prepareOnce   []func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error)
	inspectOnce   []func(PluginConfig, context.Context) (*RuntimePaths, error)
	prepareResult func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error)
}

func mockRuntime(t *testing.T, paths func() RuntimePaths) *runtimeMock {
	m := &runtimeMock{}
	m.prepareResult = func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error) {
		return paths(), nil
	}
	previousInspect, previousPrepare := inspectRuntime, prepareRuntime
	t.Cleanup(func() { inspectRuntime, prepareRuntime = previousInspect, previousPrepare })
	inspectRuntime = func(config PluginConfig, signal context.Context) (*RuntimePaths, error) {
		m.mu.Lock()
		m.inspectCalls++
		var once func(PluginConfig, context.Context) (*RuntimePaths, error)
		if len(m.inspectOnce) > 0 {
			once, m.inspectOnce = m.inspectOnce[0], m.inspectOnce[1:]
		}
		m.mu.Unlock()
		if once != nil {
			return once(config, signal)
		}
		return nil, nil
	}
	prepareRuntime = func(ctx cordis.Context, config PluginConfig, signal context.Context, report Reporter) (RuntimePaths, error) {
		m.mu.Lock()
		m.prepareCalls = append(m.prepareCalls, config)
		implementation := m.prepareResult
		if len(m.prepareOnce) > 0 {
			implementation, m.prepareOnce = m.prepareOnce[0], m.prepareOnce[1:]
		}
		m.mu.Unlock()
		return implementation(ctx, config, signal, report)
	}
	return m
}

func (m *runtimeMock) onPrepare(implementation func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prepareOnce = append(m.prepareOnce, implementation)
}

func (m *runtimeMock) prepareFails(err error) {
	m.onPrepare(func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error) {
		return RuntimePaths{}, err
	})
}

func (m *runtimeMock) prepareReturns(paths RuntimePaths) {
	m.onPrepare(func(cordis.Context, PluginConfig, context.Context, Reporter) (RuntimePaths, error) { return paths, nil })
}

func (m *runtimeMock) onInspect(implementation func(PluginConfig, context.Context) (*RuntimePaths, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inspectOnce = append(m.inspectOnce, implementation)
}

func (m *runtimeMock) inspectReturns(paths *RuntimePaths, err error) {
	m.onInspect(func(PluginConfig, context.Context) (*RuntimePaths, error) { return paths, err })
}

func (m *runtimeMock) prepared() []PluginConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]PluginConfig(nil), m.prepareCalls...)
}

func (m *runtimeMock) inspections() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inspectCalls
}

// eventually polls check (vitest `vi.waitFor`, 10 s).
func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil || (contains != "" && !strings.Contains(err.Error(), contains)) {
		t.Fatalf("got %v, want an error containing %q", err, contains)
	}
}

// requests are the language hints the fixture worker received.
func requests(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "requests"))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	must(t, err)
	return string(data)
}

type workerFixture struct {
	root   string
	worker *SenseVoiceWorker
	spy    *spyRuntime
	ctx    cordis.Context
	mock   *runtimeMock
}

// newMock installs the runtime mocks once per test, shared by fixtures.
func newMock(t *testing.T, root string) *runtimeMock {
	worker := fixtureWorker(t)
	return mockRuntime(t, func() RuntimePaths { return RuntimePaths{Tokens: root, Model: root, Vad: root, Worker: worker} })
}

func fixture(t *testing.T, mock *runtimeMock, overrides map[string]any) *workerFixture {
	t.Helper()
	root := t.TempDir()
	if mock == nil {
		mock = newMock(t, root)
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	spy := &spyRuntime{}
	activate(t, ctx, spyPlugin{spy}, nil)
	raw := map[string]any{"dataRoot": root, "idleTimeoutMs": 0}
	for key, value := range overrides {
		raw[key] = value
	}
	config, err := ParseConfig(raw)
	must(t, err)
	worker := NewSenseVoiceWorker(ctx, config)
	t.Cleanup(func() { _ = worker.Dispose() })
	return &workerFixture{root: root, worker: worker, spy: spy, ctx: ctx, mock: mock}
}

// prepare runs preparation to ready, failing on a failed phase.
func prepare(t *testing.T, worker *SenseVoiceWorker) {
	t.Helper()
	settled := make(chan error, 1)
	unsubscribe := worker.Subscribe(func() {
		state := worker.Snapshot()
		if state.Phase == speechtotext.PhaseReady {
			select {
			case settled <- nil:
			default:
			}
		}
		if state.Phase == speechtotext.PhaseFailed {
			select {
			case settled <- errors.New(state.Message):
			default:
			}
		}
	})
	defer unsubscribe()
	must(t, worker.Prepare(speechtotext.SpeechPreparationOptions{}))
	select {
	case err := <-settled:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("preparation did not settle")
	}
}

var audio = []byte{1, 2}

func dictate(worker *SenseVoiceWorker, language string, signal context.Context) (speechtotext.Transcript, error) {
	return worker.Transcribe(speechtotext.SpeechInput{Audio: audio, Language: language}, signal)
}

// pendingResult runs a call in the background.
type pendingResult struct {
	done       chan struct{}
	transcript speechtotext.Transcript
	err        error
}

func background(call func() (speechtotext.Transcript, error)) *pendingResult {
	p := &pendingResult{done: make(chan struct{})}
	go func() { p.transcript, p.err = call(); close(p.done) }()
	return p
}

func (p *pendingResult) wait(t *testing.T) (speechtotext.Transcript, error) {
	t.Helper()
	select {
	case <-p.done:
		return p.transcript, p.err
	case <-time.After(15 * time.Second):
		t.Fatal("call did not settle")
		return speechtotext.Transcript{}, nil
	}
}

func (w *SenseVoiceWorker) phase() string { return w.Snapshot().Phase }
