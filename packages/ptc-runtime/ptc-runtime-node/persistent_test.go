// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/persistent.spec.ts
// (retained REPL, scoped REPL, and retained Script), driving DSH's embedded
// runtime script with the user's Node.

package ptcruntimenode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type retainedMode struct {
	format string
	config map[string]any
}

var retainedModes = []retainedMode{
	{FormatRepl, map[string]any{"executionMode": ExecutionPersistentInMemory, "scriptPersistence": false, "replScoped": false}},
	{FormatScopedRepl, map[string]any{"executionMode": ExecutionPersistentInMemory, "scriptPersistence": false, "replScoped": true}},
	{FormatScript, map[string]any{"executionMode": ExecutionVMScript, "scriptPersistence": true}},
}

type retainedHarness struct {
	*mounted
	cwd   string
	owner *int
}

func setupRetained(t *testing.T, mode retainedMode, config map[string]any) *retainedHarness {
	t.Helper()
	requireNode(t)
	_, cwd := tempWorkspace(t)
	merged := map[string]any{}
	for key, value := range mode.config {
		merged[key] = value
	}
	for key, value := range config {
		merged[key] = value
	}
	owner := new(int)
	return &retainedHarness{mounted: mountConfiguredRuntime(t, merged, policyConfig{workspaceRoot: cwd}), cwd: cwd, owner: owner}
}

type runOption func(*ptcruntime.PtcRunRequest)

func withBindings(fn ptcruntime.PtcBindingFunction) runOption {
	return func(request *ptcruntime.PtcRunRequest) {
		request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{"value": fn})
	}
}

func withSignal(signal context.Context) runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.Signal = signal }
}

func withTimeout(timeoutMs float64) runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.TimeoutMs = &timeoutMs }
}

func withoutTimeout() runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.NoTimeout = true }
}

func withOwner(owner any) runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.StateOwner = owner }
}

func (h *retainedHarness) try(program string, options ...runOption) (ptcruntime.PtcRunResult, error) {
	request := ptcruntime.PtcRunRequest{Program: program, Cwd: h.cwd, StateOwner: h.owner}
	for _, option := range options {
		option(&request)
	}
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		return ptcruntime.PtcRunResult{}, err
	}
	return h.runtime.Run(spec)
}

func (h *retainedHarness) exec(t *testing.T, program string, options ...runOption) ptcruntime.PtcRunResult {
	t.Helper()
	result, err := h.try(program, options...)
	if err != nil {
		t.Fatalf("%s: %v", program, err)
	}
	return result
}

func forEachRetained(t *testing.T, body func(t *testing.T, mode retainedMode)) {
	for _, mode := range retainedModes {
		t.Run(mode.format, func(t *testing.T) {
			t.Parallel()
			body(t, mode)
		})
	}
}

func valueIs(t *testing.T, result ptcruntime.PtcRunResult, want any) {
	t.Helper()
	if result.Error != nil || !reflect.DeepEqual(result.Value, want) {
		t.Fatalf("got %#v (%+v), want %#v", result.Value, result.Error, want)
	}
}

func TestRetainedReleasesInfiniteLoop(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		valueIs(t, h.exec(t, `var fs = await import("node:fs"); var retained = { saved: 7 }; retained.saved`), 7.0)
		done := make(chan ptcruntime.PtcRunResult, 1)
		go func() {
			done <- h.exec(t, `fs.writeFileSync("entered-loop", "ready"); while (true) {}`, withoutTimeout())
		}()
		waitFor(t, fileIs(filepath.Join(h.cwd, "entered-loop"), "ready"))
		if err := h.runtime.Release(context.Background(), h.owner); err != nil {
			t.Fatal(err)
		}
		if result := <-done; result.Error == nil || result.Error.Kind != "abort" {
			t.Fatalf("%+v", result.Error)
		}
		valueIs(t, h.exec(t, `typeof retained`), "undefined")
	})
}

