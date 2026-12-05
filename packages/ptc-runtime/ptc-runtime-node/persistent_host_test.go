// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/persistent-host.spec.ts:
// Session policy admission, environment initialization, the retained host
// protocol, idle process failures and retained cleanup — driven through the
// scripted child (fake_child_test.go).

package ptcruntimenode

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// admissionModes are the three execution modes DSH checks admission in.
var admissionModes = []struct {
	name   string
	config map[string]any
}{
	{"per-call", map[string]any{"executionMode": ExecutionPerCall}},
	{"repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}},
	{"scoped-repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}},
}

// retainedConfigs are both retained REPL evaluators.
var retainedConfigs = []struct {
	name   string
	config map[string]any
}{
	{"repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}},
	{"scoped-repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}},
}

// retainedChild mounts a retained REPL child over the scripted process.
func retainedChild(t *testing.T, config map[string]any) *fakeChild {
	t.Helper()
	merged := map[string]any{}
	for key, value := range config {
		merged[key] = value
	}
	return mountFakeChild(t, merged, policyConfig{mode: sandbox.ModeDangerFullAccess, workspaceRoot: workspaceOf(t)})
}

func retainedRequest() ptcruntime.PtcRunRequest {
	return ptcruntime.PtcRunRequest{Program: "1", StateOwner: &struct{ name string }{"owner"}}
}

// perCallProgram is the program this mode's evaluator accepts.
func perCallProgram(mode string) string {
	if mode == "per-call" {
		return "return 1"
	}
	return "1"
}

func TestPersistentHostCancelACallWhoseSessionPolicyChanged(t *testing.T) {
	for _, mode := range admissionModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			sess := h.newSession("policy-admission-" + mode.name)
			policy := h.policyFor(sess)
			if policy.Mode != sandbox.ModeDangerFullAccess {
				t.Fatalf("mode: %q", policy.Mode)
			}
			h.receive(func(message any) {
				if object, ok := message.(map[string]any); ok && object["m"] == "run" {
					h.complete(map[string]any{"value": wireValue(1)})
				}
			})
			h.mockResolveExecutable(func(ctx context.Context) (string, error) {
				// The launch cannot pass its last cancellation check first.
				<-ctx.Done()
				return "/fake/node", nil
			})
			request := ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"owner"}, SandboxPolicy: &policy}
			pending := h.begin(request)
			// DSH registers synchronously inside run() before any policy event.
			waitUntil(t, "the run to register its policy process", func() bool { return h.policyRegistrationCount() > 0 })
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			requireFailure(t, outcome.result, "abort")
			if got := h.sessionMode(sess); got != sandbox.ModeReadOnly {
				t.Fatalf("mode: %q", got)
			}
			if h.spawnCalls() != 0 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
		})
	}
}

func TestPersistentHostKeepAnApprovedWiderCallWhenTheStandingModeIsUnchanged(t *testing.T) {
	for _, mode := range admissionModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			sess := h.newSession("temporary-admission-" + mode.name)
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			standing := h.policyFor(sess)
			if standing.Mode != sandbox.ModeReadOnly {
				t.Fatalf("mode: %q", standing.Mode)
			}
			h.receive(func(message any) {
				if object, ok := message.(map[string]any); ok && object["m"] == "run" {
					h.complete(map[string]any{"value": wireValue(1)})
				}
			})
			wider := standing
			wider.Mode = sandbox.ModeDangerFullAccess
			request := ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"owner"}, SandboxPolicy: &wider}
			pending := h.begin(request)
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			if outcome.result.Error != nil || outcome.result.Value != 1.0 {
				t.Fatalf("%+v", outcome.result)
			}
			if outcome.result.Sandbox == nil || outcome.result.Sandbox.Mode != sandbox.ModeDangerFullAccess {
				t.Fatalf("sandbox: %+v", outcome.result.Sandbox)
			}
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
			if got := h.sessionMode(sess); got != sandbox.ModeReadOnly {
				t.Fatalf("mode: %q", got)
			}
		})
	}
}

