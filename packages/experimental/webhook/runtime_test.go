// Port of DSH packages/experimental/webhook/tests/runtime.spec.ts.

package webhook_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	"github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/session/session-title"
)

// newRuntimeHarness constructs the runtime directly so callback-only tests need
// no Agent stack.
func newRuntimeHarness(t *testing.T) (cordis.Context, *webhook.WebhookRuntime, *logCapture) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	logs := captureLogs(t, root)
	return root, webhook.NewWebhookRuntime(root, webhook.Deps{}), logs
}

// fixtureDelivery is one valid generic delivery.
func fixtureDelivery(id string) webhook.VerifiedWebhookDelivery {
	return webhook.VerifiedWebhookDelivery{
		Kind:       "fixture",
		Source:     webhook.NewWebhookSourceID("fixture-source"),
		DeliveryID: webhook.NewWebhookDeliveryID(id),
		Event:      map[string]any{"value": float64(1)},
		ReceivedAt: 1,
	}
}

func noAction(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
	return nil, nil
}

func TestDispatchSendsADetachedSnapshotAndReturnsBeforeTheRuleSettles(t *testing.T) {
	_, runtime, _ := newRuntimeHarness(t)
	entered := make(chan webhook.VerifiedWebhookDelivery, 1)
	release := make(chan struct{})
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("fixture-rule"), Kind: "fixture",
		Run: func(_ context.Context, delivery webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			entered <- delivery
			<-release
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	original := fixtureDelivery("delivery-1")
	if err := runtime.Dispatch(original); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	// Mutating the caller's event must not reach the rule: dispatch is detached.
	original.Event.(map[string]any)["value"] = float64(2)
	seen := <-entered
	if !reflect.DeepEqual(seen.Event, map[string]any{"value": float64(1)}) {
		t.Fatalf("event = %v", seen.Event)
	}
	close(release)
}

func TestStartsMatchingSiblingsIndependentlyAndContainsOneFailure(t *testing.T) {
	_, runtime, logs := newRuntimeHarness(t)
	var (
		mu      sync.Mutex
		started []string
	)
	record := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		started = append(started, name)
	}
	both := make(chan struct{})
	var once sync.Once
	maybeDone := func() {
		mu.Lock()
		count := len(started)
		mu.Unlock()
		if count == 2 {
			once.Do(func() { close(both) })
		}
	}
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("throws"), Kind: "fixture",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			record("throws")
			maybeDone()
			return nil, errors.New("fixture failure")
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("succeeds"), Kind: "fixture",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			record("succeeds")
			maybeDone()
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	otherCalls := 0
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("other-kind"), Kind: "other",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			otherCalls++
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	select {
	case <-both:
	case <-time.After(5 * time.Second):
		t.Fatal("not every matching sibling started")
	}
	mu.Lock()
	got := append([]string(nil), started...)
	mu.Unlock()
	// Go starts each invocation on its own goroutine, so the START order of
	// sibling rules is not guaranteed (the spec's microtask order is); both
	// start independently and the failing sibling is contained.
	if len(got) != 2 || !containsString(got, "throws") || !containsString(got, "succeeds") {
		t.Fatalf("started = %v", got)
	}
	if otherCalls != 0 {
		t.Fatalf("the other-kind rule ran %d times", otherCalls)
	}
	// The failure is contained and logged, never rethrown into dispatch.
	deadline := time.Now().Add(2 * time.Second)
	for logs.count(cordis.LogWarn) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if logs.count(cordis.LogWarn) != 1 {
		t.Fatalf("warnings = %v", logs.messages(cordis.LogWarn))
	}
	if message := logs.messages(cordis.LogWarn)[0]; !strings.Contains(message, "failed: fixture failure") {
		t.Fatalf("warning = %q", message)
	}
}

func TestRejectsMalformedRegistrationsAndDuplicateIDs(t *testing.T) {
	_, runtime, _ := newRuntimeHarness(t)
	cases := []struct {
		rule    webhook.WebhookRule
		message string
	}{
		{webhook.WebhookRule{ID: webhook.NewWebhookRuleID(""), Kind: "fixture", Run: noAction}, "webhook rule id must be a non-empty string"},
		{webhook.WebhookRule{ID: webhook.NewWebhookRuleID("bad-kind"), Kind: "", Run: noAction}, `webhook rule "bad-kind" kind must be a non-empty string`},
		{webhook.WebhookRule{ID: webhook.NewWebhookRuleID("bad-run"), Kind: "fixture"}, `webhook rule "bad-run" requires run()`},
	}
	for _, testCase := range cases {
		_, err := runtime.Register(testCase.rule)
		if err == nil || err.Error() != testCase.message {
			t.Fatalf("error = %v, want %q", err, testCase.message)
		}
	}
	dispose, err := runtime.Register(webhook.WebhookRule{ID: webhook.NewWebhookRuleID("same"), Kind: "fixture", Run: noAction})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := runtime.Register(webhook.WebhookRule{ID: webhook.NewWebhookRuleID("same"), Kind: "fixture", Run: noAction}); err == nil ||
		err.Error() != `webhook rule "same" is already registered` {
		t.Fatalf("duplicate error = %v", err)
	}
	if err := dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if _, err := runtime.Register(webhook.WebhookRule{ID: webhook.NewWebhookRuleID("same"), Kind: "fixture", Run: noAction}); err != nil {
		t.Fatalf("re-register after disposal: %v", err)
	}
}

