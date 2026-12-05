// Ports DSH packages/ssh/sandbox-ssh/tests/provider.spec.ts: each
// confinement request resolves remotely before any subprocess receives its
// argv (scripted `ssh` connection, as DSH's Connection service).

package sandboxssh

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var policy = sandbox.SandboxPolicy{Mode: sandbox.ModeWorkspaceWrite, WorkspaceRoot: "/remote/link/.."}

func completeFacts() map[string]any {
	return map[string]any{
		"argv": []any{"/usr/bin/bwrap", "--", "true"}, "enforcement": "full", "denialSignatures": []any{"EROFS", "EACCES"},
		"runnerFailureRules": []any{map[string]any{"allowedExitCodes": []any{1}, "fatalSignatures": []any{"bwrap:"}, "informationalLines": []any{"notice"}}},
	}
}

type scripted struct {
	mu       sync.Mutex
	calls    []map[string]any
	contexts []context.Context
	methods  []string
	raw      any
	next     []func(ctx context.Context) (any, error)
}

func (s *scripted) Request(ctx context.Context, method string, params any, _ bool) (json.RawMessage, error) {
	encoded, _ := json.Marshal(params)
	var decoded map[string]any
	_ = json.Unmarshal(encoded, &decoded)
	s.mu.Lock()
	s.calls = append(s.calls, decoded)
	s.contexts = append(s.contexts, ctx)
	s.methods = append(s.methods, method)
	var run func(ctx context.Context) (any, error)
	if len(s.next) > 0 {
		run, s.next = s.next[0], s.next[1:]
	}
	raw := s.raw
	s.mu.Unlock()
	if run != nil {
		value, err := run(ctx)
		if err != nil {
			return nil, err
		}
		raw = value
	}
	return json.Marshal(raw)
}

func (s *scripted) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func setup(raw any) (*SshSandboxProvider, *scripted) {
	s := &scripted{raw: raw}
	return NewSshSandboxProvider(s), s
}

func jsonValue(value any) any {
	encoded, _ := json.Marshal(value)
	var decoded any
	_ = json.Unmarshal(encoded, &decoded)
	return decoded
}

func TestAwaitsRemotePolicyResolutionAndReturnsLiteralArgv(t *testing.T) {
	provider, s := setup(completeFacts())
	release := make(chan struct{})
	argv := []string{"/usr/bin/node", "-e", `console.log("shell $() ; quotes")`}
	response := completeFacts()
	response["argv"] = append([]any{"/usr/bin/bwrap", "--"}, "/usr/bin/node", "-e", `console.log("shell $() ; quotes")`)
	s.next = append(s.next, func(context.Context) (any, error) { <-release; return response, nil })
	ctx := context.Background()
	done := make(chan sandbox.ConfinedArgv, 1)
	go func() {
		confined, err := provider.Confine(ctx, argv, policy)
		if err != nil {
			t.Error(err)
		}
		done <- confined
	}()
	for s.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("settled before the remote answered")
	case <-time.After(20 * time.Millisecond):
	}
	if s.methods[0] != "sandbox" || !reflect.DeepEqual(any(s.calls[0]), jsonValue(map[string]any{"argv": argv, "policy": policy})) || s.contexts[0] != ctx {
		t.Fatal(s.calls[0])
	}
	close(release)
	if got := <-done; !reflect.DeepEqual(jsonValue(got), jsonValue(response)) {
		t.Fatal(jsonValue(got))
	}
}