func TestPersistentHostKeepACanceledCallWhenThePolicyChangesBackDuringCleanup(t *testing.T) {
	for _, mode := range admissionModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			sess := h.newSession("waiting-admission-" + mode.name)
			booted := make(chan struct{})
			cleaning := make(chan struct{})
			cleanup := make(chan struct{})
			var bootOnce, cleanOnce, releaseOnce sync.Once
			h.receive(func(message any) {
				if object, ok := message.(map[string]any); ok && object["m"] == "run" {
					bootOnce.Do(func() { close(booted) })
				}
			})
			h.onWaitForExit(func() (bool, error) {
				cleanOnce.Do(func() {
					close(cleaning)
					<-cleanup
				})
				return true, nil
			})
			firstPolicy := h.policyFor(sess)
			first := h.begin(ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"owner"}, SandboxPolicy: &firstPolicy})
			waitBooted(t, booted)
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			<-cleaning
			registered := h.policyRegistrationCount()
			waitingPolicy := h.policyFor(sess)
			waiting := h.begin(ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"second"}, SandboxPolicy: &waitingPolicy}, noInitialFrame)
			// The waiting run must be admitted (registered) before the flips.
			waitUntil(t, "the waiting run to register", func() bool { return h.policyRegistrationCount() > registered })
			h.setSandboxMode(sess, sandbox.ModeDangerFullAccess)
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns while waiting: %d", h.spawnCalls())
			}
			releaseOnce.Do(func() { close(cleanup) })
			firstOutcome := h.wait(first)
			waitingOutcome := h.wait(waiting)
			if firstOutcome.err != nil || waitingOutcome.err != nil {
				t.Fatal(firstOutcome.err, waitingOutcome.err)
			}
			requireFailure(t, firstOutcome.result, "abort")
			requireFailure(t, waitingOutcome.result, "abort")
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
		})
	}
}

func TestPersistentHostRejectAdmissionWhenTheProviderUnloadsDuringCleanup(t *testing.T) {
	for _, mode := range admissionModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			sess := h.newSession("unloading-admission-" + mode.name)
			entered := make(chan struct{})
			var enteredOnce sync.Once
			h.onBoot(func() {
				enteredOnce.Do(func() { close(entered) })
				if mode.name != "per-call" {
					h.complete(map[string]any{})
				}
			})
			firstPolicy := h.policyFor(sess)
			first := h.begin(ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"owner"}, SandboxPolicy: &firstPolicy})
			<-entered
			if mode.name != "per-call" {
				h.wait(first)
			}
			cleaning := make(chan struct{})
			cleanup := make(chan struct{})
			var cleanOnce, releaseOnce sync.Once
			h.onWaitForExit(func() (bool, error) {
				cleanOnce.Do(func() {
					close(cleaning)
					<-cleanup
				})
				return true, nil
			})
			h.setSandboxMode(sess, sandbox.ModeReadOnly)
			<-cleaning
			registered := h.policyRegistrationCount()
			pendingPolicy := h.policyFor(sess)
			pending := h.begin(ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), StateOwner: &struct{ name string }{"second"}, SandboxPolicy: &pendingPolicy})
			// The pending run must pass its own admission before disposal.
			waitUntil(t, "the pending run to register", func() bool { return h.policyRegistrationCount() > registered })
			prefix := "ptc-runtime-node"
			if mode.name != "per-call" {
				prefix = "persistent PTC"
			}
			closing := make(chan error, 1)
			go func() { closing <- h.fiber.Dispose() }()
			waitUntil(t, "the provider to report disposal", func() bool {
				spec := ptcruntime.PtcRunRequest{Program: perCallProgram(mode.name), Cwd: h.workspace}
				_, err := h.runtime.Resolve(spec)
				return err != nil && strings.Contains(err.Error(), prefix+": resolve after disposal")
			})
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
			releaseOnce.Do(func() { close(cleanup) })
			outcome := h.wait(pending)
			if outcome.err == nil || !strings.Contains(outcome.err.Error(), prefix+": run after disposal") {
				t.Fatalf("pending run: %v", outcome.err)
			}
			<-closing
			if _, ok := cordis.Get(h.root, ptcruntime.Key); ok {
				t.Fatal("ptcRuntime service remained after disposal")
			}
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
		})
	}
}

func TestPersistentHostRequireHostAcceptanceForANewEnvironment(t *testing.T) {
	for _, mode := range retainedConfigs {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			remove, err := h.runtime.RegisterEnvironmentInitializer("")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = remove(context.Background()) })
			h.onBoot(func() { h.complete(map[string]any{"value": wireValue(42)}) })
			result := h.start(retainedRequest())
			failure := requireFailure(t, result, "protocol")
			requireContains(t, failure.Message, "without Host acceptance")
			if h.terminateCalls() != 1 || h.waitCalls() != 1 {
				t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
			}
		})
	}
}

