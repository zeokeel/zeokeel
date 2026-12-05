// Port of DSH packages/llm/llm/tests/service.spec.ts and tests/topology.spec.ts
// (selected cases).

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

type fakeAdapter struct {
	mu       sync.Mutex
	seen     []*GenerateOptions
	chunks   []StreamChunk
	fail     error
	info     func(provider string) LlmProviderInfo
	resolve  func(provider, model string) (LlmResolvedModelInfo, error)
	catalog  func(provider string) ([]LlmModelInfo, error)
	policy   *ResolvedRetryPolicy
	pricing  LlmImageRequestPricing
	closed   int
	panicked any
}

func (a *fakeAdapter) Stream(options *GenerateOptions) ChunkStream {
	a.mu.Lock()
	a.seen = append(a.seen, options)
	a.mu.Unlock()
	return func(yield func(StreamChunk, error) bool) {
		defer func() {
			a.mu.Lock()
			a.closed++
			a.mu.Unlock()
		}()
		if a.panicked != nil {
			panic(a.panicked)
		}
		for _, chunk := range a.chunks {
			if !yield(chunk, nil) {
				return
			}
		}
		if a.fail != nil {
			yield(StreamChunk{}, a.fail)
		}
	}
}

type infoAdapter struct{ *fakeAdapter }

func (a infoAdapter) ProviderInfo(provider string) LlmProviderInfo { return a.info(provider) }

type resolvingAdapter struct{ *fakeAdapter }

func (a *resolvingAdapter) ResolveModel(_ context.Context, provider, model string) (LlmResolvedModelInfo, error) {
	return a.resolve(provider, model)
}

func (a *resolvingAdapter) ListModels(provider string) ([]LlmModelInfo, error) {
	if a.catalog == nil {
		return nil, nil
	}
	return a.catalog(provider)
}

func (a *resolvingAdapter) ProviderRetryPolicy(string) *ResolvedRetryPolicy { return a.policy }

func (a *resolvingAdapter) ImageRequestPricing(string, string) LlmImageRequestPricing {
	return a.pricing
}

func bootRuntime(t *testing.T) (cordis.Context, *LlmRuntime) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	runtime := NewLlmRuntime(root)
	if _, err := root.Provide(Key, runtime); err != nil {
		t.Fatal(err)
	}
	return root, runtime
}

func collect(t *testing.T, stream ChunkStream) []StreamChunk {
	t.Helper()
	out := []StreamChunk{}
	for chunk, err := range stream {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		out = append(out, chunk)
	}
	return out
}

func codeOf(err error) string {
	var llmErr *LlmError
	if errors.As(err, &llmErr) {
		return llmErr.Code
	}
	return ""
}

func userInput(text string) Message {
	return Message{Role: RoleUser, Content: []ContentBlock{TextBlock(text)}}
}

func TestRoutesStreamToTheRegisteredAdapter(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{chunks: []StreamChunk{TextDeltaChunk(0, "hi"), FinishChunk(FinishReason{Kind: FinishStop}, nil)}}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m", Messages: []Message{userInput("x")}}))
	if len(chunks) != 2 || chunks[0].Text != "hi" || chunks[1].Reason.Kind != FinishStop {
		t.Fatalf("%+v", chunks)
	}
	if len(adapter.seen) != 1 || adapter.seen[0].Model != "m" {
		t.Fatalf("adapter saw %+v", adapter.seen)
	}
}

func TestNormalizesAnUnregisteredProviderToATerminalFailure(t *testing.T) {
	_, runtime := bootRuntime(t)
	chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: "missing", Model: "m"}))
	if len(chunks) != 1 || chunks[0].Type != ChunkFinish || chunks[0].Reason.Kind != FinishError {
		t.Fatalf("%+v", chunks)
	}
	if failure := chunks[0].Reason.Failure; failure.Code != "NO_ADAPTER" || failure.Message != `no adapter registered for provider "missing"` {
		t.Fatalf("%+v", failure)
	}
}

func TestPreservesStructuredLlmErrorFactsInTheTerminalFailure(t *testing.T) {
	root, runtime := bootRuntime(t)
	status, delay := 429, 1500.0
	adapter := &fakeAdapter{fail: NewLlmError("slow down", "RATE_LIMIT", &LlmErrorOptions{Status: &status, ProviderRetryAfterMs: &delay, RequestID: "req-1"})}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m"}))
	encoded, _ := json.Marshal(chunks[len(chunks)-1])
	want := `{"type":"finish","reason":{"kind":"error","failure":{"message":"slow down","code":"RATE_LIMIT","status":429,"providerRetryAfterMs":1500,"requestId":"req-1"}}}`
	if string(encoded) != want {
		t.Fatalf("got %s", encoded)
	}
}

func TestNormalizesArbitraryAdapterFailuresAndPanics(t *testing.T) {
	root, runtime := bootRuntime(t)
	plain := &fakeAdapter{fail: errors.New("socket hang up")}
	panicky := &fakeAdapter{panicked: "boom"}
	if _, err := runtime.RegisterAdapter(root, []string{"plain"}, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"panicky"}, panicky); err != nil {
		t.Fatal(err)
	}
	for provider, message := range map[string]string{"plain": "socket hang up", "panicky": "boom"} {
		chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: provider, Model: "m"}))
		last := chunks[len(chunks)-1]
		if last.Reason.Kind != FinishError || last.Reason.Failure.Code != "UNKNOWN" || last.Reason.Failure.Message != message {
			t.Fatalf("%s: %+v", provider, last.Reason.Failure)
		}
	}
}

func TestMapsAdapterFailureToAbortedWhenTheSignalIsAborted(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{fail: context.Canceled}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m", Signal: signal}))
	if chunks[0].Reason.Kind != FinishAborted {
		t.Fatalf("%+v", chunks[0].Reason)
	}
}

func TestLeavesConsumerFailuresRaisedAndClosesTheAdapter(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{chunks: []StreamChunk{TextDeltaChunk(0, "a"), TextDeltaChunk(0, "b")}}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered != "consumer failed" {
				t.Fatalf("recovered %v", recovered)
			}
		}()
		for range runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m"}) {
			panic("consumer failed")
		}
	}()
	// Downstream close runs the adapter's cleanup.
	for range runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m"}) {
		break
	}
	if adapter.closed != 2 {
		t.Fatalf("adapter closed %d times", adapter.closed)
	}
}

