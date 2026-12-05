// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/host-failures.spec.ts:
// provider admission, sandbox and bootstrap failures, hostile or broken
// control traffic, output overflow beside results, and process failures —
// all driven through the scripted child (fake_child_test.go).

package ptcruntimenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// hostRequest is the specs' default resolved program.
func hostRequest() ptcruntime.PtcRunRequest {
	return ptcruntime.PtcRunRequest{Program: "return 1"}
}

// hostSetup mounts a scripted child under the given policy mode.
func hostSetup(t *testing.T, config map[string]any, mode sandbox.SandboxMode) *fakeChild {
	t.Helper()
	_, cwd := tempWorkspace(t)
	return mountFakeChild(t, config, policyConfig{mode: mode, workspaceRoot: cwd})
}

func policyCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	code, _ := dsherror.CodeOf(err)
	return code
}

// partialConfinement is the spec's partial-enforcement wrap.
func partialConfinement(argv []string) sandbox.ConfinedArgv {
	return sandbox.ConfinedArgv{
		Argv: append([]string{}, argv...), Enforcement: "partial",
		DenialSignatures:   []string{"EACCES"},
		RunnerFailureRules: []sandbox.RunnerFailureRule{{FatalSignatures: []string{"sandbox-fatal:"}}},
	}
}

func TestHostFailuresReportDeploymentModeAndRejectUnresolvedInputs(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeReadOnly)
	if got := h.runtime.SandboxMode(); got != sandbox.ModeReadOnly {
		t.Fatalf("sandbox mode: %q", got)
	}
	relative := hostRequest()
	relative.Cwd = "relative"
	if _, err := h.runtime.Resolve(relative); err == nil || !strings.Contains(err.Error(), "cwd must be absolute") ||
		policyCode(t, err) != ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT {
		t.Fatalf("relative cwd: %v", err)
	}
	unresolved := hostRequest()
	unresolved.Cwd = workspaceOf(t)
	if _, err := h.runtime.Run(ptcruntime.PtcRunSpec{PtcRunRequest: unresolved}); err == nil ||
		!strings.Contains(err.Error(), "resolved sandbox policy") || policyCode(t, err) != ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT {
		t.Fatalf("unresolved policy: %v", err)
	}
	spec, err := h.runtime.Resolve(hostRequest())
	if err != nil {
		t.Fatal(err)
	}
	infinite := spec
	infinite.TimeoutMs = ms(math.Inf(1))
	if _, err := h.runtime.Run(infinite); err == nil || !strings.Contains(err.Error(), "resolved cwd and timeout") ||
		policyCode(t, err) != ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT {
		t.Fatalf("infinite timeout: %v", err)
	}
	if h.spawnCalls() != 0 {
		t.Fatal("spawned before validation")
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Resolve(hostRequest()); err == nil || !strings.Contains(err.Error(), "resolve after disposal") ||
		policyCode(t, err) != ptcruntime.PTC_RUNTIME_UNAVAILABLE {
		t.Fatalf("resolve after disposal: %v", err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "run after disposal") ||
		policyCode(t, err) != ptcruntime.PTC_RUNTIME_UNAVAILABLE {
		t.Fatalf("run after disposal: %v", err)
	}
}

func TestHostFailuresReportAnUnavailableSandboxBeforeSpawning(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeReadOnly)
	h.sandbox.OnConfine(func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{}, sandbox.NewSandboxUnavailableError(sandbox.ModeReadOnly, "")
	})
	result := h.start(hostRequest())
	requireFailure(t, result, "sandbox-unavailable")
	if h.spawnCalls() != 0 {
		t.Fatal("spawned without a usable sandbox")
	}
}

func TestHostFailuresKeepPartialEnforcementSeparateFromASuccessfulProgram(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeReadOnly)
	h.sandbox.OnConfine(func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return partialConfinement(argv), nil
	})
	h.onBoot(func() { h.complete(map[string]any{"value": wireValue(42)}) })
	result := h.start(hostRequest())
	if result.Error != nil || len(result.Output) != 0 || result.Value != 42.0 {
		t.Fatalf("%+v", result)
	}
	if result.Sandbox == nil || result.Sandbox.Mode != sandbox.ModeReadOnly || result.Sandbox.Denied ||
		result.Sandbox.Enforcement != "partial" {
		t.Fatalf("sandbox: %+v", result.Sandbox)
	}
}

func TestHostFailuresUseOnlyTheSelectedDenialDialect(t *testing.T) {
	cases := []struct {
		message string
		denied  bool
	}{{"EACCES: blocked", true}, {"EPERM: unrelated dialect", false}}
	for _, entry := range cases {
		entry := entry
		t.Run(entry.message, func(t *testing.T) {
			h := hostSetup(t, nil, sandbox.ModeReadOnly)
			h.sandbox.OnConfine(func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				return partialConfinement(argv), nil
			})
			h.onBoot(func() {
				h.complete(map[string]any{"error": map[string]any{"kind": "exception", "message": entry.message}})
			})
			result := h.start(hostRequest())
			failure := requireFailure(t, result, "exception")
			if failure.Message != entry.message {
				t.Fatalf("%q", failure.Message)
			}
			if result.Sandbox == nil || result.Sandbox.Denied != entry.denied || result.Sandbox.Enforcement != "partial" {
				t.Fatalf("sandbox: %+v", result.Sandbox)
			}
		})
	}
}

