// Ports of DSH packages/experimental/cua-macos/tests/provider-channel.spec.ts
// and the provider-owned cases of tests/provider-lifecycle.spec.ts.
//
// DSH mocks `shared-native.ts`, `native-build.ts` and the shared
// `NativeClient`. Go keeps the real shared CUA pipeline (cua.InstallCua and
// cua.NativeClient) and replaces only the provider's seams: the per-Agent
// channel becomes an in-process helper speaking the native wire protocol, and
// the host check and preparation are package variables.

package cuamacos

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// nativeCall is one request the fake helper received.
type nativeCall struct {
	id     string
	method string
	params map[string]any
}

// wireFailure is a native error reply.
type wireFailure struct{ code, message string }

func (w *wireFailure) Error() string { return w.code + ": " + w.message }

type nativeAnswer func(method string, params map[string]any) (any, error)

// fakeNative is the shared helper behind every fake Agent channel.
type fakeNative struct {
	mu       sync.Mutex
	calls    []nativeCall
	queue    []nativeAnswer
	fallback nativeAnswer
	recents  []any
	configs  []cua.NativeClientConfig
	channels int
	// cleanupAnswer answers RequestCleanup methods (DSH `native.cleanup`,
	// which is separate from `native.request`); nil answers [].
	cleanupAnswer nativeAnswer
	cleanups      []nativeCall
	// disposeHook runs as the n-th connection finishes closing (DSH
	// `native.dispose`); its error is the transport cleanup failure.
	disposeHook func(n int) error
	disposes    int
	open        []*fakeChannel
}

// cleanupMethods are the methods the shared pipeline sends through
// NativeClient.RequestCleanup.
var cleanupMethods = map[string]bool{"releaseHeldInputs": true, "clearWindowActivity": true}

// disposeCount is how many connections finished closing.
func (n *fakeNative) disposeCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.disposes
}

// cleanupCalls are the recorded RequestCleanup requests.
func (n *fakeNative) cleanupCalls() []nativeCall {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]nativeCall(nil), n.cleanups...)
}

// channel returns the i-th created connection.
func (n *fakeNative) channel(i int) *fakeChannel {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.open[i]
}

// next answers the next request once (DSH mockResolvedValueOnce).
func (n *fakeNative) next(answer nativeAnswer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.queue = append(n.queue, answer)
}

// resolve answers the next request with a value.
func (n *fakeNative) resolve(value any) {
	n.next(func(string, map[string]any) (any, error) { return value, nil })
}

func (n *fakeNative) answer(method string, params map[string]any) (any, error) {
	n.mu.Lock()
	var answer nativeAnswer
	if len(n.queue) > 0 {
		answer, n.queue = n.queue[0], n.queue[1:]
	} else {
		answer = n.fallback
	}
	n.mu.Unlock()
	if answer == nil {
		return []any{}, nil
	}
	return answer(method, params)
}

func (n *fakeNative) recorded() []nativeCall {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]nativeCall(nil), n.calls...)
}

func (n *fakeNative) channelCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.channels
}

func (n *fakeNative) clear() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = nil
}

func (n *fakeNative) last(t *testing.T) nativeCall {
	t.Helper()
	calls := n.recorded()
	if len(calls) == 0 {
		t.Fatal("no native request")
	}
	return calls[len(calls)-1]
}

// fakeChannel is one Agent connection to the fake helper.
type fakeChannel struct {
	native  *fakeNative
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	frames  chan []byte
	done    chan struct{}
	once    sync.Once
	pending []byte
	mu      sync.Mutex
}

func newFakeChannel(native *fakeNative) *fakeChannel {
	reader, writer := io.Pipe()
	channel := &fakeChannel{native: native, stdoutR: reader, stdoutW: writer, frames: make(chan []byte, 64), done: make(chan struct{})}
	go channel.serve()
	return channel
}

