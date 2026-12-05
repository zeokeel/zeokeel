// Ports of the helper replacement, disposal and observation cases of DSH
// packages/experimental/cua-macos/tests/provider-lifecycle.spec.ts.
//
// DSH replaces `NativeClient` with a mock whose `dispose()` ends with
// `native.dispose`; Go keeps the real cua.NativeClient, so `native.dispose`
// is the fake connection finishing its close (fakeNative.disposeHook) and
// `instance.disposed = true` is the helper ending the connection
// (fakeChannel.fail). Go's NativeClient.Dispose joins concurrent callers on
// one transport close, so DSH's per-caller `native.dispose` counts become
// one close per connection (recorded in PARITY.md).

package cuamacos

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

// gate is a one-shot barrier (DSH Promise.withResolvers).
type gate struct {
	once sync.Once
	ch   chan struct{}
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }
func (g *gate) wait() { <-g.ch }
func (g *gate) opened() bool {
	select {
	case <-g.ch:
		return true
	default:
		return false
	}
}

// waitGate fails the test when the barrier is not reached in time.
func waitGate(t *testing.T, g *gate, what string) {
	t.Helper()
	select {
	case <-g.ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s was not reached", what)
	}
}

// settle gives already-runnable goroutines a chance to finish (DSH
// `await setImmediate()`).
func settle() { time.Sleep(50 * time.Millisecond) }

// async runs fn and closes the returned channel when it returns.
func async(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

func isDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (n *fakeNative) setDisposeHook(hook func(int) error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.disposeHook = hook
}

// logRecords captures provider log records at every level.
type logRecords struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (l *logRecords) Export(record cordis.LogRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, record)
}

func (l *logRecords) LogLevel() cordis.LogLevel { return cordis.LogDebug }

func (l *logRecords) at(level cordis.LogLevel) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, record := range l.records {
		if record.Level == level {
			out = append(out, record.Message)
		}
	}
	return out
}

func captureLogs(t *testing.T, ctx cordis.Context) *logRecords {
	t.Helper()
	logs := &logRecords{}
	t.Cleanup(ctx.LoggerService().Exporter(logs).Dispose)
	return logs
}

func providerName(t *testing.T, ctx cordis.Context) string {
	t.Helper()
	registry, ok := cordis.Get(ctx, computeruse.Key)
	if !ok {
		t.Fatal("computer-use registry missing")
	}
	name, _ := registry.ProviderName()
	return string(name)
}

func TestRejectsHelperAcquisitionWhenAgentDisposalBeginsDuringReplacementCleanup(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	f.native.channel(0).fail()
	acquisition, release := newGate(), newGate()
	t.Cleanup(release.open)
	f.native.setDisposeHook(func(int) error { acquisition.open(); release.wait(); return nil })
	var reacquired tools.ToolExecutionResult
	reacquiring := async(func() { reacquired = f.execute("listApps", map[string]any{}) })
	waitGate(t, acquisition, "replacement cleanup")
	disposing := async(func() { _ = f.handle.Dispose() })
	settle()
	release.open()
	<-reacquiring
	<-disposing
	if !reacquired.IsError {
		t.Fatal("a disposed Agent acquired a replacement helper")
	}
	if got := f.native.channelCount(); got != 1 {
		t.Fatalf("channels: %d", got)
	}
	if got := len(f.native.recorded()); got != 1 {
		t.Fatalf("requests: %d", got)
	}
}

func TestAbortsPendingReplacementBeforeProviderDisposalCanFinish(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	f.native.channel(0).fail()
	acquisition, release := newGate(), newGate()
	t.Cleanup(release.open)
	f.native.setDisposeHook(func(int) error { acquisition.open(); release.wait(); return nil })
	var reacquired tools.ToolExecutionResult
	reacquiring := async(func() { reacquired = f.execute("listApps", map[string]any{}) })
	waitGate(t, acquisition, "replacement cleanup")
	disposing := async(func() { _ = f.provider.Dispose() })
	settle()
	if isDone(disposing) {
		t.Fatal("provider disposal finished before the pending replacement")
	}
	release.open()
	<-reacquiring
	<-disposing
	if !reacquired.IsError {
		t.Fatal("the replacement survived provider disposal")
	}
	if got := f.native.channelCount(); got != 1 {
		t.Fatalf("channels: %d", got)
	}
	if names := toolNames(t, f.ctx); len(names) != 0 {
		t.Fatalf("tools after unload: %v", names)
	}
}