func TestHostFailuresDistinguishFatalSandboxStartupOutput(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeReadOnly)
	h.sandbox.OnConfine(func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return partialConfinement(argv), nil
	})
	h.onBoot(func() {
		h.writeStderr("sandbox-fatal: runner could not initialize")
		h.endStdout("")
		h.endStderr("")
		h.resolveExit(1, "")
	})
	result := h.start(hostRequest())
	requireFailure(t, result, "sandbox-unavailable")
	if result.Sandbox == nil || result.Sandbox.Denied {
		t.Fatalf("sandbox: %+v", result.Sandbox)
	}
}

func TestHostFailuresReportUnmappableBootstrapAssets(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.files.OnMapPath(func(string) (string, bool) { return "", false })
	result := h.start(hostRequest())
	requireFailureContaining(t, result, "worker-exit", "bootstrap is unavailable")
	if h.spawnCalls() != 0 {
		t.Fatal("spawned without a mappable bootstrap")
	}
}

func TestHostFailuresCleanUpAProviderWithoutTheRequestedControlPipe(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		return h.handleWithoutControl(), nil
	})
	result := h.start(hostRequest())
	requireFailureContaining(t, result, "worker-exit", "did not supply the requested control")
	if h.terminateCalls() != 1 || h.waitCalls() != 1 {
		t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
	}
}

func TestHostFailuresReportAnExecutableLookupFailureWithoutAllocatingAProcess(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.mockResolveExecutable(func(context.Context) (string, error) { return "", errors.New("Node executable missing") })
	result := h.start(hostRequest())
	requireFailureContaining(t, result, "worker-exit", "Node executable missing")
	if h.spawnCalls() != 0 {
		t.Fatal("spawned after a failed executable lookup")
	}
}

func TestHostFailuresHonorAnAlreadyAbortedRunBeforeExecutableLookup(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	aborted, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("already stopped"))
	request := hostRequest()
	request.Signal = aborted
	result := h.start(request, noInitialFrame)
	failure := requireFailure(t, result, "abort")
	if failure.Message != "already stopped" {
		t.Fatalf("%q", failure.Message)
	}
	if h.proc.ResolveCalls() != 0 {
		t.Fatal("looked up an executable for an aborted run")
	}
}

func TestHostFailuresKeepANullDeadlineRunActiveUntilCancellation(t *testing.T) {
	h := hostSetup(t, map[string]any{"timeoutMs": 20, "maxTimeoutMs": 40}, sandbox.ModeDangerFullAccess)
	booted := make(chan struct{})
	h.onBoot(func() { close(booted) })
	controller, cancel := context.WithCancelCause(context.Background())
	request := hostRequest()
	request.NoTimeout = true
	request.Signal = controller
	pending := h.begin(request)
	waitBooted(t, booted)
	time.Sleep(60 * time.Millisecond)
	select {
	case outcome := <-pending:
		t.Fatalf("settled before cancellation: %+v", outcome.result)
	default:
	}
	if h.terminateCalls() != 0 {
		t.Fatal("terminated an unlimited run")
	}
	cancel(errors.New("stop unlimited run"))
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	failure := requireFailure(t, outcome.result, "abort")
	if failure.Message != "stop unlimited run" {
		t.Fatalf("%q", failure.Message)
	}
	if h.terminateCalls() != 1 || h.waitCalls() != 1 {
		t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
	}
}

func TestHostFailuresDoNotLaunchAfterCancellationRacesLookupCompletion(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	controller, cancel := context.WithCancelCause(context.Background())
	h.mockResolveExecutable(func(ctx context.Context) (string, error) {
		cancel(errors.New("lookup canceled"))
		// Node aborts listeners synchronously; in Go the abort reaches the
		// worker on its own goroutine, so wait for it before resolving.
		<-ctx.Done()
		return "/fake/node", nil
	})
	request := hostRequest()
	request.Signal = controller
	result := h.start(request, noInitialFrame)
	requireFailure(t, result, "abort")
	if h.spawnCalls() != 0 {
		t.Fatal("spawned after cancellation")
	}
}

func TestHostFailuresDoNotLaunchWhenConfinementResolvesAfterCancellation(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeReadOnly)
	entered := make(chan context.Context, 1)
	h.sandbox.OnConfine(func(ctx context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		entered <- ctx
		// Confinement resolves only after the cancellation it observed.
		<-ctx.Done()
		if ctx.Err() == nil {
			t.Error("confinement resolved before cancellation")
		}
		return partialConfinement(argv), nil
	})
	controller, cancel := context.WithCancelCause(context.Background())
	request := hostRequest()
	request.Signal = controller
	pending := h.begin(request, noInitialFrame)
	confinementContext := <-entered
	if confinementContext.Err() != nil {
		t.Fatal("confinement context was already aborted")
	}
	cancel(errors.New("confinement cancelled"))
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	failure := requireFailure(t, outcome.result, "abort")
	if failure.Message != "confinement cancelled" {
		t.Fatalf("%q", failure.Message)
	}
	if h.spawnCalls() != 0 {
		t.Fatal("spawned after cancellation")
	}
}

