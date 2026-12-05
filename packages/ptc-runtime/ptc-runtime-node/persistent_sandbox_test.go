// Port of the retained-REPL cases of DSH
// packages/ptc-runtime/ptc-runtime-node/tests/persistent-sandbox.spec.ts: a
// retained environment keeps its launch-time file grants, denies writes the
// policy forbids, and is cleared before a changed policy takes effect.

package ptcruntimenode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

var retainedReplModes = []runtimeMode{
	{"repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}, true},
	{"scoped-repl", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}, true},
}

func forEachRetainedRepl(t *testing.T, body func(t *testing.T, mode runtimeMode)) {
	for _, mode := range retainedReplModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			body(t, mode)
		})
	}
}

// sandboxWorkspace mounts a retained runtime confined to a fresh workspace and
// returns a session whose resolved policy is the standing policy.
func sandboxWorkspace(t *testing.T, mode runtimeMode, policyMode string) (*runtimeHarness, string, *session.Session, sandbox.SandboxExecutionPolicy) {
	t.Helper()
	h := setupRuntime(t, mode, nil, policyMode)
	store, err := cordis.Require(h.mounted.root, session.Key)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := store.Create(h.mounted.root, session.SessionID("sandbox-"+t.Name()), &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Cwd: h.cwd},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, h.cwd, sess, h.resolvedPolicy(t, sess, "")
}

func (h *runtimeHarness) resolvedPolicy(t *testing.T, sess *session.Session, mode sandbox.SandboxMode) sandbox.SandboxExecutionPolicy {
	t.Helper()
	service, err := cordis.Require(h.mounted.root, sandboxpolicy.Key)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess, Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestRetainedReadOnlyConfinementRetainsVariables(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, cwd, _, policy := sandboxWorkspace(t, mode, sandbox.ModeReadOnly)
		first := h.exec(t, ptcruntime.PtcRunRequest{
			Program:       `const fsp = await import("node:fs/promises"); var count = 1;`,
			SandboxPolicy: &policy,
		})
		if first.Error != nil {
			t.Fatalf("%+v", first.Error)
		}
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `++count`, SandboxPolicy: &policy}), 2.0)
		denied := h.exec(t, ptcruntime.PtcRunRequest{Program: `await fsp.writeFile("denied.txt", String(count))`, SandboxPolicy: &policy})
		if denied.Sandbox == nil || denied.Sandbox.Mode != sandbox.ModeReadOnly || !denied.Sandbox.Denied {
			t.Fatalf("%+v", denied.Sandbox)
		}
		if _, err := os.Stat(filepath.Join(cwd, "denied.txt")); err == nil {
			t.Fatal("the denied write created a file")
		}
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `count`, SandboxPolicy: &policy}), 2.0)
	})
}

func TestRetainedWorkspaceWriteKeepsGrantsAndRefusesSiblings(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, cwd, _, policy := sandboxWorkspace(t, mode, sandbox.ModeWorkspaceWrite)
		root := filepath.Dir(cwd)
		allowed := h.exec(t, ptcruntime.PtcRunRequest{
			Program:       `const fsp = await import("node:fs/promises"); await fsp.writeFile("inside.txt", "allowed")`,
			SandboxPolicy: &policy,
		})
		if allowed.Error != nil {
			t.Fatalf("%+v", allowed.Error)
		}
		outside := filepath.Join(root, "outside.txt")
		denied := h.exec(t, ptcruntime.PtcRunRequest{
			Program:       `await fsp.writeFile(` + jsonStringLiteral(outside) + `, "denied")`,
			SandboxPolicy: &policy,
		})
		if denied.Sandbox == nil || denied.Sandbox.Mode != sandbox.ModeWorkspaceWrite || !denied.Sandbox.Denied {
			t.Fatalf("%+v", denied.Sandbox)
		}
		if data, err := os.ReadFile(filepath.Join(cwd, "inside.txt")); err != nil || string(data) != "allowed" {
			t.Fatalf("%q %v", data, err)
		}
		if _, err := os.Stat(outside); err == nil {
			t.Fatal("the sibling write created a file")
		}
	})
}

func TestRetainedRefusesAnotherPolicyUntilReleased(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, cwd, sess, policy := sandboxWorkspace(t, mode, sandbox.ModeReadOnly)
		if result := h.exec(t, ptcruntime.PtcRunRequest{Program: `var retained = 42;`, SandboxPolicy: &policy}); result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		wider := h.resolvedPolicy(t, sess, sandbox.ModeWorkspaceWrite)
		wider.WorkspaceRoot = cwd
		if _, err := h.runtime.Run(mustResolve(t, h, ptcruntime.PtcRunRequest{Program: `typeof retained`, SandboxPolicy: &wider})); err == nil ||
			!strings.Contains(err.Error(), "release the retained environment") {
			t.Fatalf("got %v", err)
		}
		if err := h.runtime.Release(context.Background(), h.stateOwner); err != nil {
			t.Fatal(err)
		}
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `typeof retained`, SandboxPolicy: &wider}), "undefined")
	})
}