func TestReplacesAFailedHelperBeforeDispatchingTheNextOperation(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	f.native.channel(0).fail()
	if result := f.execute("listApps", map[string]any{}); result.IsError {
		t.Fatalf("replacement: %s", contentText(result))
	}
	if got := f.native.disposeCount(); got != 1 {
		t.Fatalf("disposals: %d", got)
	}
	if got := f.native.channelCount(); got != 2 {
		t.Fatalf("channels: %d", got)
	}
}

func TestKeepsAgentDisposalPendingUntilItsHelperCleanupCompletes(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	started, release := newGate(), newGate()
	t.Cleanup(release.open)
	f.native.setDisposeHook(func(int) error { started.open(); release.wait(); return nil })
	disposing := async(func() { _ = f.handle.Dispose() })
	waitGate(t, started, "helper cleanup")
	settle()
	if isDone(disposing) {
		t.Fatal("Agent disposal finished before its helper cleanup")
	}
	release.open()
	<-disposing
}

func TestRetainsTheComputerUseRegistrationUntilPermissionHelperCleanupSettles(t *testing.T) {
	f := setupProvider(t, nil)
	f.native.setFallback(func(string, map[string]any) (any, error) {
		return map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false, "helper": map[string]any{"pid": 9}, "parent": map[string]any{"pid": 8}}, nil
	})
	access, ok := cordis.Get(f.ctx, cua.CuaAccessKey)
	if !ok {
		t.Fatal("cuaAccess missing")
	}
	_, err := access.SystemStatus()
	mustDo(t, err)
	entered, release := newGate(), newGate()
	t.Cleanup(release.open)
	f.native.setDisposeHook(func(int) error { entered.open(); release.wait(); return nil })
	closing := async(func() { _ = f.provider.Dispose() })
	waitGate(t, entered, "permission helper cleanup")
	if name := providerName(t, f.ctx); name != "dsh-cua" {
		t.Fatalf("provider during cleanup: %q", name)
	}
	release.open()
	<-closing
	if name := providerName(t, f.ctx); name != "" {
		t.Fatalf("provider after unload: %q", name)
	}
}

func TestJoinsHelperCleanupAlreadyStartedByAgentDisposalWhenTheProviderUnloads(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	started, release := newGate(), newGate()
	t.Cleanup(release.open)
	f.native.setDisposeHook(func(int) error { started.open(); release.wait(); return nil })
	agentClosing := async(func() { _ = f.handle.Dispose() })
	waitGate(t, started, "helper cleanup")
	providerClosing := async(func() { _ = f.provider.Dispose() })
	settle()
	if isDone(providerClosing) {
		t.Fatal("provider unload did not join the Agent's helper cleanup")
	}
	release.open()
	<-agentClosing
	<-providerClosing
	if got := f.native.disposeCount(); got != 1 {
		t.Fatalf("disposals: %d", got)
	}
}