func TestUnregistersAdaptersWhenTheOwningFiberIsDisposed(t *testing.T) {
	root, runtime := bootRuntime(t)
	var owner cordis.Context
	fiber, err := root.Plugin(pluginFunc(func(ctx cordis.Context) error {
		owner = ctx
		_, err := runtime.RegisterAdapter(ctx, []string{"mock"}, &fakeAdapter{})
		return err
	}), nil)
	if err != nil || owner.FiberID() == 0 {
		t.Fatal(err)
	}
	if len(runtime.ListProviders()) != 1 {
		t.Fatal("not registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(runtime.ListProviders()) != 0 {
		t.Fatal("still registered")
	}
}

type pluginFunc func(ctx cordis.Context) error

func (pluginFunc) Name() string                                        { return "test-plugin" }
func (f pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }

func TestAdapterRegistrationRules(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{}
	handle, err := runtime.RegisterAdapter(root, []string{"a", "b"}, adapter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"c", "a"}, &fakeAdapter{}); codeOf(err) != "DUPLICATE_ADAPTER" || err.Error() != `an adapter for provider "a" is already registered` {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := runtime.RegisterAdapter(root, nil, &fakeAdapter{}); codeOf(err) != "INVALID_ADAPTER" {
		t.Fatalf("empty: %v", err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"x", "x"}, &fakeAdapter{}); codeOf(err) != "DUPLICATE_ADAPTER" {
		t.Fatalf("internal duplicate: %v", err)
	}
	if got := runtime.ListProviders(); !reflect.DeepEqual(got, []LlmProviderInfo{{"a", "a"}, {"b", "b"}}) {
		t.Fatalf("atomic: %+v", got)
	}
	bad := infoAdapter{&fakeAdapter{info: func(string) LlmProviderInfo { return LlmProviderInfo{ID: "other", Name: "x"} }}}
	if _, err := runtime.RegisterAdapter(root, []string{"z"}, bad); codeOf(err) != "INVALID_ADAPTER" {
		t.Fatalf("metadata: %v", err)
	}
	// Replace keeps the instance; an empty set is legal on a live registration.
	if err := handle.Replace([]string{"b", "c"}); err != nil {
		t.Fatal(err)
	}
	if got := runtime.ListProviders(); !reflect.DeepEqual(got, []LlmProviderInfo{{"b", "b"}, {"c", "c"}}) {
		t.Fatalf("replace: %+v", got)
	}
	if err := handle.Replace(nil); err != nil || len(runtime.ListProviders()) != 0 {
		t.Fatalf("empty replace: %v", err)
	}
	handle.Dispose()
	if err := handle.Replace([]string{"a"}); codeOf(err) != "REGISTRATION_DISPOSED" {
		t.Fatalf("disposed replace: %v", err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"a"}, adapter); err != nil {
		t.Fatalf("re-register: %v", err)
	}
}

func TestAdaptersUpdatedFiresAtCommitPointsWithTheRegistryReadable(t *testing.T) {
	root, runtime := bootRuntime(t)
	var seen [][]LlmProviderInfo
	if _, err := root.On(EventAdaptersUpdated, func([]cordis.Value) cordis.EventResult {
		seen = append(seen, runtime.ListProviders())
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	// A throwing listener neither vetoes the commit nor starves later ones.
	later := 0
	if _, err := root.On(EventAdaptersUpdated, func([]cordis.Value) cordis.EventResult { panic("listener broke") }); err != nil {
		t.Fatal(err)
	}
	if _, err := root.On(EventAdaptersUpdated, func([]cordis.Value) cordis.EventResult { later++; return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.RegisterAdapter(root, []string{"a"}, &fakeAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Replace([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	handle.Dispose()
	want := [][]LlmProviderInfo{{{"a", "a"}}, {{"b", "b"}}, {}}
	if !reflect.DeepEqual(seen, want) || later != 3 {
		t.Fatalf("seen %+v later %d", seen, later)
	}
}

func TestConfigurableProviderDirectory(t *testing.T) {
	root, runtime := bootRuntime(t)
	declared := false
	entry := LlmConfigurableProvider{
		Provider: "openai", DisplayName: "OpenAI", SettingsNs: "llm-pi-ai", SettingsPath: []string{"providers", "openai"},
		Declared: &declared, BaseURLEnv: []string{"OPENAI_BASE_URL"}, NativeAuth: &LlmNativeAuth{Env: []string{"OPENAI_API_KEY"}},
	}
	handle, err := runtime.RegisterConfigurableProviders(root, []LlmConfigurableProvider{entry})
	if err != nil {
		t.Fatal(err)
	}
	entry.SettingsPath[0] = "mutated"
	entry.NativeAuth.Env[0] = "mutated"
	listed := runtime.ListConfigurableProviders()
	encoded, _ := json.Marshal(listed)
	want := `[{"provider":"openai","displayName":"OpenAI","settingsNs":"llm-pi-ai","settingsPath":["providers","openai"],"declared":false,"baseURLEnv":["OPENAI_BASE_URL"],"nativeAuth":{"env":["OPENAI_API_KEY"],"oauth":false}}]`
	if string(encoded) != want {
		t.Fatalf("got %s", encoded)
	}
	if _, err := runtime.RegisterConfigurableProviders(root, nil); codeOf(err) != "INVALID_DIRECTORY" {
		t.Fatalf("empty: %v", err)
	}
	other := LlmConfigurableProvider{Provider: "anthropic", DisplayName: "Anthropic", SettingsNs: "llm-pi-ai", SettingsPath: []string{}}
	second, err := runtime.RegisterConfigurableProviders(root, []LlmConfigurableProvider{other})
	if err != nil {
		t.Fatal(err)
	}
	// A colliding candidate keeps the old set.
	if err := second.Replace([]LlmConfigurableProvider{{Provider: "openai", DisplayName: "x", SettingsNs: "y"}}); codeOf(err) != "DUPLICATE_DIRECTORY" {
		t.Fatalf("collide: %v", err)
	}
	if got := runtime.ListConfigurableProviders(); len(got) != 2 || got[1].Provider != "anthropic" {
		t.Fatalf("%+v", got)
	}
	if err := runtime.directoryDuplicateWithin(root); codeOf(err) != "DUPLICATE_DIRECTORY" {
		t.Fatalf("within: %v", err)
	}
	handle.Dispose()
	second.Dispose()
	if len(runtime.ListConfigurableProviders()) != 0 {
		t.Fatal("not withdrawn")
	}
	if err := handle.Replace([]LlmConfigurableProvider{entry}); codeOf(err) != "REGISTRATION_DISPOSED" {
		t.Fatalf("disposed: %v", err)
	}
}

func (r *LlmRuntime) directoryDuplicateWithin(ctx cordis.Context) error {
	entry := LlmConfigurableProvider{Provider: "dup", DisplayName: "Dup", SettingsNs: "ns", SettingsPath: []string{}}
	_, err := r.RegisterConfigurableProviders(ctx, []LlmConfigurableProvider{entry, entry})
	return err
}

func TestModelDiscoveryRegistry(t *testing.T) {
	root, runtime := bootRuntime(t)
	var gotSignal context.Context
	dispose, err := runtime.RegisterModelDiscovery(root, "llm-pi-ai", func(signal context.Context, request LlmModelDiscoveryRequest) ([]LlmDiscoveredModel, error) {
		gotSignal = signal
		if request.BaseURL == "https://fail.example" {
			return nil, errors.New("endpoint refused")
		}
		window := int64(128000)
		return []LlmDiscoveredModel{{ID: "a", ContextWindow: &window, InputModalities: []ModelModality{"text", "image"}}, {ID: ""}, {ID: "a", Name: "dup"}, {ID: "b", Name: "B"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterModelDiscovery(root, "llm-pi-ai", nil); codeOf(err) != "DUPLICATE_DISCOVERY" {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := runtime.RegisterModelDiscovery(root, "", nil); codeOf(err) != "INVALID_DISCOVERY" {
		t.Fatalf("unnamed: %v", err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	models, err := runtime.DiscoverModels(signal, "llm-pi-ai", LlmModelDiscoveryRequest{BaseURL: "https://ok.example"})
	encoded, _ := json.Marshal(models)
	if err != nil || string(encoded) != `[{"id":"a","contextWindow":128000,"inputModalities":["text","image"]},{"id":"b","name":"B"}]` || gotSignal != signal {
		t.Fatalf("%s %v", encoded, err)
	}
	if _, err := runtime.DiscoverModels(nil, "llm-pi-ai", LlmModelDiscoveryRequest{}); codeOf(err) != "INVALID_DISCOVERY" {
		t.Fatalf("no endpoint: %v", err)
	}
	if _, err := runtime.DiscoverModels(nil, "nothing", LlmModelDiscoveryRequest{BaseURL: "x"}); codeOf(err) != "NO_DISCOVERY" {
		t.Fatalf("no discovery: %v", err)
	}
	_, err = runtime.RemoteDiscoverModels(nil, "llm-pi-ai", LlmModelDiscoveryRequest{BaseURL: "https://fail.example"})
	if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != RemoteErrorModelDiscoveryRejected || remote.Message != "endpoint refused" ||
		!reflect.DeepEqual(remote.Details, map[string]any{"settingsNs": "llm-pi-ai", "baseURL": "https://fail.example"}) {
		t.Fatalf("remote: %#v", err)
	}
	dispose()
	if _, err := runtime.DiscoverModels(nil, "llm-pi-ai", LlmModelDiscoveryRequest{BaseURL: "x"}); codeOf(err) != "NO_DISCOVERY" {
		t.Fatalf("after dispose: %v", err)
	}
}

func intPtr(value int) *int { return &value }

func TestResolvesReasoningAndMaxTokensDefaultsAtTheAdapterBoundary(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: []StreamChunk{FinishChunk(FinishReason{Kind: FinishStop}, nil)}}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{
			LlmModelInfo:     LlmModelInfo{Provider: provider, ID: model, Name: "Model"},
			Context:          &LlmModelContext{ContextWindow: 1000},
			DefaultMaxTokens: intPtr(64),
			Reasoning:        &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "low", Name: "Low"}, {ID: "high", Name: "High"}}, DefaultEffort: "high"},
		}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	config, err := runtime.ResolveCallConfig(nil, LlmCallConfig{Provider: "mock", Model: "m"})
	if err != nil || config.ReasoningEffort != "high" || *config.MaxTokens != 64 {
		t.Fatalf("%+v %v", config, err)
	}
	explicit, err := runtime.ResolveCallConfig(nil, LlmCallConfig{Provider: "mock", Model: "m", LlmCallControls: LlmCallControls{MaxTokens: intPtr(8), ReasoningEffort: "low"}})
	if err != nil || explicit.ReasoningEffort != "low" || *explicit.MaxTokens != 8 {
		t.Fatalf("%+v %v", explicit, err)
	}
	if _, err := runtime.ResolveCallConfig(nil, LlmCallConfig{Provider: "mock", Model: "m", LlmCallControls: LlmCallControls{ReasoningEffort: "max"}}); codeOf(err) != "UNSUPPORTED_REASONING_EFFORT" ||
		err.Error() != `provider "mock" model "m" does not support reasoning effort "max"` {
		t.Fatalf("unsupported: %v", err)
	}
	collect(t, runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m"}))
	if seen := adapter.seen[0]; seen.ReasoningEffort != "high" || *seen.MaxTokens != 64 {
		t.Fatalf("dispatched %+v", seen)
	}
}

func TestPreparesAOneShotRegistrationBoundCall(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: []StreamChunk{FinishChunk(FinishReason{Kind: FinishStop}, nil)}}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{
			LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: "Model", InputModalities: []ModelModality{"text"}},
			Reasoning:    &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "low", Name: "Low"}}, DefaultEffort: "low"},
			ToolUpdate:   ToolUpdateInHistory,
		}, nil
	}
	policy, _ := ResolveRetryPolicy(map[string]any{"mode": "always"}, "test")
	adapter.policy = &policy
	handle, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter)
	if err != nil {
		t.Fatal(err)
	}
	var configured LlmCallControls
	prepared, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "mock", Model: "m"}, func(controls LlmCallControls, model LlmResolvedModelInfo) (LlmCallControls, error) {
		configured = controls
		controls.MaxTokens = intPtr(32)
		return controls, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if configured.MaxTokens != nil || prepared.Config.ReasoningEffort != "low" || *prepared.Config.MaxTokens != 32 ||
		!prepared.AdapterDefaults.ReasoningEffort || prepared.AdapterDefaults.MaxTokens || prepared.RetryPolicy.Mode != "always" ||
		prepared.ToolUpdate != ToolUpdateInHistory || !reflect.DeepEqual(prepared.InputModalities, []ModelModality{"text"}) {
		t.Fatalf("%+v", prepared)
	}
	// The registration stays bound across route replacement.
	if err := handle.Replace([]string{"other"}); err != nil {
		t.Fatal(err)
	}
	drift := &GenerateOptions{Provider: "mock", Model: "m"}
	if _, err := prepared.Stream(drift); codeOf(err) != "INVALID_PREPARED_CALL" {
		t.Fatalf("drift: %v", err)
	}
	options := &GenerateOptions{Provider: "mock", Model: "m", ReasoningEffort: "low", MaxTokens: intPtr(32)}
	stream, err := prepared.Stream(options)
	if err != nil {
		t.Fatal(err)
	}
	if chunks := collect(t, stream); chunks[0].Reason.Kind != FinishStop {
		t.Fatalf("%+v", chunks)
	}
	if _, err := prepared.Stream(options); codeOf(err) != "INVALID_PREPARED_CALL" || err.Error() != "a prepared LLM call can only be dispatched once" {
		t.Fatalf("reuse: %v", err)
	}
	// Cancellation precedes preparation.
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runtime.PrepareCall(signal, LlmCallConfig{Provider: "other", Model: "m"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestValidatesExactModelMetadata(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{}}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	cases := map[string]LlmResolvedModelInfo{
		"INVALID_MODEL_INFO":       {LlmModelInfo: LlmModelInfo{Provider: "mock", ID: "other", Name: "x"}},
		"INVALID_MODEL_CONTEXT":    {LlmModelInfo: LlmModelInfo{Provider: "mock", ID: "m", Name: "x"}, Context: &LlmModelContext{}},
		"INVALID_MODEL_MAX_TOKENS": {LlmModelInfo: LlmModelInfo{Provider: "mock", ID: "m", Name: "x"}, DefaultMaxTokens: intPtr(0)},
		"INVALID_MODEL_REASONING":  {LlmModelInfo: LlmModelInfo{Provider: "mock", ID: "m", Name: "x"}, Reasoning: &LlmModelReasoningInfo{}},
	}
	for code, info := range cases {
		adapter.resolve = func(string, string) (LlmResolvedModelInfo, error) { return info, nil }
		if _, err := runtime.ResolveModelInfo(nil, "mock", "m"); codeOf(err) != code {
			t.Fatalf("%s: %v", code, err)
		}
	}
	adapter.resolve = func(string, string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: "mock", ID: "m", Name: "x"}, SystemPromptUpdate: "sometimes"}, nil
	}
	if _, err := runtime.ResolveModelInfo(nil, "mock", "m"); err == nil || !strings.Contains(err.Error(), "system prompt update mode") {
		t.Fatalf("system prompt mode: %v", err)
	}
}

func TestCatalogDiscoveryAndMembership(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{}}
	adapter.catalog = func(provider string) ([]LlmModelInfo, error) {
		return []LlmModelInfo{{Provider: provider, ID: "a", Name: "A", InputModalities: []ModelModality{}}, {Provider: provider, ID: "b", Name: "B"}}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"plain"}, &fakeAdapter{}); err != nil {
		t.Fatal(err)
	}
	models, err := runtime.ListModels("mock")
	if err != nil || len(models) != 2 || models[0].InputModalities == nil {
		t.Fatalf("%+v %v", models, err)
	}
	if in, _ := runtime.IsModelInCatalog("mock", "b"); !in {
		t.Fatal("b not in catalog")
	}
	if in, _ := runtime.IsModelInCatalog("mock", "c"); in {
		t.Fatal("c in catalog")
	}
	if in, err := runtime.IsModelInCatalog("missing", "a"); in || err != nil {
		t.Fatal("unregistered provider")
	}
	if models, _ := runtime.ListModels("plain"); len(models) != 0 {
		t.Fatal("default catalog not empty")
	}
	adapter.catalog = func(provider string) ([]LlmModelInfo, error) {
		return []LlmModelInfo{{Provider: provider, ID: "a", Name: "A"}, {Provider: provider, ID: "a", Name: "A"}}, nil
	}
	if _, err := runtime.ListModels("mock"); codeOf(err) != "INVALID_CATALOG" {
		t.Fatalf("duplicate: %v", err)
	}
	if info, _ := runtime.ResolveModelInfo(nil, "plain", "x"); info.Name != "x" {
		t.Fatalf("default resolve %+v", info)
	}
	if policy, _ := runtime.ProviderRetryPolicy("plain"); policy.Mode != "normal" || policy.MaxRetries != 5 {
		t.Fatalf("default policy %+v", policy)
	}
	if runtime.ImageRequestPricing("plain", "x") != nil || runtime.ImageRequestPricing("missing", "x") != nil {
		t.Fatal("pricing")
	}
}

func TestLetsLlmStreamWaterfallListenersWrapTheStream(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{chunks: []StreamChunk{TextDeltaChunk(0, "inner")}}
	if _, err := runtime.RegisterAdapter(root, []string{"routed"}, adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := root.OnWaterfall(EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		options := args[0].(*GenerateOptions)
		// Route before the adapter is resolved.
		options.Provider = "routed"
		inner := next.Next().(ChunkStream)
		return ChunkStream(func(yield func(StreamChunk, error) bool) {
			if !yield(TextDeltaChunk(0, "outer"), nil) {
				return
			}
			for chunk, err := range inner {
				if !yield(chunk, err) {
					return
				}
			}
		})
	}); err != nil {
		t.Fatal(err)
	}
	chunks := collect(t, runtime.Stream(&GenerateOptions{Provider: "unrouted", Model: "m"}))
	if len(chunks) != 2 || chunks[0].Text != "outer" || chunks[1].Text != "inner" {
		t.Fatalf("%+v", chunks)
	}
}

func TestReplayStateIsKeptOnlyForTheSameAdapterInstance(t *testing.T) {
	root, runtime := bootRuntime(t)
	shared := &fakeAdapter{}
	other := &fakeAdapter{}
	if _, err := runtime.RegisterAdapter(root, []string{"a", "b"}, shared); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"c"}, other); err != nil {
		t.Fatal(err)
	}
	history := CreateAssistantMessage([]ContentBlock{TextBlock("x")}, AssistantProviderMetadata{Provider: "a", Model: "m", ReplayState: json.RawMessage(`{"id":1}`)})
	request := func(provider string) *GenerateOptions {
		return &GenerateOptions{Provider: provider, Model: "m", Messages: []Message{history, userInput("next")}}
	}
	collect(t, runtime.Stream(request("b")))
	collect(t, runtime.Stream(request("c")))
	if string(shared.seen[0].Messages[0].Source.ReplayState) != `{"id":1}` {
		t.Fatal("same adapter lost replay state")
	}
	stripped := other.seen[0].Messages[0]
	if stripped.Source.ReplayState != nil || stripped.Source.Provider != "a" || stripped.Source.Model != "m" || stripped.ID != history.ID {
		t.Fatalf("%+v", stripped)
	}
	if history.Source.ReplayState == nil {
		t.Fatal("caller history mutated")
	}
}

func TestProjectsFilesAndTextOnlyImagesBeforeDispatch(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []ModelModality{"text"}}}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	file := FileAttachmentRef{AttachmentID: "sha256:0123456789abcdef", Name: "notes.txt", Bytes: 12}
	image := ImageAttachmentRef{AttachmentID: "sha256:fedcba9876543210", MediaType: ImagePNG, Bytes: 10, Width: 2, Height: 2}
	message := Message{Role: RoleUser, Content: []ContentBlock{FileBlock(file), ImageBlock(image), TextBlock("look")}}
	collect(t, runtime.Stream(&GenerateOptions{Provider: "mock", Model: "m", Messages: []Message{message}}))
	got := adapter.seen[0].Messages[0].Content
	want := []string{
		`[File "notes.txt" (12 bytes, sha256:01234567) was uploaded, but the current execution environment cannot access a readable path. Report that limitation if its contents are needed; do not claim to have read it.]`,
		`[image omitted because this model accepts text only; attachment sha256:fedcba98]`,
		"look",
	}
	for i, text := range want {
		if got[i].Type != BlockText || got[i].Text != text {
			t.Fatalf("%d: %+v", i, got[i])
		}
	}
	if message.Content[0].Type != BlockFile {
		t.Fatal("caller message mutated")
	}
}

