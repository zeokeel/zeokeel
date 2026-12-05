// Port of DSH packages/experimental/webhook/tests/session.spec.ts.

package webhook_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	"github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
)

// harnessOptions selects the seam that fails or aborts, like the spec's
// HarnessOptions.
type harnessOptions struct {
	failAt      string
	failDetach  bool
	failDispose bool
	abortAt     string
}

// sessionHarness is the same-process fake around the private creation
// transaction.
type sessionHarness struct {
	deps         webhook.Deps
	calls        []string
	messages     []llm.Message
	agentOptions *agent.AgentOptions
	request      *webhook.WebhookSessionRequest
	signal       context.Context
	cancel       context.CancelCauseFunc
	root         cordis.Context
	logs         *logCapture
}

// newSessionHarness builds the fake world.
func newSessionHarness(t *testing.T, opts harnessOptions) *sessionHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	harness := &sessionHarness{calls: []string{}, root: root, logs: captureLogs(t, root)}
	signal, cancel := context.WithCancelCause(context.Background())
	harness.signal = signal
	harness.cancel = cancel
	abort := func(reason string) {
		harness.calls = append(harness.calls, "abort")
		cancel(errors.New(reason))
	}

	// The Session the created Agent drives: a real detached Session, so the
	// permission preset and title seams receive a live value.
	live, err := session.NewSession("webhook-session", nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	handle := &fakeHandle{
		session: live,
		followup: func(message llm.Message) error {
			harness.calls = append(harness.calls, "followup")
			if opts.failAt == "followup" {
				return errors.New("followup failed")
			}
			harness.messages = append(harness.messages, message)
			return nil
		},
		dispose: func() error {
			harness.calls = append(harness.calls, "dispose")
			if opts.failDispose {
				return errors.New("dispose failed")
			}
			return nil
		},
	}
	workspace := &fakeWorkspace{
		path: "/workspace",
		attach: func() error {
			harness.calls = append(harness.calls, "attach")
			if opts.abortAt == "attach" {
				abort("abort after attach")
			}
			if opts.failAt == "attach" {
				return errors.New("attach failed")
			}
			return nil
		},
		detach: func() error {
			harness.calls = append(harness.calls, "detach")
			if opts.failDetach {
				return errors.New("detach failed")
			}
			return nil
		},
	}

	harness.deps = webhook.Deps{
		Agents: fakeAgents{
			create: func(createOptions agent.CreateAgentOptions) (webhook.AgentHandle, error) {
				harness.calls = append(harness.calls, "agent-create")
				if opts.failAt == "agent" {
					return nil, errors.New("agent failed")
				}
				harness.agentOptions = createOptions.AgentOptions
				if createOptions.Setup != nil {
					if _, err := createOptions.Setup(root, nil); err != nil {
						return nil, err
					}
				}
				if opts.abortAt == "agent" {
					abort("abort after agent")
				}
				return handle, nil
			},
		},
	}
	harness.deps.AgentDefaultModel = fakeDefaultModel{current: func() agent.ModelSelection {
		harness.calls = append(harness.calls, "default-model")
		return agent.ModelSelection{Provider: "default-provider", Model: "default-model", ReasoningEffort: "high"}
	}}
	harness.deps.AgentPresets = fakePresets{
		resolve: func(id string) (agentpresetregistry.AgentPreset, error) {
			harness.calls = append(harness.calls, "preset-resolve:"+id)
			if opts.failAt == "preset-resolve" {
				return agentpresetregistry.AgentPreset{}, errors.New("preset resolve failed")
			}
			return agentpresetregistry.AgentPreset{ID: id}, nil
		},
		acquire: func(id string) (webhook.ScopeLease, error) {
			harness.calls = append(harness.calls, "standing:"+id)
			if opts.failAt == "standing" {
				return nil, errors.New("standing failed")
			}
			return fakeLease{}, nil
		},
		mount: func(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error) {
			harness.calls = append(harness.calls, "mount:"+id)
			return agentpresetregistry.AgentPreset{ID: id}, nil
		},
	}
	harness.deps.PermissionPresets = fakePermissions{
		resolve: func(name string) (permissionpresets.PresetSpec, error) {
			harness.calls = append(harness.calls, "permission-resolve:"+name)
			if opts.failAt == "permission-resolve" {
				return permissionpresets.PresetSpec{}, errors.New("permission resolve failed")
			}
			return permissionpresets.PresetSpec{}, nil
		},
		set: func(_ *session.Session, name string) error {
			harness.calls = append(harness.calls, "permission-set:"+name)
			if opts.abortAt == "permission-continuation" {
				abort("abort after permission setup")
			}
			if opts.failAt == "permission-set" {
				return errors.New("permission set failed")
			}
			return nil
		},
	}
	harness.deps.SessionTitle = fakeTitles{rename: func(_ *session.Session, _ string) (*sessiontitle.SessionTitleSnapshot, error) {
		harness.calls = append(harness.calls, "title")
		if opts.failAt == "title" {
			return nil, errors.New("title failed")
		}
		return nil, nil
	}}
	harness.deps.WorkspaceRegistry = fakeWorkspaces{create: func(path string) (webhook.WebhookWorkspace, error) {
		harness.calls = append(harness.calls, "workspace:"+path)
		if opts.failAt == "workspace" {
			return nil, errors.New("workspace failed")
		}
		if opts.abortAt == "workspace" {
			abort("abort after workspace")
		}
		return workspace, nil
	}}
	harness.request = &webhook.WebhookSessionRequest{
		WorkspacePath:    "/workspace",
		Title:            "Review PR",
		Prompt:           "Review it",
		AgentPreset:      "standard",
		PermissionPreset: "read-only",
	}
	return harness
}