func TestHostFailuresReportEarlyControlEOFWithTheDirectProcessResult(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		go func() {
			// DSH resolves the process outcome before the close event terminates the range.
			h.resolveExit(7, "")
			h.endControl()
		}()
		return h.handle, nil
	})
	result := h.start(hostRequest(), noInitialFrame)
	failure := requireFailure(t, result, "worker-exit")
	if failure.Message != "Node process exited (7, signal null)" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresReportStartupTransportLossWhenTheOutcomeRejects(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	observed := make(chan struct{})
	var once sync.Once
	h.onTerminate(func() {
		once.Do(func() { close(observed) })
		_ = h.stdout().finish(nil)
		_ = h.stderr().finish(nil)
	})
	h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		go func() {
			h.failControl(errors.New("control transport closed"))
			// The transport failure reaches the worker before the outcome rejects.
			<-observed
			h.rejectExit(errors.New("runner connection broken"))
		}()
		return h.handle, nil
	})
	result := h.start(hostRequest(), noInitialFrame)
	failure := requireFailure(t, result, "worker-exit")
	if failure.Message != "runner connection broken; control channel failed: control transport closed" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresReportControlLossAndAwaitProcessCleanup(t *testing.T) {
	configs := []map[string]any{
		{},
		{"executionMode": ExecutionPersistentInMemory, "replScoped": false},
		{"executionMode": ExecutionPersistentInMemory, "replScoped": true},
		{"executionMode": ExecutionVMScript},
		{"executionMode": ExecutionVMScript, "scriptPersistence": true},
	}
	for _, config := range configs {
		config := config
		t.Run(modeLabel(config), func(t *testing.T) {
			h := mountFakeChild(t, config, policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
			cleaning := make(chan struct{})
			cleaned := make(chan struct{})
			var cleanOnce, releaseOnce sync.Once
			h.onWaitForExit(func() (bool, error) {
				cleanOnce.Do(func() {
					close(cleaning)
					<-cleaned
				})
				return true, nil
			})
			h.onBoot(func() { h.failControl(errors.New("control transport closed")) })
			// The retained evaluators reject a top-level `return`.
			request := ptcruntime.PtcRunRequest{Program: "1", StateOwner: &struct{ name string }{"owner"}}
			pending := h.begin(request)
			<-cleaning
			if !h.controlDestroyed() {
				t.Fatal("control stream was not closed")
			}
			select {
			case outcome := <-pending:
				t.Fatalf("settled before process cleanup: %+v", outcome.result)
			default:
			}
			releaseOnce.Do(func() { close(cleaned) })
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			failure := requireFailure(t, outcome.result, "worker-exit")
			want := "Node process exited (0, signal null); control channel failed: control transport closed"
			if h.runtime.RetainsState() {
				want += "; retained variables were cleared"
			}
			if failure.Message != want {
				t.Fatalf("%q", failure.Message)
			}
		})
	}
}

// modeLabel names one configuration for a subtest.
func modeLabel(config map[string]any) string {
	mode, _ := config["executionMode"].(string)
	if mode == "" {
		mode = ExecutionPerCall
	}
	if scoped, ok := config["replScoped"].(bool); ok {
		mode += "+scoped=" + boolLabel(scoped)
	}
	if persistence, ok := config["scriptPersistence"].(bool); ok {
		mode += "+persistence=" + boolLabel(persistence)
	}
	return mode
}

func boolLabel(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func workspaceOf(t *testing.T) string {
	t.Helper()
	_, cwd := tempWorkspace(t)
	return cwd
}

var _ = sandboxpolicy.Key

func TestHostFailuresRejectALengthPrefixedFrameFromAnotherRelease(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	body := []byte(`{"type":"ready"}`)
	header := []byte{0, 0, 0, byte(len(body))}
	h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		go func() { h.pushControl(append(header, body...)) }()
		return h.handle, nil
	})
	result := h.start(hostRequest(), noInitialFrame)
	failure := requireFailure(t, result, "protocol")
	if failure.Message != "control message is not a JSON object; the Node bootstrap may be from another release" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresClassifyInvalidUTF8AsProtocolFailure(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.onBoot(func() { h.pushControl([]byte{0xFF, '\n'}) })
	requireFailure(t, h.start(hostRequest()), "protocol")
}

func TestHostFailuresRefuseIncompatibleBootstrapReadiness(t *testing.T) {
	variants := [][]any{
		{}, {0.0}, {3.0}, {4.0}, {PROGRAM_PROTOCOL_VERSION + 1}, {"1"},
	}
	for _, args := range variants {
		args := args
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
			result := h.start(hostRequest(), initialFrame{send: true, frame: map[string]any{"t": "q", "m": "ready", "a": args}})
			failure := requireFailure(t, result, "protocol")
			if failure.Message != "bootstrap protocol mismatch; upgrade launch.bootstrapPath with the host" {
				t.Fatalf("%q", failure.Message)
			}
			if h.countMessages("run") != 0 {
				t.Fatal("dispatched code after a protocol mismatch")
			}
			if h.terminateCalls() != 1 {
				t.Fatalf("terminate calls: %d", h.terminateCalls())
			}
		})
	}
}