func TestRetainedAcrossAdditionalRootChanges(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		roots := []string{h.cwd}
		policy := sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeDangerFullAccess, WorkspaceRoot: h.cwd, AdditionalWritableRoots: roots}
		with := func(policy sandbox.SandboxExecutionPolicy) runOption {
			return func(request *ptcruntime.PtcRunRequest) { request.SandboxPolicy = &policy }
		}
		valueIs(t, h.exec(t, `var retained = 7; retained`, with(policy)), 7.0)
		wider := policy
		wider.AdditionalWritableRoots = []string{h.cwd, h.cwd}
		valueIs(t, h.exec(t, `retained`, with(wider)), 7.0)
		roots[0] = os.TempDir()
		valueIs(t, h.exec(t, `retained`, with(policy)), 7.0)
		_ = h.runtime.Release(context.Background(), h.owner)
		valueIs(t, h.exec(t, `typeof retained`, with(policy)), "undefined")
	})
}

func TestRetainedReportsIncompletePrograms(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		for _, program := range []string{"function f() {", "(", "[", "`unfinished", "const x = await Promise.resolve(1); return x"} {
			result := h.exec(t, program)
			if result.Error == nil || result.Error.Kind != "exception" || strings.TrimSpace(result.Error.Message) == "" {
				t.Errorf("%s: %+v", program, result.Error)
			}
			if strings.Contains(program, "return x") && !strings.Contains(strings.ToLower(result.Error.Message), "return") {
				t.Errorf("top-level return diagnostic: %s", result.Error.Message)
			}
		}
	})
}

func TestRetainedHandledBindingRejection(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		valueIs(t, h.exec(t, `var kept = 1; void tools.value({}).catch(() => {}); kept`, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			<-release
			return nil, nil
		})), 1.0)
		valueIs(t, h.exec(t, `kept`), 1.0)
	})
}

func TestRetainedDeclarationsClosuresAndImports(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		if result := h.exec(t, `const box: { count: number } = { count: 1 }; let alias = box; function increment() { return ++box.count }; const path = await import("node:path");`); result.Error != nil {
			t.Fatal(result.Error)
		}
		result := h.exec(t, `inspect("second call"); ({ count: increment(), same: box === alias, dir: path.basename(process.cwd()), env: Object.keys(process.env) })`)
		if !reflect.DeepEqual(texts(result), []string{"second call\n"}) {
			t.Fatalf("%q", texts(result))
		}
		valueIs(t, result, map[string]any{"count": 2.0, "same": true, "dir": filepath.Base(h.cwd), "env": []any{}})
	})
}

func TestRetainedCurrentBindingsThroughSavedReferences(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		var first, second atomic.Int32
		valueIs(t, h.exec(t, `const saved = tools.value; async function query() { return await saved({}) }; await query()`, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			first.Add(1)
			return "old", nil
		})), "old")
		valueIs(t, h.exec(t, `await query()`, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			second.Add(1)
			return "new", nil
		})), "new")
		valueIs(t, h.exec(t, `let failure; try { await query() } catch (error) { inspect(error.toolName); failure = "unavailable" }; failure`), "unavailable")
		if first.Load() != 1 || second.Load() != 1 {
			t.Fatalf("calls %d %d", first.Load(), second.Load())
		}
	})
}

func TestRetainedTopLevelAwaitBlocks(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		h.exec(t, `let total = 0;`)
		code := `{ const amount = await tools.value({}); total += amount; inspect(amount); }`
		for _, amount := range []float64{2, 3} {
			result := h.exec(t, code, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return amount, nil }))
			if !reflect.DeepEqual(texts(result), []string{formatJSNumber(amount) + "\n"}) {
				t.Fatalf("%q %+v", texts(result), result.Error)
			}
		}
		valueIs(t, h.exec(t, `({ total, local: typeof amount })`), map[string]any{"total": 5.0, "local": "undefined"})
	})
}