var testDelivery = webhook.VerifiedWebhookDelivery{
	Kind:       "github",
	Source:     webhook.NewWebhookSourceID("primary"),
	DeliveryID: webhook.NewWebhookDeliveryID("delivery"),
	Event:      map[string]any{"action": "ready_for_review"},
	ReceivedAt: 1,
}

// create runs the transaction with the harness request.
func (h *sessionHarness) create(request any) error {
	return webhook.CreateWebhookSession(h.root, h.deps, testDelivery, webhook.NewWebhookRuleID("review"), request, h.signal)
}

func TestPreflightsMountsAttachesConfiguresTitlesAndPromptsInOrder(t *testing.T) {
	test := newSessionHarness(t, harnessOptions{})
	if err := test.create(test.request); err != nil {
		t.Fatalf("create: %v", err)
	}
	want := []string{
		"default-model",
		"permission-resolve:read-only",
		"preset-resolve:standard",
		"standing:standard",
		"workspace:/workspace",
		"agent-create",
		"mount:standard",
		"attach",
		"permission-set:read-only",
		"title",
		"followup",
	}
	if !equalStrings(test.calls, want) {
		t.Fatalf("calls = %v, want %v", test.calls, want)
	}
	if len(test.messages) != 1 {
		t.Fatalf("messages = %d", len(test.messages))
	}
	message := test.messages[0]
	if message.Role != llm.RoleUser {
		t.Fatalf("role = %q", message.Role)
	}
	if len(message.Content) != 1 || message.Content[0].Type != llm.BlockText || message.Content[0].Text != "Review it" {
		t.Fatalf("content = %+v", message.Content)
	}
	var source map[string]any
	if err := jsonUnmarshal(message.Source.Raw, &source); err != nil {
		t.Fatalf("source raw: %v", err)
	}
	for field, want := range map[string]any{
		"kind": "webhook", "provider": "github", "source": "primary",
		"deliveryId": "delivery", "ruleId": "review", "form": "notice",
		"summary": "github webhook handled by review",
	} {
		if source[field] != want {
			t.Fatalf("source[%q] = %v, want %v (%v)", field, source[field], want, source)
		}
	}
}

