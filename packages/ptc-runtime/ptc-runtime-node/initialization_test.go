// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/initialization.spec.ts:
// environment initialization runs once per retained environment, its output
// and completion are handled like program output, and registration,
// replacement and removal follow the runtime lifecycle.

package ptcruntimenode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// initHarness is the initialization spec's setup: persistent in-memory
// execution with function-scoped REPL statements off, one state owner, and an
// optional registered initializer.
type initHarness struct {
	*mounted
	cwd    string
	owner  any
	remove func(context.Context) error
}

func setupInitialization(t *testing.T, config map[string]any, initialization string) *initHarness {
	t.Helper()
	requireNode(t)
	_, cwd := tempWorkspace(t)
	merged := map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}
	for key, value := range config {
		merged[key] = value
	}
	mounted := mountConfiguredRuntime(t, merged, policyConfig{workspaceRoot: cwd})
	// A zero-size owner would share an address with every other zero-size
	// allocation, so state owners are distinct non-zero values.
	h := &initHarness{mounted: mounted, cwd: cwd, owner: new(int)}
	if initialization != "" {
		remove, err := mounted.runtime.RegisterEnvironmentInitializer(initialization)
		if err != nil {
			t.Fatalf("register: %v", err)
		}
		h.remove = remove
		t.Cleanup(func() { _ = remove(context.Background()) })
	}
	return h
}

func bindingFunctions(names map[string]ptcruntime.PtcBindingFunction) runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.Bindings = tools(names) }
}

func withoutOwner() runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.StateOwner = nil }
}

func withCwd(cwd string) runOption {
	return func(request *ptcruntime.PtcRunRequest) { request.Cwd = cwd }
}

func (h *initHarness) exec(t *testing.T, program string, options ...runOption) (ptcruntime.PtcRunResult, error) {
	t.Helper()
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

func (h *initHarness) mustExec(t *testing.T, program string, options ...runOption) ptcruntime.PtcRunResult {
	t.Helper()
	result, err := h.exec(t, program, options...)
	if err != nil {
		t.Fatalf("run %q: %v", program, err)
	}
	return result
}

func TestInitializationRunsOnceAndKeepsCurrentBindings(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.helper = { read: () => tools.value({}) }; inspect("initialized"); helper`)
	first := h.mustExec(t, `var saved = helper; await helper.read()`, bindingFunctions(map[string]ptcruntime.PtcBindingFunction{
		"value": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return "first", nil },
	}))
	if first.Error != nil || !reflect.DeepEqual(texts(first), []string{"initialized\n"}) || first.Value != "first" {
		t.Fatalf("%+v", first)
	}
	second := h.mustExec(t, `({ value: await helper.read(), same: saved === helper })`, bindingFunctions(map[string]ptcruntime.PtcBindingFunction{
		"value": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return "second", nil },
	}))
	if second.Error != nil || len(second.Output) != 0 || !reflect.DeepEqual(second.Value, map[string]any{"value": "second", "same": true}) {
		t.Fatalf("%+v", second)
	}
}

func TestInitializationTemporaryEnvironmentsAndRecreation(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.counter = { value: 0 }; counter`)
	increment := func(options ...runOption) float64 {
		t.Helper()
		result := h.mustExec(t, `++counter.value`, options...)
		if result.Error != nil || result.Value != 1.0 && result.Value != 2.0 {
			t.Fatalf("%+v", result)
		}
		value, _ := result.Value.(float64)
		return value
	}
	if value := increment(); value != 1 {
		t.Fatalf("owner %v", value)
	}
	if value := increment(); value != 2 {
		t.Fatalf("owner %v", value)
	}
	if value := increment(withOwner(new(int))); value != 1 {
		t.Fatalf("other owner %v", value)
	}
	if value := increment(withoutOwner()); value != 1 {
		t.Fatalf("temporary environment %v", value)
	}
	if value := increment(withoutOwner()); value != 1 {
		t.Fatalf("fresh temporary environment %v", value)
	}
	// The temporary runs released their own environments, so the owner's
	// counter still holds its value.
	valueIs(t, h.mustExec(t, `counter.value`), 2.0)
	if err := h.runtime.Release(context.Background(), h.owner); err != nil {
		t.Fatal(err)
	}
	if value := increment(); value != 1 {
		t.Fatalf("released environment %v", value)
	}
}