func TestHidesAbortsAndDrainsARegistrationBeforeDisposalResolves(t *testing.T) {
	_, runtime, logs := newRuntimeHarness(t)
	entered := make(chan context.Context, 1)
	finished := make(chan struct{})
	var calls int
	var callsMu sync.Mutex
	dispose, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("draining"), Kind: "fixture",
		Run: func(signal context.Context, _ webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			callsMu.Lock()
			calls++
			callsMu.Unlock()
			entered <- signal
			<-signal.Done()
			close(finished)
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	signal := <-entered
	disposing := make(chan error, 1)
	go func() { disposing <- dispose() }()
	// Wait for the abort to be observable before dispatching again.
	select {
	case <-signal.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the registration was not aborted")
	}
	if cause := context.Cause(signal); cause == nil || cause.Error() != `webhook rule "draining" was disposed` {
		t.Fatalf("cause = %v", cause)
	}
	if err := runtime.Dispatch(fixtureDelivery("after-dispose")); err != nil {
		t.Fatalf("dispatch after disposal: %v", err)
	}
	if err := <-disposing; err != nil {
		t.Fatalf("dispose: %v", err)
	}
	<-finished
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
	if got := logs.count(cordis.LogWarn); got != 0 {
		t.Fatalf("warnings = %v", logs.messages(cordis.LogWarn))
	}
}

func TestAbortsActiveRulesAndRefusesLaterWorkWhenTheRuntimeDisposes(t *testing.T) {
	root, runtime, _ := newRuntimeHarness(t)
	entered := make(chan context.Context, 1)
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("runtime-disposal"), Kind: "fixture",
		Run: func(signal context.Context, _ webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			entered <- signal
			<-signal.Done()
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	signal := <-entered
	if err := root.DisposeAll(); err != nil {
		t.Fatalf("dispose root: %v", err)
	}
	if signal.Err() == nil {
		t.Fatal("the active rule was not aborted")
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err == nil || !strings.Contains(err.Error(), "closing") {
		t.Fatalf("dispatch error = %v", err)
	}
	if _, err := runtime.Register(webhook.WebhookRule{ID: webhook.NewWebhookRuleID("late"), Kind: "fixture", Run: noAction}); err == nil ||
		!strings.Contains(err.Error(), "closing") {
		t.Fatalf("register error = %v", err)
	}
}

func TestRejectsMalformedDeliveriesSynchronously(t *testing.T) {
	invalidEvent := fixtureDelivery("delivery-1")
	invalidEvent.Event = map[string]any{"invalid": sessionformat.Undefined}
	cases := []struct {
		label   string
		deliver webhook.VerifiedWebhookDelivery
		message string
	}{
		{"kind", webhook.VerifiedWebhookDelivery{Kind: "", Source: "s", DeliveryID: "d", ReceivedAt: 1}, "webhook delivery kind must be a non-empty string"},
		{"source", webhook.VerifiedWebhookDelivery{Kind: "k", Source: "", DeliveryID: "d", ReceivedAt: 1}, "webhook delivery source must be a non-empty string"},
		{"delivery id", webhook.VerifiedWebhookDelivery{Kind: "k", Source: "s", DeliveryID: "", ReceivedAt: 1}, "webhook delivery id must be a non-empty string"},
		{"receivedAt", webhook.VerifiedWebhookDelivery{Kind: "k", Source: "s", DeliveryID: "d", ReceivedAt: -1}, "webhook delivery receivedAt must be a non-negative safe integer"},
		{"lossless JSON", invalidEvent, "webhook delivery must be lossless JSON"},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			_, runtime, _ := newRuntimeHarness(t)
			err := runtime.Dispatch(testCase.deliver)
			if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(testCase.message, "webhook delivery ")) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestIntentionallyInvokesARuleAgainForARepeatedDelivery(t *testing.T) {
	_, runtime, _ := newRuntimeHarness(t)
	calledTwice := make(chan struct{})
	var (
		mu    sync.Mutex
		calls int
	)
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("repeat"), Kind: "fixture",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			mu.Lock()
			calls++
			called := calls == 2
			mu.Unlock()
			if called {
				select {
				case <-calledTwice:
				default:
					close(calledTwice)
				}
			}
			return nil, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	select {
	case <-calledTwice:
	case <-time.After(5 * time.Second):
		t.Fatal("the repeated delivery was not dispatched twice")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestKeepsExecutionStateRetryDedupeAndCompletionMachineryOutOfTheRuntime(t *testing.T) {
	// The spec reads the production sources and asserts the absence of
	// execution records, storage domains, retry timers, delivery-id dedupe
	// maps, Agent idle waits, status/turn listeners, completion events, and
	// management Remotes.
	production := []string{"brand.go", "types.go", "session.go", "index.go", "deps.go"}
	forbidden := []struct {
		label   string
		pattern string
	}{
		{"execution records", "WebhookExecution"},
		{"delivery storage domains", "storageDomain"},
		{"retry timers", "time.After("},
		{"delivery-id dedupe maps", "map[WebhookDeliveryID]"},
		{"Agent idle waits", "WhenIdle("},
		{"Agent status listeners", "agent/status"},
		{"turn completion listeners", "turn/end"},
		{"webhook completion events", "webhook/completion"},
		{"webhook management Remotes", "gateway.Unary("},
		{"webhook management Remotes", "gateway.Stream("},
	}
	for _, file := range production {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, rule := range forbidden {
			if strings.Contains(string(source), rule.pattern) {
				t.Fatalf("%s: %s must stay out of the runtime (%q)", file, rule.label, rule.pattern)
			}
		}
	}
}

func TestCallsTheRuleAgainPerMatchingRepeatedDeliveryCreatingTwoSessions(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	followedTwice := make(chan struct{})
	var (
		mu       sync.Mutex
		messages []llm.Message
		attached int
	)
	live, err := session.NewSession("webhook-session", nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	handle := &fakeHandle{
		session: live,
		followup: func(message llm.Message) error {
			mu.Lock()
			defer mu.Unlock()
			messages = append(messages, message)
			if len(messages) == 2 {
				select {
				case <-followedTwice:
				default:
					close(followedTwice)
				}
			}
			return nil
		},
		dispose: func() error { return nil },
	}
	deps := webhook.Deps{
		Agents: fakeAgents{create: func(agent.CreateAgentOptions) (webhook.AgentHandle, error) {
			return handle, nil
		}},
		AgentDefaultModel: fakeDefaultModel{current: func() agent.ModelSelection {
			return agent.ModelSelection{Provider: "p", Model: "m"}
		}},
		AgentPresets: fakePresets{
			resolve: func(id string) (agentpresetregistry.AgentPreset, error) {
				return agentpresetregistry.AgentPreset{ID: id}, nil
			},
			acquire: func(string) (webhook.ScopeLease, error) { return fakeLease{}, nil },
			mount: func(_ cordis.Context, id string) (agentpresetregistry.AgentPreset, error) {
				return agentpresetregistry.AgentPreset{ID: id}, nil
			},
		},
		PermissionPresets: fakePermissions{
			resolve: func(string) (permissionpresets.PresetSpec, error) { return permissionpresets.PresetSpec{}, nil },
			set:     func(*session.Session, string) error { return nil },
		},
		SessionTitle: fakeTitles{rename: func(*session.Session, string) (*sessiontitle.SessionTitleSnapshot, error) {
			return nil, nil
		}},
		WorkspaceRegistry: fakeWorkspaces{create: func(string) (webhook.WebhookWorkspace, error) {
			return &fakeWorkspace{
				path: "/workspace",
				attach: func() error {
					mu.Lock()
					defer mu.Unlock()
					attached++
					return nil
				},
				detach: func() error { return nil },
			}, nil
		}},
	}
	runtime := webhook.NewWebhookRuntime(root, deps)
	if _, err := runtime.Register(webhook.WebhookRule{
		ID: webhook.NewWebhookRuleID("creates"), Kind: "fixture",
		Run: func(context.Context, webhook.VerifiedWebhookDelivery) (*webhook.WebhookSessionRequest, error) {
			return &webhook.WebhookSessionRequest{
				WorkspacePath: "/workspace", Title: "Created", Prompt: "Work",
				AgentPreset: "standard", PermissionPreset: "read-only",
			}, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if err := runtime.Dispatch(fixtureDelivery("delivery-1")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	select {
	case <-followedTwice:
	case <-time.After(5 * time.Second):
		t.Fatal("the repeated delivery did not create two Sessions")
	}
	mu.Lock()
	defer mu.Unlock()
	if attached != 2 {
		t.Fatalf("attach calls = %d", attached)
	}
	if len(messages) != 2 {
		t.Fatalf("messages = %d", len(messages))
	}
	if messages[0].Role != llm.RoleUser || len(messages[0].Content) != 1 || messages[0].Content[0].Text != "Work" {
		t.Fatalf("message = %+v", messages[0])
	}
	if !strings.Contains(string(messages[0].Source.Raw), `"ruleId":"creates"`) {
		t.Fatalf("source = %s", messages[0].Source.Raw)
	}
}