func TestPersistentHostRejectUnsolicitedInitializationAcceptance(t *testing.T) {
	acknowledgement := func() map[string]any {
		return map[string]any{"t": "q", "i": "initialized", "m": "initialized", "a": []any{}}
	}
	for _, mode := range retainedConfigs {
		for _, ready := range []bool{false, true} {
			mode, ready := mode, ready
			t.Run(fmt.Sprintf("%s/readiness=%v", mode.name, ready), func(t *testing.T) {
				h := retainedChild(t, mode.config)
				h.onBoot(func() { h.emit(acknowledgement()) })
				var result ptcruntime.PtcRunResult
				if ready {
					result = h.start(retainedRequest())
				} else {
					result = h.start(retainedRequest(), initialFrame{send: true, frame: acknowledgement()})
				}
				failure := requireFailure(t, result, "protocol")
				requireContains(t, failure.Message, "unexpected environment initialization")
			})
		}
	}
}

func TestPersistentHostKeepFailedInitializerRemovalClosedUntilRetried(t *testing.T) {
	for _, mode := range retainedConfigs {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			remove, err := h.runtime.RegisterEnvironmentInitializer("")
			if err != nil {
				t.Fatal(err)
			}
			h.receive(func(message any) {
				object, ok := message.(map[string]any)
				if !ok {
					return
				}
				if object["m"] == "run" {
					h.emit(map[string]any{"t": "q", "i": "initialized", "m": "initialized", "a": []any{}})
					return
				}
				if object["t"] == "s" && object["i"] == "initialized" {
					h.complete(map[string]any{})
				}
			})
			if result := h.start(retainedRequest()); result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			failure := errors.New("initializer cleanup failed")
			h.onWaitForExit(func() (bool, error) { return false, failure })
			if err := remove(context.Background()); err == nil || err.Error() != failure.Error() {
				t.Fatalf("remove: %v", err)
			}
			spec, err := h.runtime.Resolve(retainedRequest())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "cleanup is incomplete") {
				t.Fatalf("run during removal: %v", err)
			}
			h.onWaitForExit(func() (bool, error) { return true, nil })
			if err := remove(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := remove(context.Background()); err != nil {
				t.Fatal(err)
			}
			if h.waitCalls() != 2 {
				t.Fatalf("wait calls: %d", h.waitCalls())
			}
		})
	}
}

func TestPersistentHostRejectRegistrationOnceARunIsAdmitted(t *testing.T) {
	for _, mode := range retainedConfigs {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			booted := make(chan struct{})
			h.onBoot(func() { close(booted) })
			pending := h.begin(retainedRequest())
			waitBooted(t, booted)
			if _, err := h.runtime.RegisterEnvironmentInitializer(""); err == nil || !strings.Contains(err.Error(), "before the first run") {
				t.Fatalf("registration: %v", err)
			}
			h.complete(map[string]any{})
			outcome := h.wait(pending)
			if outcome.err != nil || outcome.result.Error != nil {
				t.Fatalf("%v %+v", outcome.err, outcome.result.Error)
			}
		})
	}
}

func TestPersistentHostWaitForCanceledStartupWhenTheInitializerIsRemoved(t *testing.T) {
	for _, mode := range retainedConfigs {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := retainedChild(t, mode.config)
			remove, err := h.runtime.RegisterEnvironmentInitializer("")
			if err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{})
			lookup := make(chan string, 1)
			h.mockResolveExecutable(func(context.Context) (string, error) {
				close(entered)
				return <-lookup, nil
			})
			pending := h.begin(retainedRequest(), noInitialFrame)
			<-entered
			removed := make(chan error, 1)
			go func() { removed <- remove(context.Background()) }()
			select {
			case err := <-removed:
				t.Fatalf("removal finished before startup: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			if h.spawnCalls() != 0 {
				t.Fatal("spawned during removal")
			}
			lookup <- "/fake/node"
			if err := <-removed; err != nil {
				t.Fatal(err)
			}
			outcome := h.wait(pending)
			if outcome.err != nil {
				t.Fatal(outcome.err)
			}
			requireFailure(t, outcome.result, "abort")
			if h.spawnCalls() != 0 {
				t.Fatal("spawned after cancellation")
			}
		})
	}
}

func TestPersistentHostRejectInvalidProcessTraffic(t *testing.T) {
	variants := []any{
		nil,
		map[string]any{"t": "q", "m": "log", "a": []any{1}},
		map[string]any{"t": "q", "i": "1", "m": "invoke", "a": []any{"tools", "test", "not a wire value"}},
	}
	for index, frame := range variants {
		index, frame := index, frame
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			h.onBoot(func() { h.emit(frame) })
			request := retainedRequest()
			request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
				"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return 42.0, nil },
			})
			requireFailure(t, h.start(request), "protocol")
			if h.terminateCalls() != 1 || h.waitCalls() != 1 {
				t.Fatalf("cleanup: terminate %d wait %d", h.terminateCalls(), h.waitCalls())
			}
		})
	}
}