func TestReportsFailedCleanupAfterWaitingForOtherOwnersAndReleasingTheirAgentEffects(t *testing.T) {
	f := setupProvider(t, nil)
	f.execute("listApps", map[string]any{})
	other := f.createAgent("native-lifecycle-other", nil, t.TempDir())
	f.executeWith(other.Agent, context.Background(), "listApps", map[string]any{})
	failure := errors.New("native range observation failed")
	started, release := newGate(), newGate()
	t.Cleanup(release.open)
	var mu sync.Mutex
	failed := false
	f.native.setDisposeHook(func(int) error {
		mu.Lock()
		first := !failed
		failed = true
		mu.Unlock()
		if first {
			return failure
		}
		started.open()
		release.wait()
		return nil
	})
	logs := captureLogs(t, f.ctx)
	closing := async(func() { _ = f.provider.Dispose() })
	waitGate(t, started, "the other owner's cleanup")
	settle()
	if isDone(closing) {
		t.Fatal("provider unload finished before the other owner's cleanup")
	}
	if errs := logs.at(cordis.LogError); len(errs) != 0 {
		t.Fatalf("errors before every owner settled: %v", errs)
	}
	release.open()
	<-closing
	if got := f.native.disposeCount(); got != 2 {
		t.Fatalf("disposals: %d", got)
	}
	reported := strings.Join(logs.at(cordis.LogError), "\n")
	if !strings.Contains(reported, failure.Error()) {
		t.Fatalf("errors: %q", reported)
	}
	if name := providerName(t, f.ctx); name != "" {
		t.Fatalf("provider after unload: %q", name)
	}
	before := len(logs.at(cordis.LogError))
	mustDo(t, f.handle.Dispose())
	mustDo(t, other.Dispose())
	if got := f.native.disposeCount(); got != 2 {
		t.Fatalf("disposals after Agent disposal: %d", got)
	}
	if got := len(logs.at(cordis.LogError)); got != before {
		t.Fatalf("Agent disposal reported again: %v", logs.at(cordis.LogError))
	}
	if names := toolNames(t, f.ctx); len(names) != 0 {
		t.Fatalf("tools after unload: %v", names)
	}
}

func TestRetiresFailedCleanupWithoutReplayingAnOperationOrRetainingOldHandles(t *testing.T) {
	f := setupProvider(t, nil)
	f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Allow for this session"), nil })
	f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization})
	if selected := f.execute("getApp", map[string]any{"selector": "Fixture"}); selected.IsError {
		t.Fatalf("select: %s", contentText(selected))
	}
	f.native.channel(0).fail()
	waiting, cleanup := newGate(), newGate()
	t.Cleanup(cleanup.open)
	f.native.setDisposeHook(func(int) error {
		waiting.open()
		cleanup.wait()
		return errors.New("cleanup acknowledgement missing")
	})
	results := make([]tools.ToolExecutionResult, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = f.execute("listApps", map[string]any{})
		}()
	}
	waitGate(t, waiting, "replacement cleanup")
	settle()
	cleanup.open()
	wg.Wait()
	for _, failed := range results {
		if !failed.IsError || !strings.Contains(contentText(failed), "cleanup acknowledgement missing") {
			t.Fatalf("result: %s", contentText(failed))
		}
	}
	f.native.setDisposeHook(nil)
	if got := f.native.channelCount(); got != 1 {
		t.Fatalf("channels: %d", got)
	}
	if result := f.execute("getState", map[string]any{"appHandle": "app-one"}); !result.IsError {
		t.Fatal("an old handle survived the retired connection")
	}
	if got := f.native.channelCount(); got != 1 {
		t.Fatalf("channels after the stale handle: %d", got)
	}
	f.native.resolve([]any{})
	if result := f.execute("listApps", map[string]any{}); result.IsError {
		t.Fatalf("fresh connection: %s", contentText(result))
	}
	if got := f.native.channelCount(); got != 2 {
		t.Fatalf("channels after reconnecting: %d", got)
	}
}

func TestKeepsNativeElementDiagnosticsOutOfModelVisibleStateAndStructuredToolValues(t *testing.T) {
	f := setupProvider(t, nil)
	f.selectApplication()
	visible := map[string]any{"appHandle": "app-one", "windowId": nil, "focusedWindowId": nil,
		"snapshotId": "state-one", "tree": `- [0] AXButton "Save"`, "windows": []any{}, "truncated": false}
	f.native.setFallback(func(string, map[string]any) (any, error) {
		reply := map[string]any{"elements": []any{map[string]any{"elementId": "0", "role": "AXButton", "bounds": []any{10, 20, 30, 40}}}}
		for key, value := range visible {
			reply[key] = value
		}
		return reply, nil
	})
	result := f.execute("getState", map[string]any{"appHandle": "app-one"})
	if result.IsError {
		t.Fatalf("state: %s", contentText(result))
	}
	value := valueOf(t, result).(map[string]any)
	if _, ok := value["elements"]; ok {
		t.Fatalf("elements reached the value: %v", value)
	}
	for key, want := range visible {
		if !jsonSame(value[key], want) {
			t.Fatalf("value %s = %v", key, value[key])
		}
	}
	var text string
	for _, block := range result.Content {
		if block.Type == "text" {
			text = block.Text
		}
	}
	var projected any
	mustDo(t, jsonUnmarshal(text, &projected))
	if !jsonSame(projected, visible) {
		t.Fatalf("projected state: %s", text)
	}
}