func (c *fakeChannel) serve() {
	for {
		select {
		case <-c.done:
			return
		case frame := <-c.frames:
			var request struct {
				Type   string         `json:"type"`
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(frame, &request); err != nil {
				continue
			}
			// DSH mocks `native.request`, so a cancellation frame never
			// reaches its fixture; it is not a request here either. (The
			// client may write it after the cancelled request already
			// settled, since the abort is observed on another goroutine.)
			if request.Type == "cancel" {
				continue
			}
			c.native.mu.Lock()
			call := nativeCall{id: request.ID, method: request.Method, params: request.Params}
			c.native.calls = append(c.native.calls, call)
			cleanup := cleanupMethods[request.Method]
			answerCleanup := c.native.cleanupAnswer
			if cleanup {
				c.native.cleanups = append(c.native.cleanups, call)
			}
			c.native.mu.Unlock()
			var result any
			var err error
			switch {
			case cleanup && answerCleanup != nil:
				result, err = answerCleanup(request.Method, request.Params)
			case cleanup:
				result = []any{}
			default:
				result, err = c.native.answer(request.Method, request.Params)
			}
			var reply map[string]any
			var failure *wireFailure
			switch {
			case errors.As(err, &failure):
				reply = map[string]any{"id": request.ID, "error": map[string]any{"code": failure.code, "message": failure.message}}
			case err != nil:
				reply = map[string]any{"id": request.ID, "error": map[string]any{"code": "NATIVE_FAILED", "message": err.Error()}}
			default:
				reply = map[string]any{"id": request.ID, "result": result}
			}
			raw, _ := json.Marshal(reply)
			if _, err := c.stdoutW.Write(append(raw, '\n')); err != nil {
				return
			}
		}
	}
}

func (c *fakeChannel) Stdin() io.Writer      { return c }
func (c *fakeChannel) Stdout() io.Reader     { return c.stdoutR }
func (c *fakeChannel) Done() <-chan struct{} { return c.done }
func (c *fakeChannel) Err() error            { return nil }
func (c *fakeChannel) Close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.stdoutW.Close()
	})
}
func (c *fakeChannel) WaitForClose() error {
	<-c.done
	c.native.mu.Lock()
	c.native.disposes++
	n, hook := c.native.disposes, c.native.disposeHook
	c.native.mu.Unlock()
	if hook != nil {
		return hook(n)
	}
	return nil
}

// fail ends the connection from the helper side (DSH `instance.disposed =
// true`: the next operation must replace the helper).
// DSH flips the flag synchronously; the Go client observes Done on its own
// goroutine, so give it time to record the failure.
func (c *fakeChannel) fail() {
	c.Close()
	time.Sleep(50 * time.Millisecond)
}

// Write splits newline-delimited request frames.
func (c *fakeChannel) Write(chunk []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return 0, errors.New("fixture connection closed")
	default:
	}
	c.pending = append(c.pending, chunk...)
	scanner := bufio.NewScanner(strings.NewReader(string(c.pending)))
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<24)
	consumed := 0
	for {
		index := strings.IndexByte(string(c.pending[consumed:]), '\n')
		if index < 0 {
			break
		}
		c.frames <- append([]byte(nil), c.pending[consumed:consumed+index]...)
		consumed += index + 1
	}
	c.pending = c.pending[consumed:]
	return len(chunk), nil
}

// installFakeNative replaces the provider's channel seam.
func installFakeNative(t *testing.T) *fakeNative {
	t.Helper()
	native := &fakeNative{}
	previous := createChannel
	createChannel = func(_ cordis.Context, config cua.NativeClientConfig, recent any) cua.NativeChannel {
		native.mu.Lock()
		native.channels++
		native.recents = append(native.recents, recent)
		native.configs = append(native.configs, config)
		channel := newFakeChannel(native)
		native.open = append(native.open, channel)
		native.mu.Unlock()
		return channel
	}
	t.Cleanup(func() { createChannel = previous })
	return native
}

// lifecycleConfig is DSH's provider-lifecycle `config`.
func lifecycleConfig(helperPath string) map[string]any {
	return map[string]any{
		"permissionPollIntervalMs": 1000.0, "recentActivityWindowMs": 60000.0, "requireSystemInputApproval": true,
		"agentPreset": false, "helperPath": helperPath, "sourceSigning": "ad-hoc", "buildTimeoutMs": 300000.0,
		"timeoutMs": 10000.0, "connectTimeoutMs": 5000.0, "screenshotTimeoutMs": 5000.0, "axTimeoutMs": 3000.0,
		"maxRequestBytes": 1024.0, "maxResponseBytes": 4096.0, "maxClipboardBytes": 8192.0, "pasteReadTimeoutMs": 1000.0,
		"maxAppMatches": 20.0, "graceMs": 10.0, "textEventIntervalMs": 8.0, "maxClickHoldMs": 7000.0, "maxElements": 64.0,
		"maxDepth": 8.0, "dragDurationMs": 200.0, "dragSteps": 10.0,
	}
}

type providerFixture struct {
	t        *testing.T
	ctx      cordis.Context
	provider *cordis.Fiber
	agent    coreagent.Agent
	handle   *coreagent.AgentHandle
	native   *fakeNative
	config   map[string]any
	index    atomic.Int64
}

// setupOptions are DSH `setup(model, ptc, overrides)`.
type setupOptions struct {
	overrides map[string]any
	route     *coreagent.AgentOptions
	// ptc mounts the PTC root registry and a real Node runtime with this
	// configuration (DSH PTC_MODES).
	ptc map[string]any
}

// mountServices mounts the services the provider injects.
func mountServices(t *testing.T) cordis.Context {
	t.Helper()
	return mountServicesWith(t, setupOptions{})
}