func TestPersistentHostRejectMalformedResults(t *testing.T) {
	variants := []any{
		map[string]any{"outputTruncated": "yes"},
		map[string]any{"error": map[string]any{"kind": "other", "message": ""}},
		map[string]any{"error": map[string]any{"kind": "exception", "message": 1}},
	}
	for index, raw := range variants {
		index, raw := index, raw
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			h.onBoot(func() { h.complete(raw) })
			requireFailure(t, h.start(retainedRequest()), "protocol")
		})
	}
}

func TestPersistentHostRequireTheReadinessHandshakeAndPipes(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	requireFailure(t, h.start(retainedRequest(), initialFrame{send: true, frame: nil}), "protocol")

	missing := retainedChild(t, retainedConfigs[0].config)
	missing.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) { return missing.handleWithoutControl(), nil })
	result := missing.start(retainedRequest(), noInitialFrame)
	requireFailureContaining(t, result, "worker-exit", "did not supply")
}

func TestPersistentHostAcceptTerminalFailures(t *testing.T) {
	for _, kind := range []string{"exception", "invalid-output", "output-limit"} {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			h.onBoot(func() { h.complete(map[string]any{"error": map[string]any{"kind": kind, "message": "example"}}) })
			failure := requireFailure(t, h.start(retainedRequest()), kind)
			if failure.Message != "example" {
				t.Fatalf("%q", failure.Message)
			}
		})
	}
}

func TestPersistentHostRejectLossyTerminalValuesAndBoundResults(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	h.onBoot(func() { h.complete(map[string]any{"value": "bad"}) })
	requireFailure(t, h.start(retainedRequest()), "invalid-output")

	limited := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxOutputBytes": 30})
	limited.onBoot(func() {
		limited.emit(map[string]any{"t": "q", "m": "log", "a": []any{strings.Repeat("x", 100)}})
		limited.complete(map[string]any{"value": wireValue(42)})
	})
	result := limited.start(retainedRequest())
	if result.Error != nil || result.Value != 42.0 || !result.OutputTruncated {
		t.Fatalf("%+v %v %v", result.Error, result.Value, result.OutputTruncated)
	}
}

func TestPersistentHostPreserveAReportedTruncationFlag(t *testing.T) {
	variants := []any{nil, wireValue(42), "invalid wire"}
	for index, value := range variants {
		index, value := index, value
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			h.onBoot(func() {
				result := map[string]any{"outputTruncated": true}
				if value != nil {
					result["value"] = value
				}
				h.complete(result)
			})
			result := h.start(retainedRequest())
			if !result.OutputTruncated {
				t.Fatal("truncation flag lost")
			}
			if index == 2 {
				if result.Error == nil || result.Error.Kind != "invalid-output" {
					t.Fatalf("%+v", result.Error)
				}
				return
			}
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			if index == 1 && result.Value != 42.0 {
				t.Fatalf("%v", result.Value)
			}
		})
	}
}

func TestPersistentHostReturnCurrentBindingOutcomes(t *testing.T) {
	cases := []struct {
		name      string
		functions map[string]ptcruntime.PtcBindingFunction
	}{
		{"success", map[string]ptcruntime.PtcBindingFunction{
			"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return 42.0, nil },
		}},
		{"exception", map[string]ptcruntime.PtcBindingFunction{
			"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, errors.New("denied") },
		}},
		{"unavailable", map[string]ptcruntime.PtcBindingFunction{}},
	}
	for _, entry := range cases {
		entry := entry
		t.Run(entry.name, func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			h.receive(func(message any) {
				object, ok := message.(map[string]any)
				if !ok {
					return
				}
				if object["m"] == "run" {
					h.emit(invokeFrame(1, nil))
					return
				}
				if object["t"] != "s" {
					return
				}
				_, failed := object["e"]
				h.complete(map[string]any{"value": wireValue(!failed)})
			})
			request := retainedRequest()
			request.Bindings = tools(entry.functions)
			result := h.start(request)
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			var reply map[string]any
			for _, message := range h.messages() {
				if object, ok := message.(map[string]any); ok && object["t"] == "s" {
					reply = object
				}
			}
			if reply == nil {
				t.Fatal("no binding reply")
			}
			_, failed := reply["e"]
			if result.Value != !failed {
				t.Fatalf("value %v reply %v", result.Value, reply)
			}
			if failed {
				envelope, _ := reply["e"].(map[string]any)
				message, _ := envelope["message"].(string)
				if !regexp.MustCompile(`denied|unavailable`).MatchString(message) {
					t.Fatalf("%q", message)
				}
			}
		})
	}
}