func TestLlmErrorFactsAndValidation(t *testing.T) {
	err := NewLlmError("no route", "NO_ADAPTER", nil)
	if err.Code != "NO_ADAPTER" || err.Name != "LlmError" || !IsHarnessError(err) || err.Failure.Message != "no route" {
		t.Fatalf("%+v", err)
	}
	for _, options := range []*LlmErrorOptions{{Status: intPtr(99)}, {ProviderRetryAfterMs: new(float64)}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("accepted %+v", options)
				}
			}()
			NewLlmError("x", "SERVER", options)
		}()
	}
	reraised := LlmErrorFromFailure(LlmFailure{Message: "custom", Code: "VENDOR_CODE"}, nil)
	if failure := NormalizeLlmFailure(reraised); failure.Code != "VENDOR_CODE" {
		t.Fatalf("%+v", failure)
	}
}

// ---------------------------------------------------------------------------
// Remaining service.spec.ts / topology.spec.ts cases (see PARITY.md).
// ---------------------------------------------------------------------------

func textScript() []StreamChunk {
	return []StreamChunk{
		BlockStartChunk(0, BlockText), TextDeltaChunk(0, "hi"), BlockEndChunk(0, TextBlock("hi")),
		FinishChunk(FinishReason{Kind: FinishStop}, nil),
	}
}