func mountServicesWith(t *testing.T, options setupOptions) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if options.ptc != nil {
		mountPtcDependencies(t, ctx, options.ptc)
	} else {
		mustDo(t, agentlooptestkit.MountDependencies(ctx, nil))
	}
	if fiber, err := ctx.Plugin(computeruse.Plugin{}, nil); err != nil || fiber.State() != cordis.Active {
		t.Fatal(err)
	}
	if options.ptc == nil {
		if _, err := cordis.Provide[subprocess.Runtime](ctx, subprocess.Key, &fakeRuntime{spawn: func(subprocess.SpawnSpec) *fakeHandle { return newFakeHandle() }}); err != nil {
			t.Fatal(err)
		}
	}
	return ctx
}

func setupProvider(t *testing.T, overrides map[string]any) *providerFixture {
	t.Helper()
	return setupWith(t, setupOptions{overrides: overrides})
}

func setupWith(t *testing.T, options setupOptions) *providerFixture {
	t.Helper()
	native := installFakeNative(t)
	ctx := mountServicesWith(t, options)
	config := lifecycleConfig(filepath.Join(t.TempDir(), "fixture-helper"))
	for key, value := range options.overrides {
		config[key] = value
	}
	provider, err := ctx.Plugin(&Plugin{}, config)
	if err != nil || provider.State() != cordis.Active {
		t.Fatalf("provider: %v %v", err, provider.Error())
	}
	_, err = agentlooptestkit.MountHarness(ctx)
	mustDo(t, err)
	cwd, _ := os.Getwd()
	f := &providerFixture{t: t, ctx: ctx, provider: provider, native: native, config: config}
	f.handle = f.createAgent("native-lifecycle", options.route, cwd)
	f.agent = f.handle.Agent
	return f
}

// createAgent creates one more Agent through the agents service (DSH
// `ctx.agents.create`).
func (f *providerFixture) createAgent(id string, route *coreagent.AgentOptions, cwd string) *coreagent.AgentHandle {
	f.t.Helper()
	agents, ok := cordis.Get(f.ctx, coreagent.Key)
	if !ok {
		f.t.Fatal("agents service missing")
	}
	options := coreagent.CreateAgentOptions{SessionID: session.SessionID(id), AgentOptions: route}
	if cwd != "" {
		options.Meta = &coreagent.CreateAgentMeta{Cwd: cwd}
	}
	handle, err := agents.Create(f.ctx, options)
	mustDo(f.t, err)
	return handle
}

// setFallback answers every unscripted request (DSH mockResolvedValue).
func (n *fakeNative) setFallback(answer nativeAnswer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.fallback = answer
}

// execute runs one raw cua call for the Agent.
func (f *providerFixture) execute(method string, params map[string]any) tools.ToolExecutionResult {
	return f.executeWith(f.agent, context.Background(), method, params)
}

func (f *providerFixture) executeWith(agent coreagent.Agent, signal context.Context, method string, params map[string]any) tools.ToolExecutionResult {
	f.t.Helper()
	index := f.index.Add(1)
	arguments, _ := json.Marshal(map[string]any{"method": method, "params": params})
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID: llm.ToolCallID(fmt.Sprintf("lifecycle-%d", index)), Name: "cua", Arguments: arguments, Agent: agent, Signal: signal,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

func errorInfo(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

func contentText(result tools.ToolExecutionResult) string {
	raw, _ := json.Marshal(result.Content)
	return string(raw)
}

func valueOf(t *testing.T, result tools.ToolExecutionResult) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("%s: %v (%s)", result.Value, err, contentText(result))
	}
	return value
}

var grant = map[string]any{"id": strings.Repeat("a", 64), "name": "Fixture", "executablePath": "/fixture/app"}

// selectGranted selects the configured Fixture grant without a question.
func (f *providerFixture) selectGranted() {
	f.t.Helper()
	f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true,
		"authorization": map[string]any{"id": grant["id"], "name": "Fixture", "executablePath": "/fixture/app", "persistable": true}})
	if result := f.execute("getApp", map[string]any{"selector": "Fixture"}); result.IsError {
		f.t.Fatalf("select: %s", contentText(result))
	}
}

func promptSection(t *testing.T, ctx cordis.Context) string {
	t.Helper()
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok {
		t.Fatal("system prompt service missing")
	}
	assembly, err := prompt.Assemble(context.Background(), nil)
	mustDo(t, err)
	for _, section := range assembly.Sections {
		if section.Name == cua.CUA_PROMPT_SECTION_NAME {
			return section.Text
		}
	}
	return ""
}

func TestForwardsTheActivitySettingToEachChannelAndItsGuidance(t *testing.T) {
	for _, lookback := range []any{1001.0, "off"} {
		t.Run(fmt.Sprint(lookback), func(t *testing.T) {
			f := setupProvider(t, map[string]any{"recentActivityWindowMs": lookback})
			f.execute("listApps", map[string]any{})
			if f.native.channelCount() != 1 || !reflect.DeepEqual(f.native.recents, []any{lookback}) {
				t.Fatal(f.native.recents)
			}
			config := f.native.configs[0]
			if config.HelperPath != f.native.configs[0].HelperPath || !filepath.IsAbs(config.HelperPath) || config.GraceMs != 10 || config.MaxRequestBytes != 1024 {
				t.Fatalf("%+v", config)
			}
			text := promptSection(t, f.ctx)
			if text == "" || strings.Contains(text, "Recent activity notices") != (lookback != "off") {
				t.Fatalf("guidance for %v: %q", lookback, text)
			}
		})
	}
}