func TestPersistentHostBoundOutstandingBindingCalls(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxPendingCalls": 1})
	pending := make(chan struct{})
	var calls atomic.Int32
	h.onBoot(func() {
		h.emit(invokeFrame(1, nil))
		h.emit(invokeFrame(2, nil))
	})
	request := retainedRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			calls.Add(1)
			<-pending
			return nil, nil
		},
	})
	result := h.start(request)
	requireFailure(t, result, "protocol")
	close(pending)
	waitUntil(t, "the outstanding binding to settle", func() bool { return calls.Load() == 1 })
	// DSH's refused call is answered before its endpoint closes; here the
	// refusal answer may already be queued, so only the outstanding call's
	// reply must be dropped.
	for _, message := range h.messages() {
		if object, ok := message.(map[string]any); ok && object["t"] == "s" && object["i"] == "1" {
			t.Fatalf("published a reply for the outstanding call: %v", object)
		}
	}
}

func TestPersistentHostCleanUpAfterLaunchFailures(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	h.mockResolveExecutable(func(context.Context) (string, error) { return "", errors.New("missing executable") })
	result := h.start(retainedRequest(), noInitialFrame)
	requireFailureContaining(t, result, "worker-exit", "missing executable")

	waiting := retainedChild(t, retainedConfigs[0].config)
	ready := make(chan string, 1)
	waiting.mockResolveExecutable(func(context.Context) (string, error) { return <-ready, nil })
	controller, cancel := context.WithCancelCause(context.Background())
	request := retainedRequest()
	request.Signal = controller
	pending := waiting.begin(request, noInitialFrame)
	cancel(nil)
	ready <- "/fake/node"
	outcome := waiting.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailure(t, outcome.result, "abort")
	if waiting.spawnCalls() != 0 {
		t.Fatal("spawned after cancellation")
	}
}

func TestPersistentHostCaptureActiveNativeOutputAndIgnoreIdleOutput(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	// One state owner keeps the same retained process across both runs.
	request := retainedRequest()
	h.onBoot(func() {
		h.writeStdout("stdout")
		h.writeStderr("stderr")
		h.complete(map[string]any{})
	})
	result := h.start(request)
	if result.Error != nil || !reflect.DeepEqual(texts(result), []string{"stdout", "stderr"}) {
		t.Fatalf("%+v %v", result.Error, texts(result))
	}
	h.writeStdout("idle stdout")
	h.writeStderr("idle stderr")
	h.onBoot(func() { h.complete(map[string]any{}) })
	second := h.start(request, noInitialFrame)
	if second.Error != nil || len(second.Output) != 0 {
		t.Fatalf("%+v %v", second.Error, second.Output)
	}
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestPersistentHostPreserveRetainedResourcesWhenADiagnosticIsTruncated(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxOutputBytes": 100})
	h.onBoot(func() {
		h.complete(map[string]any{"error": map[string]any{"kind": "exception", "message": strings.Repeat("x", 1000)}})
	})
	result := h.start(retainedRequest())
	failure := requireFailure(t, result, "exception")
	if !result.OutputTruncated {
		t.Fatal("output was not truncated")
	}
	if failure.Message != strings.Repeat("x", 96) {
		t.Fatalf("%q", failure.Message)
	}
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestPersistentHostKeepTheCompletionWhenTaggedOutputOverflowsBesideIt(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxOutputBytes": 100})
	h.receive(func(message any) {
		object, ok := message.(map[string]any)
		if !ok || object["m"] != "run" {
			return
		}
		id, _ := object["i"].(string)
		// One read carries the overflowing log beside the terminal frame.
		log, _ := jsonMarshal(map[string]any{"t": "q", "m": "log", "a": []any{strings.Repeat("x", 1000)}})
		result, _ := jsonMarshal(map[string]any{"t": "s", "i": id, "r": map[string]any{"value": wireValue(42)}})
		h.pushControl(append(append(log, '\n'), append(result, '\n')...))
	})
	result := h.start(retainedRequest())
	if result.Error != nil || result.Value != 42.0 || !result.OutputTruncated {
		t.Fatalf("%+v %v %v", result.Error, result.Value, result.OutputTruncated)
	}
	time.Sleep(20 * time.Millisecond)
	if h.terminateCalls() != 0 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestPersistentHostReportTheExitResultBesideProcessCompletion(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "graceMs": 50})
	h.onBoot(func() {
		h.endStdout("")
		h.endStderr("fatal output")
		h.resolveExit(7, "")
		h.endControl()
	})
	failure := requireFailure(t, h.start(retainedRequest()), "worker-exit")
	requireContains(t, failure.Message, "7", "fatal output")
}

func TestPersistentHostSuppressALateBindingReplyDuringTheNextEvaluation(t *testing.T) {
	for _, outcome := range []string{"resolve", "reject"} {
		outcome := outcome
		t.Run(outcome, func(t *testing.T) {
			h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxMessageBytes": 1024})
			release := make(chan struct{})
			var releaseOnce sync.Once
			t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
			request := retainedRequest()
			request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
				"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					<-release
					if outcome == "reject" {
						return nil, errors.New(strings.Repeat("x", 2000))
					}
					return strings.Repeat("x", 2000), nil
				},
			})
			h.onBoot(func() {
				h.emit(invokeFrame(1, nil))
				h.complete(map[string]any{})
			})
			if result := h.start(request); result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			booted := make(chan struct{})
			h.onBoot(func() { close(booted) })
			next := h.begin(request, noInitialFrame)
			waitBooted(t, booted)
			releaseOnce.Do(func() { close(release) })
			time.Sleep(20 * time.Millisecond)
			h.complete(map[string]any{"value": wireValue(2)})
			result := h.wait(next)
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.result.Error != nil || result.result.Value != 2.0 {
				t.Fatalf("%+v", result.result)
			}
			found := false
			for _, message := range h.messages() {
				if object, ok := message.(map[string]any); ok && object["t"] == "s" && object["i"] == "1" {
					envelope, _ := object["e"].(map[string]any)
					if envelope["message"] != "PTC evaluation ended before the binding completed" {
						t.Fatalf("%v", object)
					}
					found = true
				}
			}
			if !found {
				t.Fatal("the late binding reply was not answered")
			}
		})
	}
}

