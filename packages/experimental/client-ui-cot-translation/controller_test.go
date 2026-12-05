// Port of DSH packages/experimental/client-ui-cot-translation/tests/
// controller.host.spec.ts: Remote translation enforces accepted routing and
// sanitizes provider failures. The vi.fn translator / sessionController
// doubles are Go fakes behind the controller's Translator and AgentResolver
// interfaces.

package cottranslation

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/translator"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type translateCall struct {
	spec   translator.TranslationSpec
	signal context.Context
}

type fakeTranslator struct {
	mu        sync.Mutex
	resolved  []translator.TranslationRequest
	calls     []translateCall
	available int
	// translate overrides the default 'translated' answer, once per entry, then always.
	once      []func(spec translator.TranslationSpec, signal context.Context) (string, error)
	always    func(spec translator.TranslationSpec, signal context.Context) (string, error)
	providers func(signal context.Context) ([]string, error)
}

func (f *fakeTranslator) MaxTextChars() int { return 32 }

func (f *fakeTranslator) AvailableProviders(signal context.Context) ([]string, error) {
	f.mu.Lock()
	f.available++
	providers := f.providers
	f.providers = nil
	f.mu.Unlock()
	if providers != nil {
		return providers(signal)
	}
	return []string{"bing", "google"}, nil
}

func (f *fakeTranslator) Resolve(request translator.TranslationRequest) (translator.TranslationSpec, error) {
	f.mu.Lock()
	f.resolved = append(f.resolved, request)
	f.mu.Unlock()
	source := request.SourceLanguage
	if source == "" {
		source = "auto"
	}
	return translator.TranslationSpec{Text: request.Text, TargetLanguage: request.TargetLanguage, SourceLanguage: source,
		Provider: request.Provider, SessionID: request.SessionID}, nil
}

func (f *fakeTranslator) Translate(spec translator.TranslationSpec, signal context.Context) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, translateCall{spec, signal})
	var next func(translator.TranslationSpec, context.Context) (string, error)
	if len(f.once) > 0 {
		next, f.once = f.once[0], f.once[1:]
	} else {
		next = f.always
	}
	f.mu.Unlock()
	if next != nil {
		return next(spec, signal)
	}
	return "translated", nil
}

func (f *fakeTranslator) translateCalls() []translateCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]translateCall{}, f.calls...)
}

func (f *fakeTranslator) resolveCalls() []translator.TranslationRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]translator.TranslationRequest{}, f.resolved...)
}

type fakeAgents struct {
	mu    sync.Mutex
	ids   []session.SessionID
	once  []func() sessioncontroller.ApiSessionAgentResult
	entry chan struct{}
}

func (f *fakeAgents) ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult {
	f.mu.Lock()
	f.ids = append(f.ids, id)
	var next func() sessioncontroller.ApiSessionAgentResult
	if len(f.once) > 0 {
		next, f.once = f.once[0], f.once[1:]
	}
	entry := f.entry
	f.mu.Unlock()
	if entry != nil {
		select {
		case entry <- struct{}{}:
		default:
		}
	}
	if next != nil {
		return next()
	}
	return sessioncontroller.ApiSessionAgentResult{}
}

func (f *fakeAgents) calls() []session.SessionID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]session.SessionID{}, f.ids...)
}

type controllerBed struct {
	controller *CotTranslationController
	translator *fakeTranslator
	agents     *fakeAgents
	config     Config
	mu         sync.Mutex
	warnings   []string
}

func (b *controllerBed) warned() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.warnings...)
}