func TestRejectsARelativeHelperPathBeforePublishingComputerUseOperations(t *testing.T) {
	installFakeNative(t)
	ctx := mountServices(t)
	config := lifecycleConfig("relative-helper")
	config["allowedApps"] = []any{}
	if err := (&Plugin{}).Activate(ctx, config); err == nil || err.Error() != "macOS CUA helperPath must be absolute" {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(ctx, computeruse.Key)
	if _, ok := registry.ProviderName(); ok {
		t.Fatal("computer use was published")
	}
}

func TestReportsDeclaredMethodsOutsideATurnWhileMergingRuntimeNativeFields(t *testing.T) {
	f := setupProvider(t, nil)
	runtime := map[string]any{"permissions": map[string]any{"accessibility": true, "screenRecording": false}, "sessionLocked": false}
	f.native.resolve(runtime)
	result := f.execute("getCapabilities", map[string]any{})
	if result.IsError {
		t.Fatal(contentText(result))
	}
	want := map[string]any{"permissions": runtime["permissions"], "sessionLocked": false, "platform": "macos", "systemInput": true,
		"appLevelAccessibility": true, "keyboard": []any{"app"}, "browser": false, "coordinateSpace": "screenshot-pixels", "methods": []any{
			"activate", "click", "drag", "findApps", "getActionSchema", "getApp", "getCapabilities", "getState", "invoke", "launchApp",
			"listActions", "listApps", "listWindows", "mouseMove", "paste", "performAction", "pressKey", "screenshot", "scroll",
			"selectText", "sendKeyEvent", "setValue", "show", "toggleMouse", "typeText",
		}}
	if got := valueOf(t, result); !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
	calls := f.native.recorded()
	if len(calls) != 1 || calls[0].method != "getCapabilities" || calls[0].id != "lifecycle-1" || len(calls[0].params) != 0 {
		t.Fatalf("%+v", calls)
	}
}

func TestCorrelatesANativeRequestWithItsLoggedToolInvocation(t *testing.T) {
	f := setupProvider(t, nil)
	apps := []any{map[string]any{"name": "Editor", "isRunning": true, "pid": 101.0, "identity": "/Applications/Editor.app"}}
	f.native.resolve(apps)
	if got := valueOf(t, f.execute("listApps", map[string]any{})); !reflect.DeepEqual(got, apps) {
		t.Fatal(got)
	}
	calls := f.native.recorded()
	if len(calls) != 1 || calls[0].method != "listApps" || calls[0].id != "lifecycle-1" {
		t.Fatalf("%+v", calls)
	}
}

func TestUsesConfiguredGrantsWithoutRequestingAHumanAnswer(t *testing.T) {
	for _, hasPath := range []bool{true, false} {
		t.Run(fmt.Sprint(hasPath), func(t *testing.T) {
			configured := map[string]any{"id": grant["id"], "name": "Fixture"}
			if hasPath {
				configured["executablePath"] = "/fixture/app"
			}
			f := setupProvider(t, map[string]any{"allowedApps": []any{configured}})
			authorization := map[string]any{"persistable": true}
			for key, value := range configured {
				authorization[key] = value
			}
			f.native.resolve(map[string]any{"appHandle": "saved-app", "name": "Fixture", "running": true, "authorization": authorization})
			if result := f.execute("getApp", map[string]any{"selector": "Fixture"}); result.IsError {
				t.Fatal(contentText(result))
			}
			f.native.setFallback(func(string, map[string]any) (any, error) { return map[string]any{"dispatched": true}, nil })
			if result := f.execute("activate", map[string]any{"appHandle": "saved-app"}); result.IsError {
				t.Fatal(contentText(result))
			}
			if f.native.channelCount() != 1 || len(f.native.recorded()) != 2 {
				t.Fatal(f.native.channelCount(), f.native.recorded())
			}
		})
	}
}

func TestSuppliesConfiguredResourceBoundsAndClearsRegistrationsOnUnload(t *testing.T) {
	f := setupProvider(t, map[string]any{"allowedApps": []any{grant}})
	f.selectGranted()
	bounds := map[string]any{"x": 2.0, "y": 3.0, "width": 1.0, "height": 1.0}
	f.native.resolve(map[string]any{"appHandle": "app-one", "windowId": nil, "snapshotId": "s", "tree": "Window", "truncated": false,
		"windows": []any{map[string]any{"windowId": "7", "appName": "Fixture", "title": "Window", "bounds": bounds, "isOnScreen": true, "onCurrentSpace": true}}})
	f.execute("getState", map[string]any{"appHandle": "app-one"})
	if last := f.native.last(t); last.method != "getState" || !reflect.DeepEqual(last.params, map[string]any{"appHandle": "app-one", "maxElements": 64.0, "maxDepth": 8.0}) {
		t.Fatalf("%+v", last)
	}
	f.execute("drag", map[string]any{"appHandle": "app-one", "windowId": "7", "fromX": 1, "fromY": 2, "toX": 3, "toY": 4, "relative": true})
	if last := f.native.last(t); last.method != "drag" || last.params["durationMs"] != 200.0 || last.params["steps"] != 10.0 {
		t.Fatalf("%+v", last)
	}
	f.execute("paste", map[string]any{"appHandle": "app-one", "text": "hello", "format": "text"})
	if last := f.native.last(t); last.method != "paste" || last.params["maxClipboardBytes"] != 8192.0 || last.params["pasteReadTimeoutMs"] != 1000.0 ||
		last.params["maxElements"] != 64.0 || last.params["maxDepth"] != 8.0 {
		t.Fatalf("%+v", last)
	}
	f.execute("findApps", map[string]any{"query": "Fixture"})
	if last := f.native.last(t); last.method != "findApps" || !reflect.DeepEqual(last.params, map[string]any{"query": "Fixture", "maxAppMatches": 20.0}) {
		t.Fatalf("%+v", last)
	}
	for _, query := range []any{"", nil} {
		f.native.resolve([]any{})
		if got := valueOf(t, f.execute("findApps", map[string]any{"query": query})); !reflect.DeepEqual(got, []any{}) {
			t.Fatal(got)
		}
		if last := f.native.last(t); !reflect.DeepEqual(last.params, map[string]any{"query": query, "maxAppMatches": 20.0}) {
			t.Fatalf("%+v", last)
		}
	}
	mustDo(t, f.provider.Dispose())
	if entries := toolNames(t, f.ctx); len(entries) != 0 {
		t.Fatalf("tools after unload: %d", len(entries))
	}
}

func TestAcceptsDirectionalInputOnTheAgentConnectionOutsideATurn(t *testing.T) {
	f := setupProvider(t, map[string]any{"allowedApps": []any{grant}})
	f.selectGranted()
	f.native.resolve(map[string]any{"dispatched": true})
	if result := f.execute("sendKeyEvent", map[string]any{"appHandle": "app-one", "key": "w", "direction": "down"}); result.IsError {
		t.Fatal(contentText(result))
	}
	if last := f.native.last(t); last.method != "sendKeyEvent" || !reflect.DeepEqual(last.params, map[string]any{"appHandle": "app-one", "key": "w", "direction": "down"}) {
		t.Fatalf("%+v", last)
	}
}

func TestRejectsLaunchAppWithoutASelectedApplication(t *testing.T) {
	f := setupProvider(t, nil)
	result := f.execute("launchApp", map[string]any{"appHandle": "unapproved"})
	if !result.IsError || errorInfo(result) != (tools.ToolErrorInfo{Name: "NativeError", Code: "APP_ACCESS_REQUIRED"}) {
		t.Fatalf("%+v %s", errorInfo(result), contentText(result))
	}
	if len(f.native.recorded()) != 0 {
		t.Fatal(f.native.recorded())
	}
}

func TestRejectsAnApplicationHandleBeforeAnyHelperOrConsentHasBeenAcquired(t *testing.T) {
	f := setupProvider(t, nil)
	result := f.execute("getState", map[string]any{"appHandle": "unselected-app"})
	if !result.IsError || errorInfo(result) != (tools.ToolErrorInfo{Name: "NativeError", Code: "APP_ACCESS_REQUIRED"}) || !strings.Contains(contentText(result), "APP_ACCESS_REQUIRED") {
		t.Fatalf("%+v %s", errorInfo(result), contentText(result))
	}
	if f.native.channelCount() != 0 || len(f.native.recorded()) != 0 {
		t.Fatal(f.native.channelCount(), f.native.recorded())
	}
}

func TestRejectsMalformedAndUnownedOperationsBeforeAcquiringAHelper(t *testing.T) {
	f := setupProvider(t, nil)
	malformed := f.execute("screenshot", map[string]any{"pid": 9, "windowId": "7"})
	if !malformed.IsError || errorInfo(malformed) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatalf("%+v", errorInfo(malformed))
	}
	unowned := f.executeWith(nil, context.Background(), "listApps", map[string]any{})
	if !unowned.IsError || errorInfo(unowned) != (tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}) {
		t.Fatalf("%+v", errorInfo(unowned))
	}
	if f.native.channelCount() != 0 || len(f.native.recorded()) != 0 {
		t.Fatal(f.native.channelCount(), f.native.recorded())
	}
}