func TestPersistentHostTerminateWhenTheControlPipeFails(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	h.onBoot(func() { h.failControl(errors.New("control transport failed")) })
	requireFailure(t, h.start(retainedRequest()), "worker-exit")
	if h.terminateCalls() == 0 {
		t.Fatal("the process was not terminated")
	}
}

func TestPersistentHostTerminateWhenABindingResultExceedsTheWriteBudget(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxMessageBytes": 1024})
	h.onBoot(func() { h.emit(invokeFrame(1, nil)) })
	request := retainedRequest()
	request.Bindings = tools(map[string]ptcruntime.PtcBindingFunction{
		"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return strings.Repeat("x", 2000), nil },
	})
	result := h.start(request)
	failure := requireFailure(t, result, "protocol")
	requireContains(t, failure.Message, "control output exceeds")
	if h.terminateCalls() != 1 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestPersistentHostRejectCorruptFramedTraffic(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	h.onBoot(func() { h.pushControl([]byte{0xFF, '\n'}) })
	requireFailure(t, h.start(retainedRequest()), "protocol")
}

func TestPersistentHostDiscardUnsolicitedIdleTraffic(t *testing.T) {
	variants := []any{
		map[string]any{"t": "q", "m": "log", "a": []any{"late"}},
		map[string]any{"t": "q", "m": "outputLimit", "a": []any{}},
		invokeFrame(1, nil),
	}
	for index, frame := range variants {
		index, frame := index, frame
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			request := retainedRequest()
			h.onBoot(func() { h.complete(map[string]any{}) })
			if result := h.start(request); result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			h.emit(frame)
			waitUntil(t, "the retained process exit", func() bool { return h.terminateCalls() == 1 })
		})
	}
}