// ctxResolvingAdapter resolves exact model metadata from the caller's context.
type ctxResolvingAdapter struct {
	*fakeAdapter
	resolve func(ctx context.Context, provider, model string) (LlmResolvedModelInfo, error)
}

func (a *ctxResolvingAdapter) ResolveModel(ctx context.Context, provider, model string) (LlmResolvedModelInfo, error) {
	return a.resolve(ctx, provider, model)
}

// preparingAdapter binds exact model metadata and dispatch to one generation.
type preparingAdapter struct {
	*fakeAdapter
	generation func() string
	dispatched *string
}

func (a *preparingAdapter) PrepareCall(_ context.Context, provider, model string) (PreparedAdapterCall, error) {
	captured := a.generation()
	info := LlmResolvedModelInfo{
		LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []ModelModality{ModalityText}},
		Reasoning:    &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: ReasoningEffortID(captured), Name: captured}}},
	}
	return PreparedAdapterCall{Model: info, Stream: func(options *GenerateOptions) ChunkStream {
		*a.dispatched = captured
		return a.fakeAdapter.Stream(options)
	}}, nil
}

// catalogAdapter is the fuller fake: provider metadata, an advisory model
// catalog, and exact model resolution (DSH's CatalogAdapter).
type catalogAdapter struct {
	*fakeAdapter
	info     func(provider string) LlmProviderInfo
	catalog  func(provider string) ([]LlmModelInfo, error)
	resolve  func(provider, model string) (LlmResolvedModelInfo, error)
	contexts map[string]*LlmModelContext
}