func TestRetainedErrorDescriptorThroughSavedBinding(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		fail := func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, errors.New("rejected") }
		descriptor := func(class *ptcruntime.PtcBindingErrorClass) runOption {
			return func(request *ptcruntime.PtcRunRequest) {
				request.Bindings = []ptcruntime.PtcBindingNamespace{{Global: "tools", Functions: map[string]ptcruntime.PtcBindingFunction{"value": fail}, ErrorClass: class}}
			}
		}
		first := descriptor(&ptcruntime.PtcBindingErrorClass{Name: "FirstError", MemberNameProperty: "firstMember"})
		second := descriptor(&ptcruntime.PtcBindingErrorClass{Name: "SecondError", MemberNameProperty: "secondMember"})
		h.exec(t, `const saved = tools.value; const initialClass = FirstError;`, first)
		valueIs(t, h.exec(t, `FirstError === initialClass`, first), true)
		valueIs(t, h.exec(t, `
      let observed;
      try { await saved({}) } catch (error) {
        observed = { name: error.name, member: error.secondMember, first: 'firstMember' in error,
          current: error instanceof SecondError, previous: error instanceof initialClass };
      }
      observed
    `, second), map[string]any{"name": "SecondError", "member": "value", "first": false, "current": true, "previous": false})
		valueIs(t, h.exec(t, `
      let plain;
      try { await saved({}) } catch (error) { plain = { name: error.name, member: 'secondMember' in error }; }
      plain
    `, descriptor(nil)), map[string]any{"name": "Error", "member": false})
	})
}

func TestRetainedLateCallbackBinding(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		var called atomic.Int32
		options := withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			called.Add(1)
			return 42.0, nil
		})
		h.exec(t, `let retained = 17; let trigger; const late = {}; const expired = new Promise(resolve => { trigger = resolve }); void expired.then(async () => { try { await tools.value({}) } catch (error) { late.rejection = error.message } });`, options)
		valueIs(t, h.exec(t, `trigger(); await new Promise(resolve => setImmediate(resolve)); late.rejection`, options), "PTC evaluation ended")
		if called.Load() != 0 {
			t.Fatal("late binding call reached the host")
		}
		valueIs(t, h.exec(t, `({ retained, answer: await tools.value({}) })`, options), map[string]any{"retained": 17.0, "answer": 42.0})
		if called.Load() != 1 {
			t.Fatal("binding call count")
		}
	})
}

func TestRetainedInheritedChildOutput(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		child := `process.stdout.write("stdout marker"); process.stderr.write("stderr marker")`
		result := h.exec(t, `let retained = 17; const child = await import("node:child_process"); child.execFileSync(process.execPath, ["-e", `+string(marshalJS(child))+`], { stdio: "inherit" }); retained`)
		valueIs(t, result, 17.0)
		joined := strings.Join(texts(result), "")
		if !strings.Contains(joined, "stdout marker") || !strings.Contains(joined, "stderr marker") {
			t.Fatalf("%q", joined)
		}
		valueIs(t, h.exec(t, `retained`), 17.0)
	})
}

func TestRetainedProcessExit(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		result := h.exec(t, `const nativeFs = await import("node:fs"); nativeFs.writeSync(2, "fatal fixture"); process.exit(7)`)
		if result.Error == nil || result.Error.Kind != "worker-exit" || !strings.Contains(result.Error.Message, "7") || !strings.Contains(result.Error.Message, "fatal fixture") {
			t.Fatalf("%+v", result.Error)
		}
		if !strings.Contains(strings.Join(texts(result), ""), "fatal fixture") {
			t.Fatalf("%q", texts(result))
		}
		valueIs(t, h.exec(t, `42`), 42.0)
	})
}