func TestRetainedPolicySwitchClearsBeforeNewMode(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, cwd, sess, policy := sandboxWorkspace(t, mode, sandbox.ModeWorkspaceWrite)
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `const retained = 7; retained`, SandboxPolicy: &policy}), 7.0)
		if err := sandboxpolicy.SetSandboxMode(sess, sandbox.ModeReadOnly); err != nil {
			t.Fatal(err)
		}
		readOnly := h.resolvedPolicy(t, sess, "")
		// The registered live REPL is cleared before the new mode starts.
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `typeof retained`, SandboxPolicy: &readOnly}), "undefined")
		denied := h.exec(t, ptcruntime.PtcRunRequest{
			Program:       `await (await import("node:fs/promises")).writeFile("denied-after-switch.txt", "denied")`,
			SandboxPolicy: &readOnly,
		})
		if denied.Sandbox == nil || denied.Sandbox.Mode != sandbox.ModeReadOnly || !denied.Sandbox.Denied {
			t.Fatalf("%+v", denied.Sandbox)
		}
		if _, err := os.Stat(filepath.Join(cwd, "denied-after-switch.txt")); err == nil {
			t.Fatal("the denied write created a file")
		}
	})
}

func TestRetainedOneShotWiderPolicyIsSeparate(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, cwd, sess, standing := sandboxWorkspace(t, mode, sandbox.ModeReadOnly)
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{Program: `const retained = 7; retained`, SandboxPolicy: &standing}), 7.0)
		elevated := standing
		elevated.Mode = sandbox.ModeDangerFullAccess
		// A one-shot wider policy runs without a state owner: its own fresh
		// environment, discarded afterward.
		result := h.execTemporary(t, ptcruntime.PtcRunRequest{
			Program:       `const temporary = 9; await (await import("node:fs/promises")).writeFile("elevated.txt", typeof retained); temporary`,
			SandboxPolicy: &elevated,
		})
		valueIs(t, result, 9.0)
		data, err := os.ReadFile(filepath.Join(cwd, "elevated.txt"))
		if err != nil || string(data) != "undefined" {
			t.Fatalf("%q %v", data, err)
		}
		// The one-shot environment is discarded; the standing one is intact.
		valueIs(t, h.exec(t, ptcruntime.PtcRunRequest{
			Program: `({ retained, temporary: typeof temporary })`, SandboxPolicy: &standing,
		}), map[string]any{"retained": 7.0, "temporary": "undefined"})
		denied := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `await (await import("node:fs/promises")).writeFile("denied.txt", "denied")`, SandboxPolicy: &standing,
		})
		if denied.Sandbox == nil || !denied.Sandbox.Denied {
			t.Fatalf("%+v", denied.Sandbox)
		}
		if _, err := os.Stat(filepath.Join(cwd, "denied.txt")); err == nil {
			t.Fatal("the standing read-only policy no longer applies")
		}
		// The session's committed policy never changed.
		if resolved := h.resolvedPolicy(t, sess, ""); resolved.Mode != sandbox.ModeReadOnly {
			t.Fatalf("resolved mode %q", resolved.Mode)
		}
	})
}

// execTemporary runs without a state owner, as DSH's one-shot policies do.
func (h *runtimeHarness) execTemporary(t *testing.T, request ptcruntime.PtcRunRequest) ptcruntime.PtcRunResult {
	t.Helper()
	request.StateOwner = nil
	request.Cwd = h.cwd
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	result, err := h.runtime.Run(spec)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return result
}

func mustResolve(t *testing.T, h *runtimeHarness, request ptcruntime.PtcRunRequest) ptcruntime.PtcRunSpec {
	t.Helper()
	if request.Cwd == "" {
		request.Cwd = h.cwd
	}
	if request.StateOwner == nil {
		request.StateOwner = h.stateOwner
	}
	spec, err := h.runtime.Resolve(request)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestRetainedPolicyChangeCancelsActiveExecution(t *testing.T) {
	forEachRetainedRepl(t, func(t *testing.T, mode runtimeMode) {
		h, _, sess, policy := sandboxWorkspace(t, mode, sandbox.ModeWorkspaceWrite)
		entered := make(chan struct{})
		var once sync.Once
		done := make(chan ptcruntime.PtcRunResult, 1)
		go func() {
			result := h.exec(t, ptcruntime.PtcRunRequest{
				Program: `await tools.ready({}); await new Promise(() => {})`,
				Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
					"ready": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
						once.Do(func() { close(entered) })
						return nil, nil
					},
				}),
				SandboxPolicy: &policy,
				NoTimeout:     true,
			})
			done <- result
		}()
		<-entered
		if err := sandboxpolicy.SetSandboxMode(sess, sandbox.ModeReadOnly); err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-done:
			if result.Error == nil || result.Error.Kind != "abort" {
				t.Fatalf("%+v", result.Error)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the policy change did not cancel the active execution")
		}
	})
}

// jsonStringLiteral renders a Go path as a JavaScript string literal.
func jsonStringLiteral(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