func TestInitializationOverwrittenGlobalsSurviveUntilRelease(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.helper = {}`)
	valueIs(t, h.mustExec(t, `globalThis.helper = undefined; typeof helper`), "undefined")
	valueIs(t, h.mustExec(t, `typeof helper`), "undefined")
	if err := h.runtime.Release(context.Background(), h.owner); err != nil {
		t.Fatal(err)
	}
	valueIs(t, h.mustExec(t, `typeof helper`), "object")
}

func TestInitializationDiscardsPartialStateAndRetries(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.partial = (globalThis.partial ?? 0) + 1; await tools.initialize({})`)
	var mu sync.Mutex
	initializations, programs := 0, 0
	names := map[string]ptcruntime.PtcBindingFunction{
		"initialize": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			mu.Lock()
			initializations++
			failed := initializations == 1
			mu.Unlock()
			if failed {
				return nil, errors.New("setup failed")
			}
			return nil, nil
		},
		"program": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			mu.Lock()
			programs++
			mu.Unlock()
			return nil, nil
		},
	}
	failed := h.mustExec(t, `await tools.program({})`, bindingFunctions(names))
	if failed.Error == nil || failed.Error.Kind != "exception" || !strings.Contains(failed.Error.Message, "retained variables were cleared") {
		t.Fatalf("%+v", failed.Error)
	}
	mu.Lock()
	if programs != 0 || initializations != 1 {
		t.Fatalf("programs %d initializations %d", programs, initializations)
	}
	mu.Unlock()
	// The next run starts a fresh environment: initialization retried from 0.
	valueIs(t, h.mustExec(t, `partial`, bindingFunctions(names)), 1.0)
	mu.Lock()
	if initializations != 2 {
		t.Fatalf("initializations %d", initializations)
	}
	mu.Unlock()
}