func TestPersistentHostKeepIdleCrashCleanupTracked(t *testing.T) {
	for _, action := range []string{"owner release", "provider unload"} {
		action := action
		t.Run(action, func(t *testing.T) {
			h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "graceMs": 50})
			cleanup := make(chan struct{})
			stopped := make(chan struct{})
			var cleanOnce, stopOnce sync.Once
			h.onWaitForExit(func() (bool, error) {
				cleanOnce.Do(func() {
					close(cleanup)
					<-stopped
				})
				return true, nil
			})
			request := retainedRequest()
			h.onBoot(func() { h.complete(map[string]any{}) })
			if result := h.start(request); result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			h.endStdout("")
			h.endStderr("")
			h.resolveExit(9, "")
			<-cleanup
			spec, err := h.runtime.Resolve(request)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "cleanup is incomplete") {
				t.Fatalf("admission during idle cleanup: %v", err)
			}
			if h.spawnCalls() != 1 {
				t.Fatalf("spawns: %d", h.spawnCalls())
			}
			closing := make(chan error, 1)
			go func() {
				if action == "owner release" {
					first := h.runtime.Release(context.Background(), request.StateOwner)
					second := h.runtime.Release(context.Background(), request.StateOwner)
					if first != nil || second != nil {
						closing <- errors.New("release failed")
						return
					}
					closing <- nil
					return
				}
				closing <- h.fiber.Dispose()
			}()
			select {
			case err := <-closing:
				t.Fatalf("cleanup finished before the process was observed: %v", err)
			case <-time.After(40 * time.Millisecond):
			}
			if action == "owner release" {
				again, err := h.runtime.Resolve(request)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := h.runtime.Run(again); err == nil || !strings.Contains(err.Error(), "cleanup is incomplete") {
					t.Fatalf("admission while released: %v", err)
				}
			}
			stopOnce.Do(func() { close(stopped) })
			if err := <-closing; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPersistentHostLogUnexpectedIdleReadiness(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	failing := atomic.Bool{}
	failing.Store(true)
	h.onWaitForExit(func() (bool, error) {
		if failing.Load() {
			failing.Store(false)
			return false, errors.New("idle cleanup failed")
		}
		return true, nil
	})
	request := retainedRequest()
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	h.emit(map[string]any{"t": "q", "m": "ready", "a": []any{PROGRAM_PROTOCOL_VERSION}})
	waitUntil(t, "both idle failures to be logged", func() bool { return len(h.logs.Warnings()) >= 2 })
	warnings := h.logs.Warnings()
	if warnings[0] != "duplicate program readiness" || warnings[1] != "idle cleanup failed" {
		t.Fatalf("%v", warnings)
	}
}

func TestPersistentHostDoNotLogALaunchFailureAfterCancellation(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	entered := make(chan struct{})
	h.mockResolveExecutable(func(ctx context.Context) (string, error) {
		close(entered)
		// The abort reaches the worker on its own goroutine; report the
		// lookup failure only after the cancellation settled the evaluation.
		<-ctx.Done()
		return "", errors.New("lookup aborted")
	})
	controller, cancel := context.WithCancelCause(context.Background())
	request := retainedRequest()
	request.Signal = controller
	pending := h.begin(request, noInitialFrame)
	<-entered
	cancel(nil)
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailure(t, outcome.result, "abort")
	if warnings := h.logs.Warnings(); len(warnings) != 0 {
		t.Fatalf("%v", warnings)
	}
}

func TestPersistentHostIgnoreLateOutputStreamErrorsAfterRelease(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	request := retainedRequest()
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
	// The pipe error arrives after the process range closed: no log, no retry.
	h.failStderr(errors.New("pipe closed after release"))
	time.Sleep(20 * time.Millisecond)
	if warnings := h.logs.Warnings(); len(warnings) != 0 {
		t.Fatalf("%v", warnings)
	}
	if h.terminateCalls() != 1 {
		t.Fatalf("terminate calls: %d", h.terminateCalls())
	}
}

func TestPersistentHostLogAnIdleProcessFailureWithABoundedStderrTail(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "maxOutputBytes": 100, "graceMs": 50})
	request := retainedRequest()
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	h.endStdout("")
	h.endStderr(strings.Repeat("x", 200) + "idle fatal diagnostic")
	h.resolveExit(9, "")
	waitUntil(t, "the idle failure to be logged", func() bool { return len(h.logs.Warnings()) >= 1 })
	want := "Node process exited (9, signal null): " + strings.Repeat("x", 79) + "idle fatal diagnostic"
	if got := h.logs.Warnings()[0]; got != want {
		t.Fatalf("%q", got)
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestPersistentHostRetryProcessObservationBeforeReleasingAnOwner(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	request := retainedRequest()
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	failure := errors.New("release cleanup failed")
	h.onWaitForExit(func() (bool, error) { return false, failure })
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != failure {
		t.Fatalf("release: %v", err)
	}
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.Run(spec); err == nil || !strings.Contains(err.Error(), "cleanup is incomplete") {
		t.Fatalf("admission after failed release: %v", err)
	}
	h.onWaitForExit(func() (bool, error) { return true, nil })
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if h.waitCalls() != 2 {
		t.Fatalf("wait calls: %d", h.waitCalls())
	}
}

func TestPersistentHostClassifyAConfinedSpawnFailureWithRunnerEvidence(t *testing.T) {
	for _, runnerFailed := range []bool{true, false} {
		runnerFailed := runnerFailed
		t.Run(boolLabel(runnerFailed), func(t *testing.T) {
			h := retainedChild(t, retainedConfigs[0].config)
			runner := "/missing-ptc-sandbox-runner"
			h.sandbox.OnConfine(func(_ context.Context, _ []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
				return sandbox.ConfinedArgv{Argv: []string{runner}, Enforcement: "partial"}, nil
			})
			h.mockSpawn(func(subprocess.SpawnSpec) (subprocess.Handle, error) {
				path := "/other"
				if runnerFailed {
					path = runner
				}
				return nil, &spawnFactsError{message: "spawn failed", facts: sandbox.SpawnFacts{
					Code: "ENOENT", Syscall: "spawn " + runner, Path: path, HasPath: true,
				}}
			})
			policy := sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: h.workspace}
			request := retainedRequest()
			request.SandboxPolicy = &policy
			want := "worker-exit"
			if runnerFailed {
				want = "sandbox-unavailable"
			}
			result := h.start(request, noInitialFrame)
			requireFailure(t, result, want)
			if result.Sandbox == nil || result.Sandbox.Enforcement != "partial" {
				t.Fatalf("sandbox: %+v", result.Sandbox)
			}
		})
	}
}