func TestNamesTheMissingFieldOfARequestThatMatchesNoneOfItsAcceptedForms(t *testing.T) {
	f := setupProvider(t, nil)
	result := f.execute("click", map[string]any{"appHandle": "app", "windowId": "7", "x": 20})
	if errorInfo(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
		t.Fatalf("%+v", errorInfo(result))
	}
	text := contentText(result)
	if !strings.Contains(text, "params: matches none of the accepted forms") || !strings.Contains(text, "params.y: Invalid input: expected number, received undefined") {
		t.Fatal(text)
	}
	if len(f.native.recorded()) != 0 {
		t.Fatal(f.native.recorded())
	}
}

func TestNamesAnUnknownTopLevelRequestKey(t *testing.T) {
	f := setupProvider(t, nil)
	result, err := tooltestkit.ExecuteToolFixture(f.ctx, tools.ToolExecutionInput{
		CallID: "extra-key", Name: "cua", Arguments: json.RawMessage(`{"method":"listApps","params":{},"extra":1}`), Agent: f.agent, Signal: context.Background(),
	})
	mustDo(t, err)
	if !reflect.DeepEqual(result.Content, []llm.ContentBlock{llm.TextBlock(`Error: invalid arguments: arguments: Unrecognized key: "extra"`)}) {
		t.Fatal(contentText(result))
	}
}