func TestUsesACompleteExplicitModelWithoutConsultingTheDefault(t *testing.T) {
	test := newSessionHarness(t, harnessOptions{})
	maxTokens := 10
	if err := test.create(&webhook.WebhookSessionRequest{
		WorkspacePath: "/workspace", Title: "Review PR", Prompt: "Review it",
		AgentPreset: "standard", PermissionPreset: "read-only",
		Model: &webhook.WebhookModelSelection{Provider: "p", Model: "m", MaxTokens: &maxTokens},
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if containsString(test.calls, "default-model") {
		t.Fatal("the default model was consulted")
	}

	withoutCap := newSessionHarness(t, harnessOptions{})
	if err := withoutCap.create(&webhook.WebhookSessionRequest{
		WorkspacePath: "/workspace", Title: "Review PR", Prompt: "Review it",
		AgentPreset: "standard", PermissionPreset: "read-only",
		Model: &webhook.WebhookModelSelection{Provider: "p", Model: "m"},
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if containsString(withoutCap.calls, "default-model") {
		t.Fatal("the default model was consulted")
	}
	if want := (agent.AgentOptions{Provider: "p", Model: "m"}); !equalAgentOptions(*withoutCap.agentOptions, want) {
		t.Fatalf("agentOptions = %+v", *withoutCap.agentOptions)
	}
	if want := (agent.AgentOptions{Provider: "p", Model: "m", MaxTokens: &maxTokens}); !equalAgentOptions(*test.agentOptions, want) {
		t.Fatalf("agentOptions = %+v", *test.agentOptions)
	}
}

func TestPassesTheDefaultRouteAndReasoningEffortAsInitialAgentOptions(t *testing.T) {
	test := newSessionHarness(t, harnessOptions{})
	if err := test.create(test.request); err != nil {
		t.Fatalf("create: %v", err)
	}
	want := agent.AgentOptions{Provider: "default-provider", Model: "default-model", ReasoningEffort: "high"}
	if !equalAgentOptions(*test.agentOptions, want) {
		t.Fatalf("agentOptions = %+v", *test.agentOptions)
	}
}

func TestRejectsMalformedRuleResultBeforeSideEffects(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{
			"workspacePath": "/w", "title": "t", "prompt": "p",
			"agentPreset": "a", "permissionPreset": "x",
		}
	}
	with := func(field string, value any) map[string]any {
		record := valid()
		record[field] = value
		return record
	}
	cases := []struct {
		label   string
		request any
		message string
	}{
		{"null", nil, "webhook rule result must be null or a Session request object"},
		{"empty", map[string]any{}, "webhook Session request workspacePath must be a non-empty string"},
		{"relative workspacePath", with("workspacePath", "relative"), "webhook Session request workspacePath must be absolute, got \"relative\""},
		{"blank title", with("title", " "), "webhook Session request title must be a non-empty string"},
		{"empty prompt", with("prompt", ""), "webhook Session request prompt must be a non-empty string"},
		{"empty agentPreset", with("agentPreset", ""), "webhook Session request agentPreset must be a non-empty string"},
		{"empty permissionPreset", with("permissionPreset", ""), "webhook Session request permissionPreset must be a non-empty string"},
		{"null model", with("model", nil), "webhook Session request model must be an object"},
		{"empty model", with("model", map[string]any{}), "webhook Session request provider must be a non-empty string"},
		{"zero maxTokens", with("model", map[string]any{"provider": "p", "model": "m", "maxTokens": float64(0)}), "webhook Session request model.maxTokens must be a positive safe integer"},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			test := newSessionHarness(t, harnessOptions{})
			err := test.create(testCase.request)
			if err == nil {
				t.Fatal("expected a rejection")
			}
			if err.Error() != testCase.message {
				t.Fatalf("error = %q, want %q", err.Error(), testCase.message)
			}
			if len(test.calls) != 0 {
				t.Fatalf("side effects: %v", test.calls)
			}
		})
	}
}

func TestContainsAFailureBeforePromptAdmission(t *testing.T) {
	for _, failAt := range []string{"permission-resolve", "preset-resolve", "standing", "workspace", "agent", "attach"} {
		t.Run(failAt, func(t *testing.T) {
			test := newSessionHarness(t, harnessOptions{failAt: failAt})
			if err := test.create(test.request); err == nil {
				t.Fatal("expected a rejection")
			}
			if containsString(test.calls, "followup") {
				t.Fatalf("prompt admitted: %v", test.calls)
			}
			if failAt == "attach" && !containsString(test.calls, "dispose") {
				t.Fatalf("no dispose: %v", test.calls)
			}
		})
	}
}

func TestDetachesAndDisposesAfterAPostAttachFailure(t *testing.T) {
	for _, failAt := range []string{"permission-set", "title", "followup"} {
		t.Run(failAt, func(t *testing.T) {
			test := newSessionHarness(t, harnessOptions{failAt: failAt})
			if err := test.create(test.request); err == nil {
				t.Fatal("expected a rejection")
			}
			if !containsString(test.calls, "detach") || !containsString(test.calls, "dispose") {
				t.Fatalf("calls = %v", test.calls)
			}
		})
	}
}

func TestPreservesTheOriginalFailureWhileReportingRollbackFailures(t *testing.T) {
	test := newSessionHarness(t, harnessOptions{failAt: "title", failDetach: true, failDispose: true})
	err := test.create(test.request)
	if err == nil || err.Error() != "title failed" {
		t.Fatalf("error = %v", err)
	}
	if got := test.logs.count(cordis.LogWarn); got != 2 {
		t.Fatalf("warnings = %d (%v)", got, test.logs.messages(cordis.LogWarn))
	}
}

func TestHonorsCancellationAfterSettlement(t *testing.T) {
	for _, abortAt := range []string{"workspace", "agent", "attach"} {
		t.Run(abortAt, func(t *testing.T) {
			test := newSessionHarness(t, harnessOptions{abortAt: abortAt})
			err := test.create(test.request)
			if err == nil || !containsString([]string{err.Error()}, "abort after "+abortAt) {
				if err == nil || !hasPrefix(err.Error(), "abort after ") {
					t.Fatalf("error = %v", err)
				}
			}
			if containsString(test.calls, "followup") {
				t.Fatalf("prompt admitted: %v", test.calls)
			}
			if abortAt != "workspace" && !containsString(test.calls, "dispose") {
				t.Fatalf("no dispose: %v", test.calls)
			}
			if abortAt == "attach" && !containsString(test.calls, "detach") {
				t.Fatalf("no detach: %v", test.calls)
			}
		})
	}
}

func TestAdmitsThePromptAfterPermissionSetupDespiteACancellation(t *testing.T) {
	test := newSessionHarness(t, harnessOptions{abortAt: "permission-continuation"})
	if err := test.create(test.request); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !containsString(test.calls, "followup") {
		t.Fatalf("prompt not admitted: %v", test.calls)
	}
	if containsString(test.calls, "detach") || containsString(test.calls, "dispose") {
		t.Fatalf("unexpected rollback: %v", test.calls)
	}
	if !containsString(test.calls, "abort") {
		t.Fatalf("the cancellation was not recorded: %v", test.calls)
	}
}

// --- fakes ---------------------------------------------------------------

type fakeHandle struct {
	session  *session.Session
	followup func(llm.Message) error
	dispose  func() error
}

func (h *fakeHandle) Session() *session.Session    { return h.session }
func (h *fakeHandle) Followup(m llm.Message) error { return h.followup(m) }
func (h *fakeHandle) Dispose() error               { return h.dispose() }

type fakeAgents struct {
	create func(agent.CreateAgentOptions) (webhook.AgentHandle, error)
}

func (a fakeAgents) CreateAgent(_ cordis.Context, options agent.CreateAgentOptions) (webhook.AgentHandle, error) {
	return a.create(options)
}

type fakeDefaultModel struct {
	current func() agent.ModelSelection
}

func (m fakeDefaultModel) CurrentSelection() agent.ModelSelection { return m.current() }

type fakeLease struct{}

func (fakeLease) Dispose() error { return nil }

type fakePresets struct {
	resolve func(string) (agentpresetregistry.AgentPreset, error)
	acquire func(string) (webhook.ScopeLease, error)
	mount   func(cordis.Context, string) (agentpresetregistry.AgentPreset, error)
}

func (p fakePresets) Resolve(id string) (agentpresetregistry.AgentPreset, error) {
	return p.resolve(id)
}

func (p fakePresets) AcquireScope(id string) (webhook.ScopeLease, error) { return p.acquire(id) }

func (p fakePresets) Mount(ctx cordis.Context, id string) (agentpresetregistry.AgentPreset, error) {
	return p.mount(ctx, id)
}

type fakePermissions struct {
	resolve func(string) (permissionpresets.PresetSpec, error)
	set     func(*session.Session, string) error
}

func (p fakePermissions) Resolve(name string) (permissionpresets.PresetSpec, error) {
	return p.resolve(name)
}

func (p fakePermissions) Set(target *session.Session, name string) error { return p.set(target, name) }

type fakeTitles struct {
	rename func(*session.Session, string) (*sessiontitle.SessionTitleSnapshot, error)
}

func (t fakeTitles) Rename(target *session.Session, title string) (*sessiontitle.SessionTitleSnapshot, error) {
	return t.rename(target, title)
}

type fakeWorkspace struct {
	path   string
	attach func() error
	detach func() error
}

func (w *fakeWorkspace) Path() string                          { return w.path }
func (w *fakeWorkspace) AttachSession(session.SessionID) error { return w.attach() }
func (w *fakeWorkspace) DetachSession(session.SessionID) error { return w.detach() }

type fakeWorkspaces struct {
	create func(string) (webhook.WebhookWorkspace, error)
}

func (w fakeWorkspaces) Create(path string, _ string) (webhook.WebhookWorkspace, error) {
	return w.create(path)
}

// --- helpers -------------------------------------------------------------

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func hasPrefix(value, prefix string) bool {
	return len(value) >= len(prefix) && value[:len(prefix)] == prefix
}

func equalAgentOptions(left, right agent.AgentOptions) bool {
	if left.Provider != right.Provider || left.Model != right.Model || left.ReasoningEffort != right.ReasoningEffort {
		return false
	}
	switch {
	case left.MaxTokens == nil && right.MaxTokens == nil:
		return true
	case left.MaxTokens == nil || right.MaxTokens == nil:
		return false
	default:
		return *left.MaxTokens == *right.MaxTokens
	}
}

func jsonUnmarshal(raw []byte, target any) error {
	if len(raw) == 0 {
		return fmt.Errorf("empty JSON")
	}
	return json.Unmarshal(raw, target)
}