func TestHostFailuresRefuseProgramTrafficBeforeReadiness(t *testing.T) {
	cases := []struct {
		frame   any
		message string
	}{
		{map[string]any{"t": "q", "m": "outputLimit", "a": []any{}}, "idle PTC output limit"},
		{invokeFrame(1, nil), "binding call arrived without an active PTC evaluation"},
	}
	for _, entry := range cases {
		entry := entry
		t.Run(entry.message, func(t *testing.T) {
			h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
			binding := func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				t.Error("binding invoked before readiness")
				return nil, nil
			}
			request := hostRequest()
			request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{"test": binding})
			result := h.start(request, initialFrame{send: true, frame: entry.frame})
			failure := requireFailure(t, result, "protocol")
			if failure.Message != entry.message {
				t.Fatalf("%q", failure.Message)
			}
			if h.countMessages("run") != 0 {
				t.Fatal("dispatched code before readiness")
			}
			if h.terminateCalls() != 1 {
				t.Fatalf("terminate calls: %d", h.terminateCalls())
			}
		})
	}
}

func TestHostFailuresRejectMalformedProgramTraffic(t *testing.T) {
	cases := []struct {
		frame   any
		message string
	}{
		{nil, "not a JSON object"},
		{map[string]any{"t": "q", "m": "ready", "a": []any{PROGRAM_PROTOCOL_VERSION}}, "duplicate program readiness"},
		{map[string]any{"t": "q", "m": "log", "a": []any{1}}, "invalid program log"},
		{map[string]any{"t": "q", "m": "invoke", "a": []any{nil, "test", []any{}}, "i": "call"}, "undeclared binding"},
		{map[string]any{"t": "q", "m": "invoke", "a": []any{"tools", "constructor", []any{}}, "i": "call"}, "undeclared binding"},
		{map[string]any{"t": "q", "m": "invoke", "a": []any{"tools", "test"}, "i": "call"}, "arguments must be lossless JSON"},
	}
	for _, entry := range cases {
		entry := entry
		t.Run(entry.message, func(t *testing.T) {
			h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
			binding := func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				t.Error("binding invoked by malformed traffic")
				return nil, nil
			}
			request := hostRequest()
			request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{"test": binding})
			h.onBoot(func() { h.emit(entry.frame) })
			result := h.start(request)
			failure := requireFailure(t, result, "protocol")
			requireContains(t, failure.Message, entry.message)
		})
	}
}

func TestHostFailuresAnswerUnknownMethodsWithoutFailingTheRun(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.onBoot(func() {
		h.emit(map[string]any{"t": "q", "i": "unknown", "m": "constructor", "a": []any{}})
		h.complete(map[string]any{"value": wireValue(42)})
	})
	result := h.start(hostRequest())
	if result.Error != nil || result.Value != 42.0 {
		t.Fatalf("%+v", result)
	}
	found := false
	for _, message := range h.messages() {
		object, ok := message.(map[string]any)
		if !ok || object["t"] != "s" || object["i"] != "unknown" {
			continue
		}
		envelope, _ := object["e"].(map[string]any)
		if envelope["message"] != `[birpc] function "constructor" not found` {
			t.Fatalf("%v", object)
		}
		found = true
	}
	if !found {
		t.Fatalf("no answer to the unknown method: %v", h.messages())
	}
}

func TestHostFailuresRejectMalformedRunResults(t *testing.T) {
	variants := []any{
		nil,
		map[string]any{"error": nil},
		map[string]any{"error": map[string]any{"kind": "exception", "message": 1}},
		map[string]any{"error": map[string]any{"kind": "timeout", "message": "forged"}},
	}
	for index, raw := range variants {
		raw := raw
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
			h.onBoot(func() { h.complete(raw) })
			requireFailure(t, h.start(hostRequest()), "protocol")
		})
	}
}

func TestHostFailuresBoundUnresolvedHostCalls(t *testing.T) {
	configs := []map[string]any{{"maxPendingCalls": 1}, {"maxMessageBytes": 512}}
	for _, config := range configs {
		config := config
		t.Run(modeLabel(config), func(t *testing.T) {
			h := hostSetup(t, config, sandbox.ModeDangerFullAccess)
			release := make(chan struct{})
			var calls atomic.Int32
			binding := func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				calls.Add(1)
				<-release
				return nil, nil
			}
			t.Cleanup(func() {
				select {
				case <-release:
				default:
					close(release)
				}
			})
			request := hostRequest()
			request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{"test": binding})
			h.onBoot(func() {
				h.emit(invokeFrame(1, strings.Repeat("a", 300)))
				h.emit(invokeFrame(2, strings.Repeat("b", 300)))
			})
			result := h.start(request)
			requireFailureContaining(t, result, "protocol", "pending binding calls exceed")
			if calls.Load() != 1 {
				t.Fatalf("binding calls: %d", calls.Load())
			}
			close(release)
		})
	}
}

func TestHostFailuresRejectAnUntransferableCompletion(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.onBoot(func() { h.complete(map[string]any{"value": map[string]any{"invalid": true}}) })
	requireFailure(t, h.start(hostRequest()), "invalid-output")
}