func TestObtainsCurrentBackendFactsForEveryPolicy(t *testing.T) {
	provider, s := setup(completeFacts())
	if confined, err := provider.Confine(nil, []string{"true"}, policy); err != nil || confined.Enforcement != "full" {
		t.Fatal(confined, err)
	}
	partial := completeFacts()
	partial["argv"] = []any{"/opt/landlock", "--", "true"}
	partial["enforcement"] = "partial"
	partial["runnerFailureRules"] = []any{map[string]any{"fatalSignatures": []any{"runner unavailable"}}}
	s.next = append(s.next, func(context.Context) (any, error) { return partial, nil })
	readOnly := policy
	readOnly.Mode = sandbox.ModeReadOnly
	confined, err := provider.Confine(nil, []string{"true"}, readOnly)
	if err != nil || !reflect.DeepEqual(jsonValue(confined), jsonValue(partial)) {
		t.Fatal(jsonValue(confined), err)
	}
	if confined.RunnerFailureRules[0].AllowedExitCodes != nil || confined.RunnerFailureRules[0].InformationalLines != nil {
		t.Fatal("absent rule fields were materialized")
	}
	if s.count() != 2 {
		t.Fatal(s.count())
	}
}

func TestRefusesMalformedBackendObservations(t *testing.T) {
	emptyArgv, unknown, badRule := completeFacts(), completeFacts(), completeFacts()
	emptyArgv["argv"] = []any{}
	unknown["enforcement"] = "unknown"
	badRule["runnerFailureRules"] = []any{map[string]any{"fatalSignatures": 1}}
	for _, raw := range []any{nil, emptyArgv, unknown, badRule} {
		provider, s := setup(raw)
		_, err := provider.Confine(nil, []string{"true"}, policy)
		var unavailable *sandbox.SandboxUnavailableError
		if !errors.As(err, &unavailable) || s.count() != 1 {
			t.Fatal(raw, err)
		}
	}
}

// DSH's `allowedExitCodes` is `z.array(z.number().int())`, so a null member is
// invalid. Decoding straight into []float64 would accept `[null]` as `[0]`
// (AUDIT-2026-12-03 #16).
func TestRefusesNullAllowedExitCodes(t *testing.T) {
	for _, codes := range []any{[]any{nil}, []any{1, nil}, []any{"1"}} {
		raw := completeFacts()
		raw["runnerFailureRules"] = []any{map[string]any{"allowedExitCodes": codes, "fatalSignatures": []any{"bwrap:"}}}
		provider, s := setup(raw)
		_, err := provider.Confine(nil, []string{"true"}, policy)
		var unavailable *sandbox.SandboxUnavailableError
		if !errors.As(err, &unavailable) || s.count() != 1 {
			t.Fatalf("codes %v: %v", codes, err)
		}
	}

	onlyNull := completeFacts()
	onlyNull["runnerFailureRules"] = []any{map[string]any{"allowedExitCodes": nil, "fatalSignatures": []any{"bwrap:"}}}
	provider, _ := setup(onlyNull)
	if _, err := provider.Confine(nil, []string{"true"}, policy); err == nil {
		t.Fatal("a null allowedExitCodes array was accepted")
	}
}

func TestReportsUnavailableConfinementWithoutFallbackOrReplay(t *testing.T) {
	provider, s := setup(completeFacts())
	s.next = append(s.next, func(context.Context) (any, error) { return nil, errors.New("remote disconnected") })
	_, err := provider.Confine(nil, []string{"true"}, policy)
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) || harness.Name != "SandboxUnavailableError" || harness.Code != "SANDBOX_UNAVAILABLE" || s.count() != 1 {
		t.Fatal(err)
	}
}

func TestDoesNotSendAlreadyCancelledConfinement(t *testing.T) {
	provider, s := setup(completeFacts())
	reason := errors.New("cancel before confinement")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(reason)
	if _, err := provider.Confine(ctx, []string{"true"}, policy); err != reason {
		t.Fatal(err)
	}
	if s.count() != 0 {
		t.Fatal("request sent")
	}
}

func TestPreservesCancellationWhileRemoteResolutionIsPending(t *testing.T) {
	provider, s := setup(completeFacts())
	reason := errors.New("cancel during confinement")
	s.next = append(s.next, func(ctx context.Context) (any, error) { <-ctx.Done(); return nil, context.Cause(ctx) })
	ctx, cancel := context.WithCancelCause(context.Background())
	result := make(chan error, 1)
	go func() { _, err := provider.Confine(ctx, []string{"true"}, policy); result <- err }()
	for s.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel(reason)
	if err := <-result; err != reason {
		t.Fatal(err)
	}
}