func resolveConfig(t *testing.T, preferences map[string]any) Config {
	t.Helper()
	validated, err := ConfigSchema.Validate(preferences)
	if err != nil {
		t.Fatal(err)
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func controllerFixture(t *testing.T, preferences map[string]any) *controllerBed {
	t.Helper()
	if preferences == nil {
		preferences = map[string]any{}
	}
	b := &controllerBed{translator: &fakeTranslator{}, agents: &fakeAgents{}, config: resolveConfig(t, preferences)}
	b.controller = NewController(b.config,
		func() (Translator, bool) { return b.translator, true },
		func() (AgentResolver, bool) { return b.agents, true },
		func(message string) {
			b.mu.Lock()
			b.warnings = append(b.warnings, message)
			b.mu.Unlock()
		})
	return b
}

func expectFailed(t *testing.T, err error) {
	t.Helper()
	var remote *gateway.RemoteError
	if !errors.As(err, &remote) || remote.Code != ErrorFailed || remote.Message != "Translation failed" || len(remote.Details) != 0 {
		t.Fatalf("expected cotTranslation/failed, got %#v", err)
	}
}

func expectReason(t *testing.T, err, reason error) {
	t.Helper()
	if err != reason {
		t.Fatalf("expected %v, got %v", reason, err)
	}
}

func inactive() error {
	return translator.NewTranslationError(translator.CodeSessionInactive, "Session is inactive")
}

func fail(err error) func(translator.TranslationSpec, context.Context) (string, error) {
	return func(translator.TranslationSpec, context.Context) (string, error) { return "", err }
}

var scoped = translator.TranslationRequest{Text: "original", TargetLanguage: "zh", SessionID: "source"}

func background() context.Context { return context.Background() }

func TestExposesLimitsWithoutTranslatingAndUsesExplicitProviderAndTarget(t *testing.T) {
	b := controllerFixture(t, map[string]any{"provider": "google"})
	request := translator.TranslationRequest{Text: "original", TargetLanguage: "zh", Provider: "google", SessionID: "source"}
	limits, err := b.controller.Limits(background())
	if err != nil || !reflect.DeepEqual(limits, CotTranslationSnapshot{MaxTextChars: 32,
		Preferences: CotTranslationPreferences{Provider: "google", TargetLanguage: "auto"}, AvailableProviders: []string{"bing", "google"}}) {
		t.Fatal(limits, err)
	}
	if len(b.translator.translateCalls()) != 0 {
		t.Fatal("limits translated")
	}
	signal := background()
	if got, err := b.controller.Translate(request, signal); err != nil || got != "translated" {
		t.Fatal(got, err)
	}
	if !reflect.DeepEqual(b.translator.resolveCalls(), []translator.TranslationRequest{request}) {
		t.Fatal(b.translator.resolveCalls())
	}
	call := b.translator.translateCalls()[0]
	if call.spec != (translator.TranslationSpec{Text: "original", TargetLanguage: "zh", SourceLanguage: "auto", Provider: "google", SessionID: "source"}) || call.signal != signal {
		t.Fatalf("%+v", call)
	}
	if len(b.agents.calls()) != 0 {
		t.Fatal("activated")
	}
}

func TestJoinsActivationOnlyForUncachedInactiveSessionAndRetriesOnce(t *testing.T) {
	b := controllerFixture(t, nil)
	b.translator.once = append(b.translator.once, fail(inactive()))
	if got, err := b.controller.Translate(scoped, background()); err != nil || got != "translated" {
		t.Fatal(got, err)
	}
	if !reflect.DeepEqual(b.agents.calls(), []session.SessionID{"source"}) {
		t.Fatal(b.agents.calls())
	}
	calls := b.translator.translateCalls()
	if len(calls) != 2 || calls[0] != calls[1] {
		t.Fatalf("%+v", calls)
	}
	b.translator.always = fail(inactive())
	_, err := b.controller.Translate(scoped, background())
	expectFailed(t, err)
	if len(b.agents.calls()) != 2 || len(b.translator.translateCalls()) != 4 {
		t.Fatal(len(b.agents.calls()), len(b.translator.translateCalls()))
	}
}

type codedError struct{ code string }

func (e *codedError) Error() string { return "untyped failure" }

func TestDoesNotActivateForUnrelatedFailureOrStatelessRequest(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		request translator.TranslationRequest
	}{
		{"storage", translator.NewTranslationError(translator.CodeStorageError, "unavailable"), scoped},
		{"untyped", &codedError{code: translator.CodeSessionInactive}, scoped},
		{"stateless", inactive(), translator.TranslationRequest{Text: "original", TargetLanguage: "zh"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := controllerFixture(t, nil)
			b.translator.always = fail(c.err)
			_, err := b.controller.Translate(c.request, background())
			expectFailed(t, err)
			if len(b.agents.calls()) != 0 || len(b.translator.translateCalls()) != 1 {
				t.Fatal("activated or retried")
			}
		})
	}
}

func TestRedactsActivationFailureWithoutRetrying(t *testing.T) {
	// DSH distinguishes a returned `{ error }` and a thrown error; the Go
	// resolver reports both through ApiSessionAgentResult.Error.
	b := controllerFixture(t, nil)
	b.translator.once = append(b.translator.once, fail(inactive()))
	b.agents.once = append(b.agents.once, func() sessioncontroller.ApiSessionAgentResult {
		return sessioncontroller.ApiSessionAgentResult{Error: gateway.NewRemoteError("gateway/internal", "private startup output", map[string]any{})}
	})
	_, err := b.controller.Translate(scoped, background())
	expectFailed(t, err)
	if len(b.translator.translateCalls()) != 1 {
		t.Fatal("retried")
	}
}

func TestRechecksAcceptedPreferenceAfterActivationBeforeSendingText(t *testing.T) {
	for _, preference := range []string{"provider", "targetLanguage"} {
		t.Run(preference, func(t *testing.T) {
			b := controllerFixture(t, nil)
			release := make(chan struct{})
			entered := make(chan struct{}, 1)
			b.agents.entry = entered
			b.translator.once = append(b.translator.once, fail(inactive()))
			b.agents.once = append(b.agents.once, func() sessioncontroller.ApiSessionAgentResult {
				<-release
				return sessioncontroller.ApiSessionAgentResult{}
			})
			done := make(chan error, 1)
			go func() { _, err := b.controller.Translate(scoped, background()); done <- err }()
			<-entered
			changed := map[string]any{"provider": "google"}
			if preference == "targetLanguage" {
				changed = map[string]any{"targetLanguage": "ja"}
			}
			next := resolveConfig(t, changed)
			cosmokit.UpdateVolatile(b.config.Provider, next.Provider)
			cosmokit.UpdateVolatile(b.config.TargetLanguage, next.TargetLanguage)
			close(release)
			expectFailed(t, <-done)
			if len(b.translator.translateCalls()) != 1 {
				t.Fatal("retried with stale preferences")
			}
		})
	}
}

func TestCancelsCallerPromptlyWhileSharedActivationLaterSettles(t *testing.T) {
	for _, outcome := range []string{"success", "failure"} {
		t.Run(outcome, func(t *testing.T) {
			b := controllerFixture(t, nil)
			release := make(chan struct{})
			settled := make(chan struct{})
			entered := make(chan struct{}, 1)
			b.agents.entry = entered
			b.translator.once = append(b.translator.once, fail(inactive()))
			b.agents.once = append(b.agents.once, func() sessioncontroller.ApiSessionAgentResult {
				<-release
				defer close(settled)
				if outcome == "failure" {
					return sessioncontroller.ApiSessionAgentResult{Error: gateway.NewRemoteError("gateway/internal", "private startup output", map[string]any{})}
				}
				return sessioncontroller.ApiSessionAgentResult{}
			})
			lifetime, cancel := context.WithCancelCause(background())
			reason := errors.New("reader closed")
			done := make(chan error, 1)
			go func() { _, err := b.controller.Translate(scoped, lifetime); done <- err }()
			<-entered
			cancel(reason)
			expectReason(t, <-done, reason)
			if len(b.translator.translateCalls()) != 1 {
				t.Fatal("retried")
			}
			close(release)
			<-settled
			deadline := time.Now().Add(2 * time.Second)
			for outcome == "failure" && len(b.warned()) == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			want := []string{}
			if outcome == "failure" {
				want = []string{"Reasoning translation Session activation failed after cancellation"}
			}
			if got := b.warned(); !reflect.DeepEqual(append([]string{}, got...), want) {
				t.Fatal(got)
			}
			if len(b.translator.translateCalls()) != 1 {
				t.Fatal("retried")
			}
		})
	}
}

func TestPreservesCancellationArrivingWithInactiveResultBeforeActivation(t *testing.T) {
	b := controllerFixture(t, nil)
	lifetime, cancel := context.WithCancelCause(background())
	reason := errors.New("reader closed")
	b.translator.once = append(b.translator.once, func(translator.TranslationSpec, context.Context) (string, error) {
		cancel(reason)
		return "", inactive()
	})
	_, err := b.controller.Translate(scoped, lifetime)
	expectReason(t, err, reason)
	if len(b.agents.calls()) != 0 {
		t.Fatal("activated")
	}
}

func TestDoesNotDispatchAfterActivationResolvesWithCancellation(t *testing.T) {
	b := controllerFixture(t, nil)
	lifetime, cancel := context.WithCancelCause(background())
	reason := errors.New("reader closed")
	b.translator.once = append(b.translator.once, fail(inactive()))
	b.agents.once = append(b.agents.once, func() sessioncontroller.ApiSessionAgentResult {
		cancel(reason)
		return sessioncontroller.ApiSessionAgentResult{}
	})
	_, err := b.controller.Translate(scoped, lifetime)
	expectReason(t, err, reason)
	if len(b.translator.translateCalls()) != 1 {
		t.Fatal("dispatched after cancellation")
	}
}

func TestRejectsUnacceptedProviderBeforeLookupOrDispatch(t *testing.T) {
	for _, c := range [][2]string{{"bing", "google"}, {"google", "bing"}, {"bing", "deepseek-account"}, {"bing", "deepseek-official"},
		{"deepseek-account", "deepseek-official"}, {"deepseek-official", "bing"}} {
		t.Run(c[0]+"/"+c[1], func(t *testing.T) {
			b := controllerFixture(t, map[string]any{"provider": c[0]})
			_, err := b.controller.Translate(translator.TranslationRequest{Text: "private original", TargetLanguage: "ja", Provider: c[1]}, background())
			expectFailed(t, err)
			if len(b.translator.resolveCalls()) != 0 || len(b.translator.translateCalls()) != 0 {
				t.Fatal("looked up or dispatched")
			}
		})
	}
}

func TestRedactsProviderErrorAndPreservesCancellation(t *testing.T) {
	b := controllerFixture(t, nil)
	request := translator.TranslationRequest{Text: "private original", TargetLanguage: "ja"}
	b.translator.once = append(b.translator.once, fail(errors.New("private provider response")))
	_, err := b.controller.Translate(request, background())
	expectFailed(t, err)
	abort := errors.New("cancelled")
	already, cancelAlready := context.WithCancelCause(background())
	cancelAlready(abort)
	_, err = b.controller.Translate(request, already)
	expectReason(t, err, abort)
	pending := make(chan struct{})
	lifetime, cancel := context.WithCancelCause(background())
	b.translator.once = append(b.translator.once, func(translator.TranslationSpec, context.Context) (string, error) {
		<-pending
		return "", errors.New("provider aborted")
	})
	done := make(chan error, 1)
	go func() { _, err := b.controller.Translate(request, lifetime); done <- err }()
	cancel(abort)
	close(pending)
	expectReason(t, <-done, abort)
}

func TestRejectsDifferentExplicitTargetBeforeLookup(t *testing.T) {
	b := controllerFixture(t, map[string]any{"targetLanguage": "ja"})
	_, err := b.controller.Translate(translator.TranslationRequest{Text: "private original", TargetLanguage: "zh"}, background())
	expectFailed(t, err)
	if len(b.translator.resolveCalls()) != 0 || len(b.translator.translateCalls()) != 0 {
		t.Fatal("looked up or dispatched")
	}
}

func TestValidatesPreferenceCodesWithVolatileDefaults(t *testing.T) {
	defaults := resolveConfig(t, map[string]any{})
	if defaults.Provider.Get() != "bing" || defaults.TargetLanguage.Get() != "auto" {
		t.Fatal(defaults.Provider.Get(), defaults.TargetLanguage.Get())
	}
	if _, err := ConfigSchema.Validate(map[string]any{"targetLanguage": "invalid language"}); err == nil {
		t.Fatal("accepted an invalid language")
	}
}

func TestReportsAcceptedPreferencesAndUsesThemWhenProviderOmitted(t *testing.T) {
	b := controllerFixture(t, map[string]any{"provider": "google", "targetLanguage": "ja"})
	limits, err := b.controller.Limits(background())
	if err != nil || limits.Preferences != (CotTranslationPreferences{Provider: "google", TargetLanguage: "ja"}) {
		t.Fatal(limits, err)
	}
	if got, err := b.controller.Translate(translator.TranslationRequest{Text: "original", TargetLanguage: "ja"}, background()); err != nil || got != "translated" {
		t.Fatal(got, err)
	}
	if !reflect.DeepEqual(b.translator.resolveCalls(), []translator.TranslationRequest{{Text: "original", Provider: "google", TargetLanguage: "ja"}}) {
		t.Fatal(b.translator.resolveCalls())
	}
	reason := errors.New("cancelled query")
	aborted, cancel := context.WithCancelCause(background())
	cancel(reason)
	if _, err := b.controller.Limits(aborted); err != reason {
		t.Fatal(err)
	}
}

func TestKeepsAcceptedPaidCacheLookupWhenNewRequestsAreIneligible(t *testing.T) {
	for _, provider := range []string{"deepseek-account", "deepseek-official"} {
		t.Run(provider, func(t *testing.T) {
			b := controllerFixture(t, map[string]any{"provider": provider})
			limits, err := b.controller.Limits(background())
			if err != nil || !reflect.DeepEqual(limits.AvailableProviders, []string{"bing", "google"}) || limits.Preferences.Provider != provider {
				t.Fatal(limits, err)
			}
			request := translator.TranslationRequest{Text: "original", Provider: provider, TargetLanguage: "zh", SessionID: "existing-source"}
			if got, err := b.controller.Translate(request, background()); err != nil || got != "translated" {
				t.Fatal(got, err)
			}
			if !reflect.DeepEqual(b.translator.resolveCalls(), []translator.TranslationRequest{request}) || b.translator.available != 1 {
				t.Fatal("unexpected lookups")
			}
		})
	}
}

func TestPreservesCancellationAfterHeldCatalogSettles(t *testing.T) {
	b := controllerFixture(t, nil)
	reason := errors.New("catalog cancelled")
	caller, cancel := context.WithCancelCause(background())
	b.translator.providers = func(context.Context) ([]string, error) {
		cancel(reason)
		return []string{"bing", "google"}, nil
	}
	if _, err := b.controller.Limits(caller); err != reason {
		t.Fatal(err)
	}
}