// Ports the model-admission halves of DSH tests/protocol-generation.spec.ts:
// Host-only request data never passes the macOS provider's tool schema.
func TestRejectsHostOnlyRequestDataAtModelAdmission(t *testing.T) {
	f := setupProvider(t, nil)
	for _, request := range []struct {
		method string
		params map[string]any
	}{
		{"pressKey", map[string]any{"appHandle": "app", "key": []any{"w", "d"}}},
		{"drag", map[string]any{"appHandle": "app", "windowId": "1", "fromX": 1, "fromY": 1, "toX": 2, "toY": 2, "steps": 1}},
		{"paste", map[string]any{"appHandle": "app", "text": "text", "maxClipboardBytes": 1024}},
		{"paste", map[string]any{"appHandle": "app", "text": "text", "pasteReadTimeoutMs": 1000}},
		{"mouseMove", map[string]any{"appHandle": "app", "windowId": "1", "x": 0, "y": 0, "allowSystemPointer": true}},
		{"findApps", map[string]any{"query": "Editor", "maxAppMatches": 1}},
		{"getHeldInputs", map[string]any{}},
		{"releaseHeldInputs", map[string]any{}},
		{"takeWindowActivity", map[string]any{"appHandle": "app", "observations": map[string]any{"7": "123"}}},
		{"clearWindowActivity", map[string]any{}},
		{"applicationIcons", map[string]any{"paths": []any{"/Applications/Fixture.app"}}},
		{"permissionStatus", map[string]any{}},
		{"requestPermission", map[string]any{"permission": "accessibility"}},
		{"openPermissionSettings", map[string]any{"permission": "screenRecording"}},
	} {
		result := f.execute(request.method, request.params)
		if errorInfo(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatalf("%s %v was admitted: %s", request.method, request.params, contentText(result))
		}
	}
	if len(f.native.recorded()) != 0 {
		t.Fatal(f.native.recorded())
	}
}

func TestRoutesPermissionActionsThroughTheMacOSProviderWithTheClientLanguageAndConfiguredInterval(t *testing.T) {
	f := setupProvider(t, nil)
	access, ok := cordis.Get(f.ctx, cua.CuaAccessKey)
	if !ok {
		t.Fatal("cuaAccess is not provided")
	}
	f.native.resolve(map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false, "helper": map[string]any{"pid": 9}, "parent": map[string]any{"pid": 8}})
	if _, err := access.RequestPermission("accessibility", "zh"); err != nil {
		t.Fatal(err)
	}
	if last := f.native.last(t); last.method != "requestPermission" || !reflect.DeepEqual(last.params, map[string]any{
		"permission": "accessibility", "pollIntervalMs": 1000.0,
		"instruction": "将 {application} 拖入上方列表以允许辅助功能", "backLabel": "返回", "finderLabel": "在 Finder 中显示",
		"unavailableMessage": "找不到此应用。请重新启用“自动电脑操作”插件后重试",
		"settingsMessage":    "请手动打开系统设置 > 隐私与安全性 > 辅助功能",
	}) {
		t.Fatalf("%+v", last)
	}
	f.native.resolve(map[string]any{"opened": true})
	if err := access.OpenSettings("screenRecording", "en"); err != nil {
		t.Fatal(err)
	}
	if last := f.native.last(t); last.method != "openPermissionSettings" || !reflect.DeepEqual(last.params, map[string]any{
		"permission": "screenRecording", "settingsMessage": "Open System Settings > Privacy & Security > Screen Recording manually.",
	}) {
		t.Fatalf("%+v", last)
	}
}

// preStep runs the agent/pre-step waterfall the way the loop schedules a
// model step.
func (f *providerFixture) preStep(signal context.Context) coreagent.PreStepDecision {
	f.t.Helper()
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(f.agent.Ctx(), f.agent, nil), signal, coreagent.EventPreStep,
		coreagent.PreStepPayload{Turn: 1, Step: 2},
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
		})
	if err != nil {
		f.t.Fatal(err)
	}
	return decision
}