func TestRetainedIsolatesOwners(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		if result := h.exec(t, `let privateValue = 7;`); result.Error != nil {
			t.Fatal(result.Error)
		}
		valueIs(t, h.exec(t, `typeof privateValue`, withOwner(new(int))), "undefined")
		temporary := withOwner(nil)
		if result := h.exec(t, `let temporary = 8;`, temporary); result.Error != nil {
			t.Fatal(result.Error)
		}
		valueIs(t, h.exec(t, `typeof temporary`, func(request *ptcruntime.PtcRunRequest) { request.StateOwner = nil }), "undefined")
		valueIs(t, h.exec(t, `privateValue`), 7.0)
	})
}

func TestRetainedReleaseReportsMissingVariables(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		h.exec(t, `let app = { ready: true };`)
		_ = h.runtime.Release(context.Background(), h.owner)
		missing := h.exec(t, `app.ready`)
		if missing.Error == nil || missing.Error.Kind != "exception" || !strings.Contains(missing.Error.Message, "app is not defined") {
			t.Fatalf("%+v", missing.Error)
		}
		valueIs(t, h.exec(t, `let app = { ready: true }; app.ready`), true)
		_ = h.runtime.Release(context.Background(), h.owner)
		_ = h.runtime.Release(context.Background(), h.owner)
	})
}

func TestRetainedMutationsBeforeException(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		h.exec(t, `let count = 0;`)
		if result := h.exec(t, `count++; throw new Error("expected failure")`); result.Error == nil || !strings.Contains(result.Error.Message, "expected failure") {
			t.Fatalf("%+v", result.Error)
		}
		valueIs(t, h.exec(t, `count`), 1.0)
		if result := h.exec(t, `const =`); result.Error == nil || result.Error.Kind != "exception" {
			t.Fatalf("%+v", result.Error)
		}
		if result := h.exec(t, `() => count`); result.Error == nil || result.Error.Kind != "invalid-output" {
			t.Fatalf("%+v", result.Error)
		}
		valueIs(t, h.exec(t, `count`), 1.0)
	})
}

func TestRetainedCancelDuringToolWait(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		entered := make(chan struct{})
		signal, cancel := context.WithCancel(context.Background())
		done := make(chan ptcruntime.PtcRunResult, 1)
		hold := make(chan struct{})
		var holdOnce sync.Once
		release := func() { holdOnce.Do(func() { close(hold) }) }
		t.Cleanup(release)
		go func() {
			// DSH aborts before the binding's result is delivered by microtask
			// order. Go goroutines need the binding to hold until the abort has
			// settled the run: a result delivered first would let the script
			// reach `while (true) {}`, which only a hard stop can end.
			done <- h.exec(t, `let app = {}; await tools.value({}); while (true) {}`, withSignal(signal), withBindings(func(ctx context.Context, _ any) (ptcruntime.PtcJsonValue, error) {
				close(entered)
				<-ctx.Done()
				<-hold
				return nil, nil
			}))
		}()
		<-entered
		cancel()
		var result ptcruntime.PtcRunResult
		select {
		case result = <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("the abort never settled the run while its binding was pending")
		}
		release()
		if result.Error == nil || result.Error.Kind != "abort" {
			t.Fatalf("%+v", result.Error)
		}
		valueIs(t, h.exec(t, `typeof app`), "object")
	})
}

func TestRetainedCooperativeStopPreservesState(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		for _, action := range []string{"timeout", "abort"} {
			h := setupRetained(t, mode, nil)
			h.exec(t, `var kept = { count: 1 }; var alias = kept; var effects = [];`)
			entered := make(chan struct{})
			block := make(chan struct{})
			signal, cancel := context.WithCancel(context.Background())
			options := []runOption{withSignal(signal), withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				close(entered)
				<-block
				return nil, nil
			})}
			if action == "timeout" {
				options = append(options, withTimeout(200))
			} else {
				options = append(options, withoutTimeout())
			}
			done := make(chan ptcruntime.PtcRunResult, 1)
			go func() { done <- h.exec(t, `kept.count++; inspect("before stop"); await tools.value({})`, options...) }()
			<-entered
			if action == "abort" {
				cancel()
			}
			result := <-done
			close(block)
			cancel()
			if !reflect.DeepEqual(texts(result), []string{"before stop\n"}) || result.Error == nil || result.Error.Kind != action || !strings.Contains(result.Error.Message, "retained variables were preserved") {
				t.Fatalf("%s: %q %+v", action, texts(result), result.Error)
			}
			valueIs(t, h.exec(t, `({ count: kept.count, same: kept === alias, effects })`), map[string]any{"count": 2.0, "same": true, "effects": []any{}})
		}
	})
}