func TestHostFailuresReturnNonLosslessBindingResolutionsToTheProgram(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.receive(func(message any) {
		object, ok := message.(map[string]any)
		if !ok {
			return
		}
		if object["m"] == "run" {
			h.emit(invokeFrame(1, nil))
		}
		if object["t"] == "s" {
			h.complete(map[string]any{})
		}
	})
	request := hostRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return math.NaN(), nil },
	})
	result := h.start(request)
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	found := false
	for _, message := range h.messages() {
		if object, ok := message.(map[string]any); ok && object["t"] == "s" && object["i"] == "1" {
			envelope, _ := object["e"].(map[string]any)
			if envelope["message"] != "binding resolution must be lossless JSON" {
				t.Fatalf("%v", object)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no binding failure answered: %v", h.messages())
	}
}

func TestHostFailuresDoNotPublishALateBindingReply(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	release := make(chan struct{})
	request := hostRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { <-release; return nil, nil },
	})
	h.onBoot(func() {
		h.emit(invokeFrame(1, nil))
		h.complete(map[string]any{})
	})
	result := h.start(request)
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	close(release)
	waitUntil(t, "the control channel to close", h.controlDestroyed)
	for _, message := range h.messages() {
		if object, ok := message.(map[string]any); ok && object["t"] == "s" {
			t.Fatalf("published a late binding reply: %v", object)
		}
	}
}

func TestHostFailuresReportFailedManagedCleanupAfterASuccessfulProgram(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.onWaitForExit(func() (bool, error) { return false, errors.New("range cannot be observed") })
	h.onBoot(func() { h.complete(map[string]any{"value": wireValue(42)}) })
	result := h.start(hostRequest())
	failure := requireFailure(t, result, "worker-exit")
	if failure.Message != "managed process cleanup failed: range cannot be observed" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresFailWhenTheFrameBudgetCannotCarryBootstrapData(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxMessageBytes": 32}, sandbox.ModeDangerFullAccess)
	result := h.start(hostRequest())
	requireFailureContaining(t, result, "protocol", "control output exceeds 32 queued bytes")
}

func TestHostFailuresTurnAnOversizedBindingReplyIntoAProtocolFailure(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxMessageBytes": 256, "graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.onBoot(func() { h.emit(invokeFrame(1, nil)) })
	request := hostRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return strings.Repeat("x", 512), nil },
	})
	result := h.start(request)
	failure := requireFailure(t, result, "protocol")
	if failure.Message != "control output exceeds 256 queued bytes" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresKeepTheFailureAndDenialWhenOutputOverflowsBesideTheResult(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 64, "graceMs": 50}, sandbox.ModeReadOnly)
	h.sandbox.OnConfine(func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return partialConfinement(argv), nil
	})
	h.receive(func(message any) {
		object, ok := message.(map[string]any)
		if !ok || object["m"] != "run" {
			return
		}
		id, _ := object["i"].(string)
		// One read carries the overflowing log beside the terminal frame.
		log, _ := json.Marshal(map[string]any{"t": "q", "m": "log", "a": []any{strings.Repeat("x", 100)}})
		result, _ := json.Marshal(map[string]any{"t": "s", "i": id, "r": map[string]any{
			"error": map[string]any{"kind": "exception", "message": "EACCES: blocked"},
		}})
		h.pushControl(append(append(log, '\n'), append(result, '\n')...))
	})
	result := h.start(hostRequest())
	failure := requireFailure(t, result, "exception")
	if failure.Message != "EACCES: blocked" || !result.OutputTruncated {
		t.Fatalf("%+v %v", failure, result.OutputTruncated)
	}
	if result.Sandbox == nil || !result.Sandbox.Denied {
		t.Fatalf("sandbox: %+v", result.Sandbox)
	}
}

func TestHostFailuresRetainAdmittedLogsWhenTheProgramReportsItsOwnLimit(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.onBoot(func() {
		h.emit(map[string]any{"t": "q", "m": "log", "a": []any{"retained"}})
		h.complete(map[string]any{"error": map[string]any{"kind": "output-limit", "message": "child ledger exhausted"}})
	})
	result := h.start(hostRequest())
	requireFailure(t, result, "output-limit")
	if got := texts(result); !reflect.DeepEqual(got, []string{"retained"}) {
		t.Fatalf("%v", got)
	}
}

func TestHostFailuresBoundIncompleteRawOutputAfterCompletion(t *testing.T) {
	failures := []any{nil, map[string]any{"error": map[string]any{"kind": "exception", "message": "program failed"}}}
	for index, failure := range failures {
		failure := failure
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := hostSetup(t, map[string]any{"graceMs": 5}, sandbox.ModeDangerFullAccess)
			h.onTerminate(func() { h.resolveExit(0, "") })
			h.onBoot(func() {
				if failure == nil {
					h.complete(map[string]any{})
					return
				}
				h.complete(failure)
			})
			result := h.start(hostRequest())
			failure := requireFailure(t, result, "worker-exit")
			if failure.Message != "managed process exited but its output did not drain cleanly" {
				t.Fatalf("%q", failure.Message)
			}
			if !h.stdout().Destroyed() || !h.stderr().Destroyed() {
				t.Fatal("output pipes were not destroyed")
			}
		})
	}
}