func noticeTexts(decision coreagent.PreStepDecision) []string {
	texts := []string{}
	for _, message := range decision.Messages {
		raw, _ := json.Marshal(message)
		texts = append(texts, string(raw))
	}
	return texts
}

func TestDeliversWindowActivityAtTheNextAcceptedStepAndClearsItAtTurnEnd(t *testing.T) {
	f := setupProvider(t, map[string]any{"allowedApps": []any{grant}})
	f.selectGranted()
	read := func(windowID any, receipt string) tools.ToolExecutionResult {
		f.native.resolve(map[string]any{"appHandle": "app-one", "windowId": windowID, "activityObservedAt": receipt, "snapshotId": "s", "tree": "", "windows": []any{}, "truncated": false})
		params := map[string]any{"appHandle": "app-one"}
		if windowID != nil {
			params["windowId"] = windowID
		}
		return f.execute("getState", params)
	}
	read(nil, "100")
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 0 {
		t.Fatal(got)
	}
	read("7", "100")
	if result := read("7", "101"); len(result.AdditionalContexts) != 0 {
		t.Fatal(result.AdditionalContexts)
	}
	read("7", "99")
	f.native.resolve([]any{
		map[string]any{"windowId": "7", "source": "agent", "ageSeconds": 1},
		map[string]any{"windowId": "7", "source": "external-input", "ageSeconds": 0},
	})
	decision := f.preStep(context.Background())
	if len(decision.Messages) != 1 || decision.Messages[0].Source.Kind != "cua-activity" {
		t.Fatal(noticeTexts(decision))
	}
	want := []llm.ContentBlock{llm.TextBlock("<system-reminder>\nActivity from another agent was last detected on window 7, 1 second ago.\nActivity from a user or an automated program was last detected on window 7, less than a second ago.\nYour actions may have been influenced.\n</system-reminder>")}
	if !reflect.DeepEqual(decision.Messages[0].Content, want) {
		t.Fatal(noticeTexts(decision))
	}
	if last := f.native.last(t); last.method != "takeWindowActivity" || !reflect.DeepEqual(last.params, map[string]any{"appHandle": "app-one", "observations": map[string]any{"7": "101"}}) {
		t.Fatalf("%+v", last)
	}
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 0 {
		t.Fatal(got)
	}
	f.native.next(func(string, map[string]any) (any, error) {
		return nil, &wireFailure{"NATIVE_BUSY", "Another request is in flight"}
	})
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 0 {
		t.Fatal(got)
	}
	f.native.resolve([]any{map[string]any{"windowId": "7", "source": "agent", "ageSeconds": 5}})
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 1 || !strings.Contains(got[0], "5 seconds ago") {
		t.Fatal(got)
	}
	signal, cancel := context.WithCancel(context.Background())
	f.native.next(func(string, map[string]any) (any, error) { cancel(); return nil, errors.New("cancelled") })
	if got := noticeTexts(f.preStep(signal)); len(got) != 0 {
		t.Fatal(got)
	}
	f.native.resolve([]any{map[string]any{"windowId": "8", "source": "agent", "ageSeconds": 5}})
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 0 {
		t.Fatal(got)
	}
	f.native.next(func(string, map[string]any) (any, error) { return nil, errors.New("fixture connection lost") })
	if _, err := f.agent.Session().Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.native.last(t).method != "clearWindowActivity" {
		if time.Now().After(deadline) {
			t.Fatalf("the turn end did not clear window activity; last request %+v", f.native.last(t))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if last := f.native.last(t); len(last.params) != 0 {
		t.Fatalf("%+v", last)
	}
	f.native.clear()
	if got := noticeTexts(f.preStep(context.Background())); len(got) != 0 {
		t.Fatal(got)
	}
	if len(f.native.recorded()) != 0 {
		t.Fatal(f.native.recorded())
	}
}

// toolNames lists the tools the root registry offers.
func toolNames(t *testing.T, ctx cordis.Context) []string {
	t.Helper()
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return nil
	}
	definitions, err := service.GetAll(nil)
	if err != nil {
		return nil
	}
	names := []string{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
	}
	return names
}

func slicesContains(values []string, value string) bool {
	for _, entry := range values {
		if entry == value {
			return true
		}
	}
	return false
}

// replaceSeams installs host and preparation fakes for one test.
func replaceSeams(t *testing.T, architecture func() (NativeArchitecture, error), prepare func(NativeBuildSpec) (string, error)) {
	t.Helper()
	previousArchitecture, previousPrepare := hostArchitecture, prepareNative
	hostArchitecture, prepareNative = architecture, prepare
	t.Cleanup(func() { hostArchitecture, prepareNative = previousArchitecture, previousPrepare })
}

func arm64Host() (NativeArchitecture, error) { return ArchArm64, nil }

func automaticConfig() map[string]any {
	config := lifecycleConfig("")
	delete(config, "helperPath")
	config["allowedApps"] = []any{}
	return config
}

func TestPreparesTheSelectedNativeComponentBeforeRegisteringCUAAndCreatesNoHelperUntilAToolCall(t *testing.T) {
	native := installFakeNative(t)
	var specs []NativeBuildSpec
	prepared := filepath.Join(t.TempDir(), "prepared-helper")
	replaceSeams(t, arm64Host, func(spec NativeBuildSpec) (string, error) {
		specs = append(specs, spec)
		return prepared, nil
	})
	ctx := mountServices(t)
	provider, err := ctx.Plugin(&Plugin{}, automaticConfig())
	if err != nil || provider.State() != cordis.Active {
		t.Fatal(err, provider.Error())
	}
	if len(specs) != 1 || !specs[0].SourceSigning.AdHoc || specs[0].Architecture != ArchArm64 {
		t.Fatalf("%+v", specs)
	}
	if native.channelCount() != 0 {
		t.Fatal("a helper was created before a tool call")
	}
	harness, err := agentlooptestkit.MountHarness(ctx)
	mustDo(t, err)
	agent, err := harness.Create("native-lifecycle", nil, nil)
	mustDo(t, err)
	f := &providerFixture{t: t, ctx: ctx, provider: provider, agent: agent, native: native}
	f.execute("listApps", map[string]any{})
	if native.channelCount() != 1 || native.configs[0].HelperPath != prepared {
		t.Fatal(native.channelCount(), native.configs)
	}
	signal := specs[0].Signal
	mustDo(t, ctx.DisposeAll())
	if signal.Err() == nil {
		t.Fatal("disposal did not abort the preparation signal")
	}
}

func TestKeepsLoadingUntilPreparationSucceedsAndReportsPreparationFailureThroughTheFiber(t *testing.T) {
	installFakeNative(t)
	entered, ready := make(chan struct{}), make(chan error, 1)
	replaceSeams(t, arm64Host, func(NativeBuildSpec) (string, error) {
		close(entered)
		return "", <-ready
	})
	ctx := mountServices(t)
	loaded := make(chan *cordis.Fiber, 1)
	go func() {
		fiber, _ := ctx.Plugin(&Plugin{}, automaticConfig())
		loaded <- fiber
	}()
	<-entered
	if slicesContains(toolNames(t, ctx), "cua") {
		t.Fatal("cua was registered during preparation")
	}
	ready <- errors.New("compiler unavailable")
	fiber := <-loaded
	if fiber.State() != cordis.Failed || fiber.Error() == nil || !strings.Contains(fiber.Error().Error(), "compiler unavailable") {
		t.Fatal(fiber.State(), fiber.Error())
	}
	if slicesContains(toolNames(t, ctx), "cua") {
		t.Fatal("cua was registered after a failed preparation")
	}
}

func TestWaitsForCanceledPreparationAndNeverPublishesItsLateSuccess(t *testing.T) {
	native := installFakeNative(t)
	started, release := make(chan context.Context, 1), make(chan struct{})
	replaceSeams(t, arm64Host, func(spec NativeBuildSpec) (string, error) {
		started <- spec.Signal
		<-release
		return filepath.Join(t.TempDir(), "late-helper"), nil
	})
	ctx := mountServices(t)
	child := ctx.Extend()
	activation := make(chan error, 1)
	go func() { activation <- (&Plugin{}).Activate(child, automaticConfig()) }()
	signal := <-started
	closed := make(chan struct{})
	go func() {
		_ = ctx.DisposeAll()
		close(closed)
	}()
	select {
	case <-signal.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not cancel preparation")
	}
	select {
	case <-closed:
		t.Fatal("disposal finished before preparation settled")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-activation; err == nil {
		t.Fatal("a cancelled preparation was published")
	}
	<-closed
	if native.channelCount() != 0 {
		t.Fatal("a helper was created")
	}
}

func TestRejectsAnUnsupportedNativeHostBeforeStartingPreparation(t *testing.T) {
	installFakeNative(t)
	prepared := false
	replaceSeams(t, func() (NativeArchitecture, error) { return "", errors.New("unsupported host") },
		func(NativeBuildSpec) (string, error) { prepared = true; return "", nil })
	ctx := mountServices(t)
	if err := (&Plugin{}).Activate(ctx, automaticConfig()); err == nil || err.Error() != "unsupported host" {
		t.Fatal(err)
	}
	if prepared {
		t.Fatal("preparation started on an unsupported host")
	}
}

// Go-only: on this Linux host the real host check refuses before any
// preparation, with DSH's message.
func TestRefusesActivationOnANonMacHost(t *testing.T) {
	if HostPlatform() == "darwin" {
		t.Skip("environment: this host is macOS")
	}
	installFakeNative(t)
	ctx := mountServices(t)
	if err := (&Plugin{}).Activate(ctx, automaticConfig()); err == nil || err.Error() != "The macOS Computer Use provider requires macOS on Apple silicon or Intel" {
		t.Fatal(err)
	}
}