func TestRetainedUnacknowledgedStopClearsState(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		for _, action := range []string{"timeout", "abort"} {
			h := setupRetained(t, mode, map[string]any{"stopGraceMs": 50})
			h.exec(t, `var kept = 42; var fs = await import("node:fs");`)
			signal, cancel := context.WithCancel(context.Background())
			options := []runOption{withSignal(signal), withoutTimeout()}
			if action == "timeout" {
				options = []runOption{withSignal(signal), withTimeout(1000)}
			}
			done := make(chan ptcruntime.PtcRunResult, 1)
			go func() {
				done <- h.exec(t, `inspect("before stop"); fs.writeFileSync("entered-loop", "ready"); while (true) {}`, options...)
			}()
			waitFor(t, fileIs(filepath.Join(h.cwd, "entered-loop"), "ready"))
			if action == "abort" {
				// The program sent its log before writing the file. DSH's single
				// event loop consumes that IPC data before its file poll's timer
				// fires; Go reads the control channel on its own goroutine, so
				// give it the same head start (output arriving after the stop
				// is rightly discarded — RejectsQueuedActivityAfterRevocation).
				time.Sleep(100 * time.Millisecond)
				cancel()
			}
			result := <-done
			cancel()
			if !reflect.DeepEqual(texts(result), []string{"before stop\n"}) || result.Error == nil || result.Error.Kind != action || !strings.Contains(result.Error.Message, "retained variables were cleared") {
				t.Fatalf("%s: %q %+v", action, texts(result), result.Error)
			}
			valueIs(t, h.exec(t, `typeof kept`), "undefined")
			_ = os.Remove(filepath.Join(h.cwd, "entered-loop"))
		}
	})
}

func TestRetainedOverlappingRuns(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		entered := make(chan struct{})
		proceed := make(chan struct{})
		done := make(chan ptcruntime.PtcRunResult, 1)
		go func() {
			done <- h.exec(t, `await tools.value({})`, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				close(entered)
				<-proceed
				return nil, nil
			}))
		}()
		<-entered
		for _, program := range []string{"1", "const ="} {
			_, err := h.try(program)
			var conflict *ptcruntime.PtcRuntimeError
			if !errors.As(err, &conflict) || conflict.Code != ptcruntime.PTC_RUNTIME_CONFLICT || !strings.Contains(err.Error(), "concurrent runs") {
				t.Fatalf("%s: %v", program, err)
			}
		}
		valueIs(t, h.exec(t, `2`, withOwner(new(int))), 2.0)
		close(proceed)
		if result := <-done; result.Error != nil || !result.HasValue || result.Value != nil {
			t.Fatalf("%+v", result)
		}
	})
}

func TestRetainedPluginUnload(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		entered := make(chan struct{})
		done := make(chan ptcruntime.PtcRunResult, 1)
		go func() {
			done <- h.exec(t, `await tools.value({}); await new Promise(() => {})`, withBindings(func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				close(entered)
				return nil, nil
			}))
		}()
		<-entered
		if err := h.fiber.Dispose(); err != nil {
			t.Fatal(err)
		}
		if result := <-done; result.Error == nil || result.Error.Kind != "abort" {
			t.Fatalf("%+v", result.Error)
		}
		if _, ok := cordis.Get(h.mounted.root, ptcruntime.Key); ok {
			t.Fatal("service still provided")
		}
		if _, err := h.runtime.Resolve(ptcruntime.PtcRunRequest{Program: "1"}); err == nil || !strings.Contains(err.Error(), "after disposal") {
			t.Fatal(err)
		}
	})
}