func TestRejectsAHelperObservationForTheWrongTargetBeforeReleasingItsContents(t *testing.T) {
	for _, identity := range []map[string]any{{"appHandle": "foreign", "windowId": "7"}, {"appHandle": "app-one", "windowId": nil}} {
		t.Run(identity["appHandle"].(string), func(t *testing.T) {
			f := setupProvider(t, nil)
			f.selectApplication()
			reply := map[string]any{"snapshotId": "other", "tree": "foreign content", "truncated": false, "windows": []any{}}
			for key, value := range identity {
				reply[key] = value
			}
			f.native.resolve(reply)
			result := f.execute("getState", map[string]any{"appHandle": "app-one", "windowId": "7"})
			if !result.IsError || !strings.Contains(contentText(result), "NATIVE_PROTOCOL") || strings.Contains(contentText(result), "foreign content") {
				t.Fatalf("result: %s", contentText(result))
			}
		})
	}
}

func TestValidatesTheConfiguredScreenshotTargetAsACompleteIntegerPair(t *testing.T) {
	resolved, err := ParseConfig(map[string]any{})
	mustDo(t, err)
	if resolved.ScreenshotTarget != nil {
		t.Fatalf("default screenshot target: %+v", resolved.ScreenshotTarget)
	}
	configured, err := ParseConfig(map[string]any{"screenshotTarget": map[string]any{"longEdge": 2048.0, "maxBytes": 2097152.0}})
	mustDo(t, err)
	if target := configured.ScreenshotTarget; target == nil || target.LongEdge != 2048 || target.MaxBytes != 2097152 {
		t.Fatalf("configured target: %+v", target)
	}
	for _, invalid := range []map[string]any{
		{"longEdge": 2048.0}, {"maxBytes": 4096.0}, {"longEdge": 0.0, "maxBytes": 4096.0},
		{"longEdge": 1.5, "maxBytes": 4096.0}, {"longEdge": 1024.0, "maxBytes": 512.0},
	} {
		if _, err := ParseConfig(map[string]any{"screenshotTarget": invalid}); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
	}
}

func TestKeepsCompleteSystemMovesAvailableOutsideATurnWithoutRegisteringAPersistentHold(t *testing.T) {
	f := setupProvider(t, map[string]any{"requireSystemInputApproval": false})
	f.answerQuestions(func(context.Context) (userAnswer, error) { return accessAnswer("Allow for this session"), nil })
	f.native.resolve(map[string]any{"appHandle": "app-one", "name": "Fixture", "running": true, "authorization": pendingAuthorization})
	if selected := f.execute("getApp", map[string]any{"selector": "Fixture"}); selected.IsError {
		t.Fatalf("select: %s", contentText(selected))
	}
	f.native.clear()
	f.native.resolve(map[string]any{"dispatched": true, "hoverRoute": "system-pointer", "systemPointerMoved": true})
	if result := f.execute("mouseMove", physicalHover()); result.IsError {
		t.Fatalf("move: %s", contentText(result))
	}
	calls := f.native.recorded()
	if len(calls) != 1 || calls[0].method != "mouseMove" || !jsonSame(calls[0].params, physicalHover()) {
		t.Fatalf("native calls: %+v", calls)
	}
	mustDo(t, f.handle.Dispose())
	if cleanups := f.native.cleanupCalls(); len(cleanups) != 0 {
		t.Fatalf("cleanup: %+v", cleanups)
	}
}