func TestPersistentHostReportASandboxRunnerRefusalBeforeReadiness(t *testing.T) {
	h := retainedChild(t, retainedConfigs[0].config)
	h.sandbox.OnConfine(func(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
		return sandbox.ConfinedArgv{
			Argv: []string{"sandbox-runner"}, Enforcement: "full",
			RunnerFailureRules: []sandbox.RunnerFailureRule{{AllowedExitCodes: []int{127}, FatalSignatures: []string{"sandbox runner rejected"}}},
		}, nil
	})
	policy := sandbox.SandboxExecutionPolicy{Mode: sandbox.ModeReadOnly, WorkspaceRoot: h.workspace}
	request := retainedRequest()
	request.SandboxPolicy = &policy
	pending := h.begin(request, noInitialFrame)
	waitUntil(t, "the confined spawn", func() bool { return h.spawnCalls() == 1 })
	h.endStdout("")
	h.endStderr("sandbox runner rejected the file policy")
	h.resolveExit(127, "")
	outcome := h.wait(pending)
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	requireFailure(t, outcome.result, "sandbox-unavailable")
	sandboxFacts := outcome.result.Sandbox
	if sandboxFacts == nil || sandboxFacts.Mode != sandbox.ModeReadOnly || sandboxFacts.Denied || sandboxFacts.Enforcement != "full" {
		t.Fatalf("sandbox: %+v", sandboxFacts)
	}
}

func TestPersistentHostReleaseAConfirmedExitWhoseOutputDidNotDrain(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "graceMs": 30})
	request := retainedRequest()
	h.onBoot(func() { h.complete(map[string]any{}) })
	if result := h.start(request); result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	// The process exits but its raw output pipe never ends.
	h.onTerminate(func() { h.resolveExit(0, "") })
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
	drained := false
	for _, warning := range h.logs.Warnings() {
		if warning == "Node process exited but its output did not drain cleanly" {
			drained = true
		}
	}
	if !drained {
		t.Fatalf("%v", h.logs.Warnings())
	}
	if err := h.runtime.Release(context.Background(), request.StateOwner); err != nil {
		t.Fatal(err)
	}
}

func TestPersistentHostPreserveLogsWhenTemporaryPipesDoNotDrain(t *testing.T) {
	h := retainedChild(t, map[string]any{"executionMode": ExecutionPersistentInMemory, "graceMs": 30})
	h.onTerminate(func() { h.resolveExit(0, "") })
	h.onBoot(func() {
		h.emit(map[string]any{"t": "q", "m": "log", "a": []any{"captured before cleanup"}})
		h.complete(map[string]any{"value": wireValue(42)})
	})
	result := h.start(ptcruntime.PtcRunRequest{Program: "1"})
	if !reflect.DeepEqual(texts(result), []string{"captured before cleanup"}) {
		t.Fatalf("%v", texts(result))
	}
	failure := requireFailure(t, result, "worker-exit")
	if failure.Message != "managed process exited but its output did not drain cleanly" {
		t.Fatalf("%q", failure.Message)
	}
}