func TestHostFailuresDecodeFragmentedNativeOutput(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	h.onBoot(func() {
		for _, stream := range []*pipeBuffer{h.stdout(), h.stderr()} {
			chunks := [][]byte{{0xEF, 0xBB, 0xBF}, {0xE2}, {0x82, 0xAC}}
			for _, chunk := range chunks {
				if err := stream.writeSync(chunk); err != nil {
					t.Fatalf("chunk: %v", err)
				}
			}
			if err := stream.finish([]byte{0xE2}); err != nil {
				t.Fatalf("end: %v", err)
			}
		}
		h.complete(map[string]any{})
	})
	result := h.start(hostRequest())
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	counts := map[string]int{}
	for _, text := range texts(result) {
		counts[text]++
	}
	if counts["\uFEFF"] != 2 || counts["€"] != 2 || counts["\uFFFD"] != 2 {
		t.Fatalf("%v", texts(result))
	}
}

func TestHostFailuresKeepTheFittingNativeOutputPrefix(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 256}, sandbox.ModeDangerFullAccess)
	h.onBoot(func() {
		h.writeStdout(strings.Repeat("x", 1024))
		h.complete(map[string]any{})
	})
	result := h.start(hostRequest())
	if result.Error != nil || !result.OutputTruncated {
		t.Fatalf("%+v %v", result.Error, result.OutputTruncated)
	}
	joined := strings.Join(texts(result), "")
	if len(joined) == 0 || strings.Trim(joined, "x") != "" {
		t.Fatalf("%q", joined)
	}
	if size := len(marshalJS(texts(result))); size > 256 {
		t.Fatalf("output bytes: %d", size)
	}
}

func TestHostFailuresPreserveTheOutcomeWhenDrainingOverflows(t *testing.T) {
	streams := []string{"stdout", "stderr"}
	failures := []any{nil, map[string]any{"error": map[string]any{"kind": "exception", "message": "program failed"}}}
	for _, stream := range streams {
		for index, failure := range failures {
			stream, failure := stream, failure
			t.Run(stream+"/"+fmt.Sprint(index), func(t *testing.T) {
				h := hostSetup(t, map[string]any{"maxOutputBytes": 256, "graceMs": 50}, sandbox.ModeDangerFullAccess)
				h.onTerminate(func() {
					if !h.controlDestroyed() {
						t.Error("control channel was still open during termination")
					}
					target := h.stdout()
					if stream == "stderr" {
						target = h.stderr()
					}
					if err := target.writeSync([]byte(strings.Repeat("x", 1024))); err != nil {
						t.Errorf("overflow write: %v", err)
					}
					h.endStdout("")
					h.endStderr("")
					h.resolveExit(0, "")
				})
				h.onBoot(func() {
					if failure == nil {
						h.complete(map[string]any{})
						return
					}
					h.complete(failure)
				})
				result := h.start(hostRequest())
				if failure == nil {
					if result.Error != nil {
						t.Fatalf("%+v", result.Error)
					}
				} else if result.Error == nil || result.Error.Kind != "exception" {
					t.Fatalf("%+v", result.Error)
				}
				if !result.OutputTruncated {
					t.Fatal("output was not truncated")
				}
				joined := strings.Join(texts(result), "")
				if len(joined) == 0 || strings.Trim(joined, "x") != "" {
					t.Fatalf("%q", joined)
				}
				if size := len(marshalJS(texts(result))); size > 256 {
					t.Fatalf("output bytes: %d", size)
				}
				if h.hasMessage("m", "discardOutput") {
					t.Fatal("notified a settled evaluation")
				}
				if h.terminateCalls() != 1 {
					t.Fatalf("terminate calls: %d", h.terminateCalls())
				}
			})
		}
	}
}

func TestHostFailuresReportAFailedOutputSuppressionSend(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 256, "graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.onControlWrite(func(payload []byte) error {
		if bytesContains(payload, "discardOutput") {
			return errors.New("notification transport failed")
		}
		return nil
	})
	h.onBoot(func() { h.writeStdout(strings.Repeat("x", 1024)) })
	result := h.start(hostRequest())
	// DSH's synchronous control write reports this as a protocol failure; this
	// port queues host writes on a writer goroutine, so the same transport
	// failure surfaces as a control-channel failure on the exit path.
	failure := requireFailure(t, result, "worker-exit")
	requireContains(t, failure.Message, "control channel failed: notification transport failed")
	if !result.OutputTruncated {
		t.Fatal("output was not truncated")
	}
	if h.terminateCalls() == 0 {
		t.Fatal("the process was not terminated")
	}
}

func TestHostFailuresContinueBindingCallsAfterSuppressingOutput(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 256}, sandbox.ModeDangerFullAccess)
	var calls atomic.Int32
	h.receive(func(message any) {
		object, ok := message.(map[string]any)
		if !ok {
			return
		}
		if object["m"] == "run" {
			h.writeStdout(strings.Repeat("x", 1024))
		}
		if object["m"] == "discardOutput" {
			h.emit(invokeFrame(1, nil))
		}
		if object["t"] == "s" {
			h.complete(map[string]any{})
		}
	})
	request := hostRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			calls.Add(1)
			return nil, nil
		},
	})
	result := h.start(request)
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	if calls.Load() != 1 || !result.OutputTruncated {
		t.Fatalf("calls %d truncated %v", calls.Load(), result.OutputTruncated)
	}
}