func (a *catalogAdapter) ProviderInfo(provider string) LlmProviderInfo {
	if a.info == nil {
		return LlmProviderInfo{ID: provider, Name: provider}
	}
	return a.info(provider)
}

func (a *catalogAdapter) ListModels(provider string) ([]LlmModelInfo, error) {
	if a.catalog == nil {
		return nil, nil
	}
	return a.catalog(provider)
}

func (a *catalogAdapter) ResolveModel(_ context.Context, provider, model string) (LlmResolvedModelInfo, error) {
	if a.resolve != nil {
		return a.resolve(provider, model)
	}
	info := LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model}}
	info.Context = a.contexts[model]
	return info, nil
}

// pricingAdapter declares request-image pricing for selected routes.
type pricingAdapter struct {
	*fakeAdapter
	pricing func(provider, model string) LlmImageRequestPricing
}

func (a *pricingAdapter) ImageRequestPricing(provider, model string) LlmImageRequestPricing {
	return a.pricing(provider, model)
}

// targetingAdapter declares an image request projection.
type targetingAdapter struct {
	*fakeAdapter
	target ImageRequestTarget
}

func (a *targetingAdapter) ImageRequestTarget(string, string, ImageAttachmentRef) (ImageRequestTarget, error) {
	return a.target, nil
}

func TestProjectsFileBlocksThroughEveryHostPathOutcome(t *testing.T) {
	ref := FileAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("ab", 32)), Name: "notes.txt", Bytes: 3}
	hostPath := func(FileAttachmentRef) (string, bool, error) { return "/host/notes.txt", true, nil }
	thrower := func(FileAttachmentRef) (string, bool, error) { return "", false, errors.New("invalid ref") }
	cases := []struct {
		name        string
		attachments AttachmentHostPaths
		mapper      ProcessPathMapper
		expect      string
		withPath    bool
	}{
		{"native tools under read-only permission receive the mapped read path", fakeAttachmentStore{fileHostPath: hostPath},
			fakePathMapper(func(string) (string, bool) { return "/sandbox/notes.txt", true }), `"/sandbox/notes.txt"`, true},
		{"Code Mode under workspace-write permission receives the same mapped read path", fakeAttachmentStore{fileHostPath: hostPath},
			fakePathMapper(func(string) (string, bool) { return "/code-sandbox/notes.txt", true }), `"/code-sandbox/notes.txt"`, true},
		{"missing attachment service", nil, nil, "current execution environment cannot access a readable path", false},
		{"provider without a host path", fakeAttachmentStore{fileHostPath: func(FileAttachmentRef) (string, bool, error) {
			return "", false, nil
		}}, nil, "current execution environment cannot access a readable path", false},
		{"invalid durable reference", fakeAttachmentStore{fileHostPath: thrower}, nil, "current execution environment cannot access a readable path", false},
		{"missing filesystem mapping", fakeAttachmentStore{fileHostPath: hostPath}, nil, "current execution environment cannot access a readable path", false},
	}
	for _, fixture := range cases {
		root, runtime := bootRuntime(t)
		if fixture.attachments != nil {
			if _, err := root.Provide(attachmentsKey, fixture.attachments); err != nil {
				t.Fatal(err)
			}
		}
		if fixture.mapper != nil {
			if _, err := root.Provide(fsKey, fixture.mapper); err != nil {
				t.Fatal(err)
			}
		}
		adapter := &fakeAdapter{chunks: textScript()}
		if _, err := runtime.RegisterAdapter(root, []string{"test-provider"}, adapter); err != nil {
			t.Fatal(err)
		}
		collect(t, runtime.Stream(&GenerateOptions{
			Provider: "test-provider", Model: "test-model",
			Messages: []Message{CreateUserMessage([]ContentBlock{FileBlock(ref)}, MessageSource{Kind: SourceUser})},
		}))
		projected := adapter.seen[0].Messages[0].Content[0]
		if projected.Type != BlockText || !strings.Contains(projected.Text, fixture.expect) {
			t.Fatalf("%s: %+v", fixture.name, projected)
		}
		if fixture.withPath && !strings.Contains(projected.Text, "include this saved path in the delegation prompt") {
			t.Fatalf("%s: missing delegation hint: %s", fixture.name, projected.Text)
		}
	}
}