func TestInitializationKeepsEnvironmentAfterProgramThrows(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.helper = { count: 0 }`)
	failed := h.mustExec(t, `helper.count++; throw new Error("program failed")`)
	if failed.Error == nil || failed.Error.Kind != "exception" {
		t.Fatalf("%+v", failed.Error)
	}
	valueIs(t, h.mustExec(t, `helper.count`), 1.0)
}

func TestInitializationSourceLocations(t *testing.T) {
	h := setupInitialization(t, nil, "\n\n\nglobalThis.ready = true")
	failed := h.mustExec(t, `throw new Error("program failure")`)
	if failed.Error == nil || failed.Error.Kind != "exception" || !strings.Contains(failed.Error.Message, "ptc-repl:1:7") {
		t.Fatalf("%+v", failed.Error)
	}

	scoped := setupInitialization(t, map[string]any{"replScoped": true}, "\n\n\nglobalThis.ready = true")
	failed = scoped.mustExec(t, `throw new Error("program failure")`)
	if failed.Error == nil || failed.Error.Kind != "exception" ||
		!strings.Contains(failed.Error.Message, filepath.Join(scoped.cwd, ".ptc-repl-2.js")+":1:7") {
		t.Fatalf("%+v", failed.Error)
	}
}

func TestInitializationTimeoutAndAbortDiscardPartialState(t *testing.T) {
	for _, action := range []string{"timeout", "abort"} {
		action := action
		t.Run(action, func(t *testing.T) {
			h := setupInitialization(t, nil, `globalThis.partial = (globalThis.partial ?? 0) + 1; try { await tools.wait({}) } catch {}`)
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			programCalled := false
			var mu sync.Mutex
			names := map[string]ptcruntime.PtcBindingFunction{
				"wait": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					once.Do(func() { close(entered) })
					<-release
					return nil, nil
				},
				"program": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					mu.Lock()
					programCalled = true
					mu.Unlock()
					return nil, nil
				},
			}
			signal, cancel := context.WithCancel(context.Background())
			options := []runOption{bindingFunctions(names), withSignal(signal), withTimeout(600)}
			type outcome struct {
				result ptcruntime.PtcRunResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := h.exec(t, `await tools.program({})`, options...)
				done <- outcome{result, err}
			}()
			select {
			case <-entered:
			case settled := <-done:
				// The run ended before the program reached its first binding:
				// report that outcome instead of waiting on a fixture hook that
				// can no longer fire (a lost start would otherwise hang the
				// whole package instead of failing this assertion).
				close(release)
				cancel()
				t.Fatalf("the program never started: %v", settled.err)
			}
			if action == "abort" {
				cancel()
			}
			settled := <-done
			close(release)
			cancel()
			if settled.err != nil {
				t.Fatal(settled.err)
			}
			result := settled.result
			if result.Error == nil || result.Error.Kind != action || !strings.Contains(result.Error.Message, "retained variables were cleared") {
				t.Fatalf("%+v", result.Error)
			}
			mu.Lock()
			if programCalled {
				t.Fatal("the user program must not run while initialization is incomplete")
			}
			mu.Unlock()
			valueIs(t, h.mustExec(t, `partial`, bindingFunctions(map[string]ptcruntime.PtcBindingFunction{
				"wait": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, nil },
			})), 1.0)
		})
	}
}

func TestInitializationSharesOneElapsedDeadline(t *testing.T) {
	h := setupInitialization(t, nil, `await tools.initialize({}); globalThis.helper = 42`)
	names := map[string]ptcruntime.PtcBindingFunction{
		"initialize": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			time.Sleep(200 * time.Millisecond)
			return nil, nil
		},
		"program": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			// Initialization alone fits the budget; initialization plus this
			// wait does not, so the deadline must be shared.
			time.Sleep(1500 * time.Millisecond)
			return nil, nil
		},
	}
	result := h.mustExec(t, `await tools.program({})`, bindingFunctions(names), withTimeout(1000))
	if result.Error == nil || result.Error.Kind != "timeout" || !strings.Contains(result.Error.Message, "(1000ms)") ||
		!strings.Contains(result.Error.Message, "retained variables were preserved") {
		t.Fatalf("%+v", result.Error)
	}
	// The environment completed initialization, so its state survives the stop.
	valueIs(t, h.mustExec(t, `helper`), 42.0)
}

func TestInitializationSharesOutputAccounting(t *testing.T) {
	h := setupInitialization(t, map[string]any{"maxOutputBytes": 256}, `globalThis.resource = 42; inspect("x".repeat(120))`)
	result := h.mustExec(t, `inspect("y".repeat(120)); "z".repeat(50)`)
	// Initialization's line is charged once; the second line keeps only the
	// prefix the shared budget still admits, and the completion still crosses.
	if result.Error != nil || !result.OutputTruncated || len(result.Output) == 0 ||
		result.Output[0].Text != strings.Repeat("x", 120)+"\n" || result.Value != strings.Repeat("z", 50) {
		t.Fatalf("%+v", result)
	}
	// Initialization output is charged once; the state survives truncation.
	valueIs(t, h.mustExec(t, `resource`), 42.0)
}

func TestInitializationOutputExhaustionStillStartsTheProgram(t *testing.T) {
	h := setupInitialization(t, map[string]any{"maxOutputBytes": 256}, `var fs = await import("node:fs"); inspect("x".repeat(1000))`)
	result := h.mustExec(t, `fs.writeFileSync("program-started", "completed")`)
	if result.Error != nil || !result.OutputTruncated {
		t.Fatalf("%+v", result)
	}
	data, err := os.ReadFile(filepath.Join(h.cwd, "program-started"))
	if err != nil || string(data) != "completed" {
		t.Fatalf("%q %v", data, err)
	}
}

func TestInitializationCompletionIsNotTraversed(t *testing.T) {
	for _, initialization := range []string{
		`globalThis.cycle = {}; cycle.self = cycle; cycle`,
		`({ get bad() { throw new Error("must not inspect") } })`,
		`({ get then() { throw new Error("must not adopt") } })`,
		`new Promise(() => {})`,
	} {
		initialization := initialization
		t.Run(initialization[:12], func(t *testing.T) {
			h := setupInitialization(t, nil, initialization)
			result := h.mustExec(t, `42`)
			if result.Error != nil || result.Value != 42.0 || len(result.Output) != 0 {
				t.Fatalf("%+v", result)
			}
		})
	}
}

func TestInitializationRegistrationLifecycle(t *testing.T) {
	h := setupInitialization(t, nil, "")
	if _, err := h.runtime.RegisterEnvironmentInitializer(`const =`); err == nil {
		t.Fatal("malformed initialization")
	}
	remove, err := h.runtime.RegisterEnvironmentInitializer(`globalThis.helper = 42`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.RegisterEnvironmentInitializer(``); err == nil || err.Error() != "ptc-runtime-node: environment initializer is already registered" {
		t.Fatalf("duplicate: %v", err)
	}
	valueIs(t, h.mustExec(t, `helper`), 42.0)
	if err := remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.RegisterEnvironmentInitializer(``); err == nil || err.Error() != "ptc-runtime-node: register initialization before the first run" {
		t.Fatalf("late: %v", err)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.RegisterEnvironmentInitializer(``); err == nil || err.Error() != "ptc-runtime-node: initialization registration after disposal" {
		t.Fatalf("disposed: %v", err)
	}
}

func TestInitializationOldDisposerKeepsNewRegistration(t *testing.T) {
	h := setupInitialization(t, nil, "")
	first, err := h.runtime.RegisterEnvironmentInitializer(`globalThis.value = 1`)
	if err != nil {
		t.Fatal(err)
	}
	if err := first(context.Background()); err != nil {
		t.Fatal(err)
	}
	second, err := h.runtime.RegisterEnvironmentInitializer(`globalThis.value = 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second(context.Background()) }()
	// The stale disposer must not remove the newer registration.
	if err := first(context.Background()); err != nil {
		t.Fatal(err)
	}
	valueIs(t, h.mustExec(t, `value`), 2.0)
}