func TestHostFailuresKeepTheTransportDiagnosticWhenSuppressionClosesTheChannel(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 256, "graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.onControlWrite(func(payload []byte) error {
		if bytesContains(payload, "discardOutput") {
			failure := errors.New("notification transport failed")
			h.failControl(failure)
			return failure
		}
		return nil
	})
	h.onBoot(func() { h.writeStdout(strings.Repeat("x", 1024)) })
	result := h.start(hostRequest())
	failure := requireFailure(t, result, "worker-exit")
	requireContains(t, failure.Message, "control channel failed: notification transport failed")
	if !result.OutputTruncated || !h.stdout().Destroyed() || !h.stderr().Destroyed() {
		t.Fatalf("truncated %v stdout %v stderr %v", result.OutputTruncated, h.stdout().Destroyed(), h.stderr().Destroyed())
	}
}

func TestHostFailuresPreserveCancellationWhenSuppressionFailsDuringShutdown(t *testing.T) {
	h := hostSetup(t, map[string]any{"maxOutputBytes": 256, "graceMs": 50}, sandbox.ModeDangerFullAccess)
	controller, cancel := context.WithCancelCause(context.Background())
	h.onControlWrite(func(payload []byte) error {
		if bytesContains(payload, "discardOutput") {
			cancel(errors.New("caller canceled"))
			waitUntil(t, "the aborted run to terminate its process", func() bool { return h.terminateCalls() > 0 })
			return errors.New("notification transport failed")
		}
		return nil
	})
	h.onBoot(func() { h.writeStdout(strings.Repeat("x", 1024)) })
	request := hostRequest()
	request.Signal = controller
	result := h.start(request)
	failure := requireFailure(t, result, "abort")
	if failure.Message != "caller canceled" {
		t.Fatalf("%q", failure.Message)
	}
	if !result.OutputTruncated || h.terminateCalls() != 1 {
		t.Fatalf("truncated %v terminate %d", result.OutputTruncated, h.terminateCalls())
	}
}

func TestHostFailuresReportBrokenRawPipes(t *testing.T) {
	for _, name := range []string{"stdout", "stderr"} {
		name := name
		t.Run(name, func(t *testing.T) {
			h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
			h.onBoot(func() {
				if name == "stdout" {
					h.failStdout(errors.New("stdout closed"))
					return
				}
				h.failStderr(errors.New("stderr closed"))
			})
			failure := requireFailure(t, h.start(hostRequest()), "worker-exit")
			if failure.Message != name+" closed" {
				t.Fatalf("%q", failure.Message)
			}
		})
	}
}

func TestHostFailuresRetainStderrWhenAReadyProcessExits(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	h.onBoot(func() {
		h.writeStderr("native fatal detail")
		h.endStdout("")
		h.endStderr("")
		h.resolveExit(9, "")
	})
	failure := requireFailure(t, h.start(hostRequest()), "worker-exit")
	if failure.Message != "Node process exited (9, signal null): native fatal detail" {
		t.Fatalf("%q", failure.Message)
	}
}

func TestHostFailuresAttributeAFailedConfinedSpawnOnlyWithRunnerEvidence(t *testing.T) {
	for _, runnerFailed := range []bool{true, false} {
		runnerFailed := runnerFailed
		t.Run(boolLabel(runnerFailed), func(t *testing.T) {
			h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeReadOnly)
			runner := "/sandbox-runner"
			h.sandbox.OnConfine(func(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				return sandbox.ConfinedArgv{Argv: append([]string{runner}, argv...), Enforcement: "partial"}, nil
			})
			h.onBoot(func() {
				if runnerFailed {
					h.rejectExit(&spawnFactsError{message: "spawn rejected", facts: sandbox.SpawnFacts{
						Code: "ENOENT", Syscall: "spawn " + runner, Path: runner, HasPath: true,
					}})
					return
				}
				h.rejectExit(errors.New("spawn rejected"))
			})
			want := "worker-exit"
			if runnerFailed {
				want = "sandbox-unavailable"
			}
			failure := requireFailure(t, h.start(hostRequest()), want)
			if failure.Message != "spawn rejected" {
				t.Fatalf("%q", failure.Message)
			}
		})
	}
}

// spawnFactsError carries Node spawn facts through Go's error chain.
type spawnFactsError struct {
	message string
	facts   sandbox.SpawnFacts
}

func (e *spawnFactsError) Error() string                  { return e.message }
func (e *spawnFactsError) SpawnFacts() sandbox.SpawnFacts { return e.facts }