func TestDiscoversDetachedProviderAndAdvisoryModelMetadata(t *testing.T) {
	root, runtime := bootRuntime(t)
	provider := LlmProviderInfo{ID: "catalog", Name: "Catalog Provider"}
	model := LlmModelInfo{Provider: "catalog", ID: "fast", Name: "Fast", Description: "Low latency", InputModalities: []ModelModality{ModalityText}}
	adapter := &catalogAdapter{fakeAdapter: &fakeAdapter{}}
	adapter.info = func(string) LlmProviderInfo { return provider }
	adapter.catalog = func(string) ([]LlmModelInfo, error) { return []LlmModelInfo{model}, nil }
	if _, err := runtime.RegisterAdapter(root, []string{"catalog"}, adapter); err != nil {
		t.Fatal(err)
	}
	if got := runtime.ListProviders(); !reflect.DeepEqual(got, []LlmProviderInfo{provider}) {
		t.Fatalf("%+v", got)
	}
	models, err := runtime.ListModels("catalog")
	if err != nil || mustJSONTest(t, models) != mustJSONTest(t, []LlmModelInfo{model}) {
		t.Fatalf("%v %s", err, mustJSONTest(t, models))
	}
	// The returned list is detached from both the adapter's source and itself.
	models[0].Name = "mutated"
	models[0].InputModalities[0] = ModalityImage
	providers := runtime.ListProviders()
	providers[0].Name = "mutated"
	provider.Name = "source mutated"
	model.Name = "source mutated"
	if got := runtime.ListProviders(); !reflect.DeepEqual(got, []LlmProviderInfo{{ID: "catalog", Name: "Catalog Provider"}}) {
		t.Fatalf("%+v", got)
	}
	again, err := runtime.ListModels("catalog")
	if err != nil || len(again) != 1 || again[0].Name != "source mutated" || again[0].InputModalities[0] != ModalityText {
		t.Fatalf("%v %+v", err, again)
	}
}

func TestDetachesAdvertisedModelBadgesIncludingTranslations(t *testing.T) {
	root, runtime := bootRuntime(t)
	translated := LlmModelBadge{Text: packagemanifest.Translations("en", "New", "zh", "新"), Tone: "info"}
	literal := LlmModelBadge{Text: packagemanifest.PlainText("1017"), Tone: "neutral"}
	adapter := &catalogAdapter{fakeAdapter: &fakeAdapter{}}
	adapter.catalog = func(string) ([]LlmModelInfo, error) {
		return []LlmModelInfo{
			{Provider: "catalog", ID: "new", Name: "New", Badge: &translated},
			{Provider: "catalog", ID: "dated", Name: "Dated", Badge: &literal},
		}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"catalog"}, adapter); err != nil {
		t.Fatal(err)
	}
	models, err := runtime.ListModels("catalog")
	if err != nil || len(models) != 2 {
		t.Fatalf("%v %+v", err, models)
	}
	if models[0].Badge == &translated || models[0].Badge.Text.Locales[0].Text != "New" {
		t.Fatalf("%+v", models[0].Badge)
	}
	models[0].Badge.Text.Locales[0].Text = "mutated"
	if again, _ := runtime.ListModels("catalog"); again[0].Badge.Text.Locales[0].Text != "New" {
		t.Fatalf("badge translation not detached: %+v", again[0].Badge)
	}
	if models[1].Badge == nil || models[1].Badge.Text.Text != "1017" {
		t.Fatalf("%+v", models[1].Badge)
	}
}

func TestResolvesDetachedModelContextIndependentlyOfTheCatalog(t *testing.T) {
	root, runtime := bootRuntime(t)
	source := &LlmModelContext{ContextWindow: 32000}
	adapter := &catalogAdapter{fakeAdapter: &fakeAdapter{}, contexts: map[string]*LlmModelContext{"unlisted": source}}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	resolved, err := runtime.ResolveModelInfo(nil, "route", "unlisted")
	if err != nil || resolved.Context == nil || resolved.Context.ContextWindow != 32000 {
		t.Fatalf("%v %+v", err, resolved)
	}
	source.ContextWindow = 64000
	if resolved.Context.ContextWindow != 32000 {
		t.Fatalf("context shared with the adapter source: %+v", resolved.Context)
	}
	other, err := runtime.ResolveModelInfo(nil, "route", "other")
	if err != nil || mustJSONTest(t, other) != `{"provider":"route","id":"other","name":"other"}` {
		t.Fatalf("%v %s", err, mustJSONTest(t, other))
	}
}

func TestPinsOneAdapterRegistrationAcrossResolutionAndDispatch(t *testing.T) {
	root, runtime := bootRuntime(t)
	first := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	var handle *AdapterRegistrationHandle
	second := &fakeAdapter{chunks: textScript()}
	first.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		// The route is released and re-registered while resolution is in flight.
		handle.Dispose()
		if _, err := runtime.RegisterAdapter(root, []string{"route"}, second); err != nil {
			return LlmResolvedModelInfo{}, err
		}
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model},
			Reasoning: &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "high", Name: "High"}}, DefaultEffort: "high"}}, nil
	}
	var err error
	if handle, err = runtime.RegisterAdapter(root, []string{"route"}, first); err != nil {
		t.Fatal(err)
	}
	collect(t, runtime.Stream(&GenerateOptions{Provider: "route", Model: "model"}))
	if len(first.seen) != 1 || first.seen[0].ReasoningEffort != "high" {
		t.Fatalf("first adapter dispatched %+v", first.seen)
	}
	if len(second.seen) != 0 {
		t.Fatalf("second adapter dispatched %+v", second.seen)
	}
}