func TestInitializationRemovalCancelsAndClears(t *testing.T) {
	h := setupInitialization(t, nil, `globalThis.helper = 42; var fs = await import("node:fs")`)
	valueIs(t, h.mustExec(t, `helper`), 42.0)
	type outcome struct {
		result ptcruntime.PtcRunResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := h.exec(t, `fs.writeFileSync("entered-loop", "ready"); while (true) {}`, withoutTimeout())
		done <- outcome{result, err}
	}()
	waitFor(t, fileIs(filepath.Join(h.cwd, "entered-loop"), "ready"))
	// Removal cancels the active evaluation and waits for its environment.
	if err := h.remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if settled := <-done; settled.err != nil || settled.result.Error == nil || settled.result.Error.Kind != "abort" {
		t.Fatalf("%+v %+v", settled.result.Error, settled.err)
	}
	// Removal is idempotent.
	if err := h.remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The removed initializer no longer runs: a new environment has no helper.
	valueIs(t, h.mustExec(t, `typeof helper`), "undefined")
	_ = os.Remove(filepath.Join(h.cwd, "entered-loop"))
}

func TestInitializerRequiresPersistentInMemoryConfiguration(t *testing.T) {
	for _, config := range []map[string]any{
		{"executionMode": ExecutionPerCall},
		{"executionMode": ExecutionVMScript, "scriptPersistence": false},
		{"executionMode": ExecutionVMScript, "scriptPersistence": true},
	} {
		requireNode(t)
		mounted := mountConfiguredRuntime(t, config, policyConfig{})
		if _, err := mounted.runtime.RegisterEnvironmentInitializer(""); err == nil || err.Error() != "ptc-runtime-node: initialization requires persistent-in-memory execution" {
			t.Fatalf("%v: %v", config, err)
		}
	}
}