func TestRetainedResolvesAndValidatesBeforeStarting(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		if h.runtime.SandboxMode() != sandbox.ModeDangerFullAccess || h.runtime.ProgramFormat() != mode.format || h.runtime.Timeout().DefaultMs != 120_000 {
			t.Fatal("provider facts")
		}
		cwd, _ := os.Getwd()
		spec, err := h.runtime.Resolve(ptcruntime.PtcRunRequest{Program: "1", SandboxPolicy: &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: cwd}})
		if err != nil || spec.SandboxPolicy.Mode != sandbox.ModeReadOnly {
			t.Fatal(err)
		}
		if _, err := h.runtime.Resolve(ptcruntime.PtcRunRequest{Program: "1", Cwd: "relative"}); err == nil || !strings.Contains(err.Error(), "absolute") {
			t.Fatal(err)
		}
		if _, err := h.try("1", func(request *ptcruntime.PtcRunRequest) {
			request.Bindings = []ptcruntime.PtcBindingNamespace{{Global: "console"}}
		}); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatal(err)
		}
		aborted, cancel := context.WithCancel(context.Background())
		cancel()
		if result := h.exec(t, `1`, withSignal(aborted)); result.Error == nil || result.Error.Kind != "abort" {
			t.Fatalf("%+v", result.Error)
		}
		valueIs(t, h.exec(t, `42`, withoutTimeout()), 42.0)
	})
}

func TestRetainedOversizedTerminalOutput(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		for program, kind := range map[string]string{`throw new Error("long diagnostic ".repeat(1000))`: "exception", `"large completion".repeat(1000)`: "output-limit"} {
			h := setupRetained(t, mode, map[string]any{"maxOutputBytes": 100})
			h.exec(t, `let retained = true;`)
			result := h.exec(t, program)
			if result.Error == nil || result.Error.Kind != kind || len(marshalJS(texts(result)))+len(marshalJS(result.Error.Message)) > 100 {
				t.Fatalf("%+v", result)
			}
			valueIs(t, h.exec(t, `typeof retained`), "boolean")
		}
		h := setupRetained(t, mode, map[string]any{"maxOutputBytes": 32})
		h.exec(t, `let retained = true;`)
		result := h.exec(t, `const =`)
		if result.Error == nil || result.Error.Kind != "exception" || !result.OutputTruncated || len(marshalJS(texts(result)))+len(marshalJS(result.Error.Message)) > 32 {
			t.Fatalf("%+v", result)
		}
		valueIs(t, h.exec(t, `typeof retained`), "boolean")
		bounded := setupRetained(t, mode, map[string]any{"maxOutputBytes": 100})
		if result := bounded.exec(t, `let retained = true; inspect("x".repeat(1000))`); !result.OutputTruncated {
			t.Fatalf("%+v", result)
		}
		valueIs(t, bounded.exec(t, `typeof retained`), "boolean")
	})
}

func TestRetainedPolicyConflict(t *testing.T) {
	forEachRetained(t, func(t *testing.T, mode retainedMode) {
		h := setupRetained(t, mode, nil)
		h.exec(t, `let kept = 1;`)
		_, err := h.try(`kept`, func(request *ptcruntime.PtcRunRequest) {
			request.SandboxPolicy = &sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: h.cwd}
		})
		var conflict *ptcruntime.PtcRuntimeError
		if !errors.As(err, &conflict) || conflict.Code != ptcruntime.PTC_RUNTIME_CONFLICT {
			t.Fatalf("%v", err)
		}
		valueIs(t, h.exec(t, `kept`), 1.0)
	})
}