func TestResolvesReasoningDefaultsAfterRoutingMiddleware(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model},
			Reasoning: &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "standard", Name: "Standard"}}, DefaultEffort: "standard"}}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"routed"}, adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := root.OnWaterfall(EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		args[0].(*GenerateOptions).Provider = "routed"
		return next.Next()
	}); err != nil {
		t.Fatal(err)
	}
	collect(t, runtime.Stream(&GenerateOptions{Provider: "initial", Model: "model"}))
	if adapter.seen[0].ReasoningEffort != "standard" {
		t.Fatalf("routed dispatch %+v", adapter.seen[0])
	}
	// A request that is already routed resolves the same default.
	collect(t, runtime.Stream(&GenerateOptions{Provider: "routed", Model: "model"}))
	if adapter.seen[1].ReasoningEffort != "standard" {
		t.Fatalf("direct dispatch %+v", adapter.seen[1])
	}
}

func TestRejectsConfigurationFailuresBeforeDispatch(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{chunks: textScript()}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("configuration unavailable")
	if _, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "route", Model: "model"}, func(LlmCallControls, LlmResolvedModelInfo) (LlmCallControls, error) {
		return LlmCallControls{}, failure
	}); !errors.Is(err, failure) {
		t.Fatalf("callback failure %v", err)
	}
	if _, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "route", Model: "model"}, func(LlmCallControls, LlmResolvedModelInfo) (LlmCallControls, error) {
		return LlmCallControls{ReasoningEffort: "unsupported"}, nil
	}); codeOf(err) != "UNSUPPORTED_REASONING_EFFORT" {
		t.Fatalf("unsupported effort %v", err)
	}
	if len(adapter.seen) != 0 {
		t.Fatalf("dispatched %+v", adapter.seen)
	}
}

func TestSkipsConfigurationWhenCancellationPrecedesOrInterruptsLookup(t *testing.T) {
	root, runtime := bootRuntime(t)
	lookups, configurations := 0, 0
	failure := errors.New("cancelled preparation")
	signal, cancel := context.WithCancelCause(context.Background())
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		lookups++
		cancel(failure)
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	configure := func(controls LlmCallControls, _ LlmResolvedModelInfo) (LlmCallControls, error) {
		configurations++
		return controls, nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := runtime.PrepareCall(signal, LlmCallConfig{Provider: "route", Model: "model"}, configure); !errors.Is(err, failure) {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
	}
	if lookups != 1 || configurations != 0 || len(adapter.seen) != 0 {
		t.Fatalf("lookups %d configurations %d dispatched %+v", lookups, configurations, adapter.seen)
	}
}

func TestRejectsCancellationRaisedDuringConfiguration(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &fakeAdapter{chunks: textScript()}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("cancelled configuration")
	signal, cancel := context.WithCancelCause(context.Background())
	if _, err := runtime.PrepareCall(signal, LlmCallConfig{Provider: "route", Model: "model"}, func(controls LlmCallControls, _ LlmResolvedModelInfo) (LlmCallControls, error) {
		cancel(failure)
		return controls, nil
	}); !errors.Is(err, failure) {
		t.Fatalf("%v", err)
	}
	if len(adapter.seen) != 0 {
		t.Fatalf("dispatched %+v", adapter.seen)
	}
}

func TestReusesOneExactModelLookupForPreparedConfigAndContext(t *testing.T) {
	root, runtime := bootRuntime(t)
	resolutions := 0
	source := &LlmModelContext{ContextWindow: 128000}
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		resolutions++
		reasoning := &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "high", Name: "High"}}, DefaultEffort: "high"}
		if model == "no-default" {
			reasoning = &LlmModelReasoningInfo{Efforts: []LlmReasoningEffortInfo{{ID: "high", Name: "High"}}}
		}
		return LlmResolvedModelInfo{
			LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model, Description: "Resolved model"},
			Context:      source, Reasoning: reasoning,
		}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	prepared, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "route", Model: "model"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	source.ContextWindow = 64000
	if prepared.Config.ReasoningEffort != "high" || prepared.Context == nil || prepared.Context.ContextWindow != 128000 {
		t.Fatalf("%+v", prepared)
	}
	stream, err := prepared.Stream(&GenerateOptions{Provider: "route", Model: "model", ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, stream)
	if resolutions != 1 {
		t.Fatalf("resolutions %d", resolutions)
	}
	noDefault, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "route", Model: "no-default"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mustJSONTest(t, noDefault.Config) != `{"provider":"route","model":"no-default"}` ||
		noDefault.Context == nil || noDefault.Context.ContextWindow != 64000 || resolutions != 2 {
		t.Fatalf("%+v resolutions %d", noDefault, resolutions)
	}
}

func TestBindsAdapterCapabilitiesAndDispatchToOnePreparedGeneration(t *testing.T) {
	root, runtime := bootRuntime(t)
	generation := "first"
	dispatched := ""
	adapter := &preparingAdapter{
		fakeAdapter: &fakeAdapter{chunks: textScript()},
		generation:  func() string { return generation },
		dispatched:  &dispatched,
	}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	prepared, err := runtime.PrepareCall(nil, LlmCallConfig{Provider: "route", Model: "model"}, func(controls LlmCallControls, model LlmResolvedModelInfo) (LlmCallControls, error) {
		controls.ReasoningEffort = model.Reasoning.Efforts[0].ID
		return controls, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	generation = "second"
	if prepared.Config.ReasoningEffort != "first" || !reflect.DeepEqual(prepared.InputModalities, []ModelModality{ModalityText}) {
		t.Fatalf("%+v", prepared)
	}
	stream, err := prepared.Stream(&GenerateOptions{Provider: "route", Model: "model", ReasoningEffort: "first"})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, stream)
	if dispatched != "first" {
		t.Fatalf("dispatched through %q", dispatched)
	}
}

func TestProjectsHistoricalImagesOnlyAfterTheLoopVisibleWaterfall(t *testing.T) {
	root, runtime := bootRuntime(t)
	adapter := &resolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	adapter.resolve = func(provider, model string) (LlmResolvedModelInfo, error) {
		return LlmResolvedModelInfo{LlmModelInfo: LlmModelInfo{Provider: provider, ID: model, Name: model, InputModalities: []ModelModality{ModalityText}}}, nil
	}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	var waterfall []*GenerateOptions
	if _, err := root.OnWaterfall(EventStream, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		waterfall = append(waterfall, args[0].(*GenerateOptions))
		return next.Next()
	}); err != nil {
		t.Fatal(err)
	}
	ref := ImageAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: ImagePNG, Bytes: 3, Width: 1, Height: 1}
	collect(t, runtime.Stream(&GenerateOptions{
		Provider: "route", Model: "text-only",
		Messages: []Message{CreateUserMessage([]ContentBlock{ImageBlock(ref)}, MessageSource{Kind: "test"})},
	}))
	if len(waterfall) != 1 || waterfall[0].Messages[0].Content[0].Type != BlockImage {
		t.Fatalf("waterfall saw %+v", waterfall)
	}
	if got := adapter.seen[0].Messages[0].Content[0]; got.Type != BlockText ||
		got.Text != `[image omitted because this model accepts text only; attachment sha256:aaaaaaaa]` {
		t.Fatalf("adapter saw %+v", got)
	}
}