func TestHostFailuresKeepNativeTempPathsAndRemoveAmbientValues(t *testing.T) {
	h := hostSetup(t, nil, sandbox.ModeDangerFullAccess)
	t.Setenv("TEMP", "fixture-temp-first")
	t.Setenv("TMP", "fixture-tmp-second")
	t.Setenv("ELECTRON_RUN_AS_NODE", "1")
	t.Setenv("DSH_TEST_RUNTIME_SECRET", "must-not-inherit")
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(hostRequest()); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	specs := h.spawnSpecs()
	if len(specs) != 1 {
		t.Fatalf("spawns: %d", len(specs))
	}
	env := specs[0].Env
	for _, name := range []string{"TEMP", "TMP", "ELECTRON_RUN_AS_NODE"} {
		if _, present := env[name]; present {
			t.Fatalf("%s leaked into the child environment", name)
		}
	}
	value, present := env["DSH_TEST_RUNTIME_SECRET"]
	if !present || value != nil {
		t.Fatalf("ambient tombstone: %v %v", present, value)
	}
}

func TestHostFailuresSelectTheEmbeddedBootstrapWithoutAmbientEnvironment(t *testing.T) {
	h := hostSetup(t, map[string]any{"launch": map[string]any{"kind": LaunchEmbedded, "executable": "node"}}, sandbox.ModeDangerFullAccess)
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(hostRequest()); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	specs := h.spawnSpecs()
	if len(specs) != 1 {
		t.Fatalf("spawns: %d", len(specs))
	}
	spec := specs[0]
	if !reflect.DeepEqual(spec.Argv, []string{"node", "134217728"}) {
		t.Fatalf("argv: %v", spec.Argv)
	}
	if _, present := spec.Env["PATH"]; present {
		t.Fatal("PATH leaked into the packaged child environment")
	}
	explicit := map[string]string{}
	for name, value := range spec.Env {
		if value != nil {
			explicit[name] = *value
		}
	}
	want := map[string]string{"DSH_PTC_RUNTIME_NODE": "1", "NODE_OPTIONS": "--max-old-space-size=512 --experimental-vm-modules"}
	if !reflect.DeepEqual(explicit, want) {
		t.Fatalf("environment: %v", explicit)
	}
}

// bytesContains reports whether payload contains needle.
func bytesContains(payload []byte, needle string) bool {
	return strings.Contains(string(payload), needle)
}

func TestHostFailuresKeepFailedPerCallCleanupRegisteredUntilObservationSucceeds(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	sess := h.newSession("per-call-cleanup-retry")
	failing := atomic.Bool{}
	failing.Store(true)
	h.onWaitForExit(func() (bool, error) {
		if failing.Load() {
			return false, errors.New("range cannot be observed")
		}
		return true, nil
	})
	h.onBoot(func() { h.complete(map[string]any{"value": wireValue(42)}) })
	request := hostRequest()
	policy := h.policyFor(sess)
	request.SandboxPolicy = &policy
	result := h.start(request)
	requireFailure(t, result, "worker-exit")
	h.setSandboxMode(sess, sandbox.ModeReadOnly)
	if got := h.sessionMode(sess); got != sandbox.ModeReadOnly {
		t.Fatalf("mode: %q", got)
	}
	next := hostRequest()
	nextPolicy := h.policyFor(sess)
	next.SandboxPolicy = &nextPolicy
	spec, err := h.runtime.Resolve(next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "range cannot be observed") {
		t.Fatalf("retry: %v", err)
	}
	failing.Store(false)
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if h.waitCalls() < 3 {
		t.Fatalf("wait calls: %d", h.waitCalls())
	}
}

func TestHostFailuresUnregisterASessionResourceWhenSpawnFails(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	sess := h.newSession("failed-session-spawn")
	h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
		return nil, errors.New("spawn failed")
	})
	request := hostRequest()
	policy := h.policyFor(sess)
	request.SandboxPolicy = &policy
	result := h.start(request, noInitialFrame)
	requireFailureContaining(t, result, "worker-exit", "spawn failed")
	h.setSandboxMode(sess, sandbox.ModeReadOnly)
	if got := h.sessionMode(sess); got != sandbox.ModeReadOnly {
		t.Fatalf("mode: %q", got)
	}
}

func TestHostFailuresPreserveTheRunContextForExternalControlBindings(t *testing.T) {
	h := hostSetup(t, map[string]any{"graceMs": 50}, sandbox.ModeDangerFullAccess)
	sess := h.newSession("external-binding-context")
	booted := make(chan struct{})
	h.receive(func(message any) {
		object, ok := message.(map[string]any)
		if !ok {
			return
		}
		if object["m"] == "run" {
			close(booted)
		}
		if object["t"] == "s" {
			payload, _ := json.Marshal(object["r"])
			var result map[string]any
			_ = json.Unmarshal(payload, &result)
			h.complete(result)
		}
	})
	type contextKey struct{}
	request := hostRequest()
	policy := h.policyFor(sess)
	request.SandboxPolicy = &policy
	request.Signal = context.WithValue(context.Background(), contextKey{}, "binding context")
	request.Program = "return await tools.test(null)"
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(ctx context.Context, _ any) (ptcruntime.PtcJsonValue, error) {
			value, _ := ctx.Value(contextKey{}).(string)
			return value, nil
		},
	})
	pending := h.begin(request)
	waitBooted(t, booted)
	h.emit(invokeFrame(1, nil))
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	if outcome.result.Error != nil || outcome.result.Value != "binding context" {
		t.Fatalf("%+v", outcome.result)
	}
	if got := h.sessionMode(sess); got != sandbox.ModeDangerFullAccess {
		t.Fatalf("mode: %q", got)
	}
}