func TestPassesCancellationThroughExactModelResolution(t *testing.T) {
	root, runtime := bootRuntime(t)
	started := make(chan struct{})
	adapter := &ctxResolvingAdapter{fakeAdapter: &fakeAdapter{chunks: textScript()}}
	adapter.resolve = func(ctx context.Context, _ string, _ string) (LlmResolvedModelInfo, error) {
		close(started)
		<-ctx.Done()
		return LlmResolvedModelInfo{}, context.Cause(ctx)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"route"}, adapter); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runtime.ResolveCallConfig(signal, LlmCallConfig{Provider: "route", Model: "model"})
		done <- err
	}()
	<-started
	reason := errors.New("cancel reasoning")
	cancel(reason)
	if err := <-done; !errors.Is(err, reason) {
		t.Fatalf("%v", err)
	}
}

func TestDispatchesIdentityFreeInputBesideDurableAssistantHistory(t *testing.T) {
	root, runtime := bootRuntime(t)
	if _, err := runtime.RegisterAdapter(root, []string{"historical"}, &fakeAdapter{chunks: textScript()}); err != nil {
		t.Fatal(err)
	}
	target := &fakeAdapter{chunks: textScript()}
	if _, err := runtime.RegisterAdapter(root, []string{"target"}, target); err != nil {
		t.Fatal(err)
	}
	input := Message{Role: RoleUser, Content: []ContentBlock{TextBlock("summarize")}}
	assistant := CreateAssistantMessage([]ContentBlock{TextBlock("old response")},
		AssistantProviderMetadata{Provider: "historical", Model: "old-model", ReplayState: json.RawMessage(`{"private":"state"}`)})
	collect(t, runtime.Stream(&GenerateOptions{Provider: "target", Model: "new-model", Messages: []Message{assistant, input}}))
	seen := target.seen[0].Messages
	if len(seen) != 2 || mustJSONTest(t, seen[1]) != mustJSONTest(t, input) {
		t.Fatalf("%s", mustJSONTest(t, seen))
	}
	if mustJSONTest(t, seen[0]) != `{"role":"assistant","id":"`+string(assistant.ID)+`","content":[{"type":"text","text":"old response"}],"source":{"kind":"model","provider":"historical","model":"old-model"}}` {
		t.Fatalf("%s", mustJSONTest(t, seen[0]))
	}
	if string(assistant.Source.ReplayState) != `{"private":"state"}` {
		t.Fatalf("caller history mutated: %s", mustJSONTest(t, assistant))
	}
}

func TestReplacesARouteSetInOneEvent(t *testing.T) {
	root, runtime := bootRuntime(t)
	var observed [][]LlmProviderInfo
	handle, err := runtime.RegisterAdapter(root, []string{"a"}, &fakeAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.On(EventAdaptersUpdated, func([]cordis.Value) cordis.EventResult {
		observed = append(observed, runtime.ListProviders())
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	if err := handle.Replace([]string{"a"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(observed, [][]LlmProviderInfo{{{"a", "a"}}}) {
		t.Fatalf("%+v", observed)
	}
}

func TestWithdrawsDirectoryEntriesWhenTheOwningFiberDisposes(t *testing.T) {
	root, runtime := bootRuntime(t)
	entry := LlmConfigurableProvider{Provider: "openai", DisplayName: "OpenAI", SettingsNs: "llm-pi-ai", SettingsPath: []string{"providers", "openai"}}
	fiber, err := root.Plugin(pluginFunc(func(ctx cordis.Context) error {
		_, err := runtime.RegisterConfigurableProviders(ctx, []LlmConfigurableProvider{entry})
		return err
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(runtime.ListConfigurableProviders()) != 1 {
		t.Fatal("not registered")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if listed := runtime.ListConfigurableProviders(); len(listed) != 0 {
		t.Fatalf("%+v", listed)
	}
}

func TestResolvesImageRequestPricingOnlyForDeclaringAdapters(t *testing.T) {
	root, runtime := bootRuntime(t)
	pricing := testPricing{}
	owner := &pricingAdapter{fakeAdapter: &fakeAdapter{}, pricing: func(provider, model string) LlmImageRequestPricing {
		if provider == "a" && model == "vision" {
			return pricing
		}
		return nil
	}}
	handle, err := runtime.RegisterAdapter(root, []string{"a"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(root, []string{"plain"}, &fakeAdapter{}); err != nil {
		t.Fatal(err)
	}
	if got := runtime.ImageRequestPricing("a", "vision"); got != pricing {
		t.Fatalf("%+v", got)
	}
	if runtime.ImageRequestPricing("a", "other") != nil || runtime.ImageRequestPricing("plain", "vision") != nil ||
		runtime.ImageRequestPricing("missing", "vision") != nil {
		t.Fatal("undeclared pricing resolved")
	}
	handle.Dispose()
	if runtime.ImageRequestPricing("a", "vision") != nil {
		t.Fatal("disposed route still priced")
	}
}

type testPricing struct{}

func (testPricing) PriceImages(images []ContentBlock) []LlmImageRequestPrice { return nil }

func TestDelegatesImageCoordinateProjections(t *testing.T) {
	root, runtime := bootRuntime(t)
	image := ImageAttachmentRef{AttachmentID: AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: ImagePNG, Bytes: 200, Width: 640, Height: 480}
	if _, err := runtime.RegisterAdapter(root, []string{"identity"}, &fakeAdapter{}); err != nil {
		t.Fatal(err)
	}
	identity, err := runtime.ImageRequestTarget("identity", "vision", image)
	if err != nil || identity != (ImageRequestTarget{Width: 640, Height: 480, MaxImageBytes: 200, ImageTargetBytes: 200}) {
		t.Fatalf("%+v %v", identity, err)
	}
	resized := ImageRequestTarget{Width: 320, Height: 240, MaxImageBytes: 100, ImageTargetBytes: 100}
	if _, err := runtime.RegisterAdapter(root, []string{"resized"}, &targetingAdapter{fakeAdapter: &fakeAdapter{}, target: resized}); err != nil {
		t.Fatal(err)
	}
	if got, err := runtime.ImageRequestTarget("resized", "vision", image); err != nil || got != resized {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := runtime.ImageRequestTarget("absent", "vision", image); codeOf(err) != "NO_ADAPTER" {
		t.Fatalf("%v", err)
	}
}
