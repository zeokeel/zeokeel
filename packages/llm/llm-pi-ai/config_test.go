package llmpiai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func TestResolveProfilesRejectsInvalidScalars(t *testing.T) {
	cases := map[string]struct {
		profile map[string]any
		message string
	}{
		"baseURL":   {map[string]any{"baseURL": ""}, `llm-pi-ai: provider "p" has an empty baseURL`},
		"provider":  {map[string]any{"provider": "x"}, `llm-pi-ai: provider "p" sets "provider", which moved to the providers dict key`},
		"retries":   {map[string]any{"maxRetries": 2.0}, "were removed; compose agent recovery with dsh-llm-retry"},
		"header":    {map[string]any{"headers": map[string]any{"bad name": "v"}}, `header "bad name" is not valid for Fetch`},
		"quantum":   {map[string]any{"maxRequestImages": 2.0, "imageOffloadCountQuantum": 3.0}, "imageOffloadCountQuantum must be a positive safe integer no greater than maxRequestImages"},
		"budget":    {map[string]any{"maxRequestImageBytes": 7.0}, "must allow four base64 bytes per requestImageBudgetCount"},
		"input":     {map[string]any{"defaultInput": []any{}}, "defaultInput must name at least one modality"},
		"maxImage":  {map[string]any{"maxImageBytes": 1.0}, "must use requestImageMaxBytes"},
		"streamMax": {map[string]any{"streamIdleTimeoutMs": 3e9}, "no greater than 2147483647"},
	}
	for name, c := range cases {
		_, _, err := resolveProfiles(map[string]any{"p": c.profile}, false)
		if err == nil || !strings.Contains(err.Error(), c.message) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, _, err := resolveProfiles([]any{}, false); err == nil || !strings.Contains(err.Error(), "providers is now a dict") {
		t.Errorf("array: err = %v", err)
	}
}

func TestCatalogErrorsAreStrictOrDeferred(t *testing.T) {
	providers := map[string]any{"custom": map[string]any{"baseURL": "http://x", "models": []any{map[string]any{"id": "m"}}}}
	if _, _, err := resolveProfiles(providers, true); err == nil || !strings.Contains(err.Error(), `model "m" needs an api`) {
		t.Fatalf("strict err = %v", err)
	}
	resolved, _, err := resolveProfiles(providers, false)
	if err != nil {
		t.Fatal(err)
	}
	profile := resolved["custom"]
	if profile.modelErrors["m"] == "" || profile.catalogError == nil || *profile.catalogError != profile.modelErrors["m"] {
		t.Fatalf("profile = %+v", profile)
	}
	if err := AssertServiceable(providers, providers); err != nil {
		t.Fatalf("unchanged profiles must not be re-validated: %v", err)
	}
	if err := AssertServiceable(providers, nil); err == nil {
		t.Fatal("changed invalid profile must fail")
	}
}

func TestCompatGates(t *testing.T) {
	base := func(compat map[string]any, api string) map[string]any {
		return map[string]any{"x": map[string]any{"api": api, "baseURL": "http://x", "compat": compat, "models": []any{map[string]any{"id": "m"}}}}
	}
	_, _, err := resolveProfiles(base(map[string]any{"zaiToolStream": true}, "openai-completions"), true)
	if err == nil || !strings.Contains(err.Error(), `route sets compat "zaiToolStream", which is not configurable here`) {
		t.Fatalf("withheld: %v", err)
	}
	_, _, err = resolveProfiles(base(map[string]any{"nonsense": true}, "openai-completions"), true)
	if err == nil || !strings.Contains(err.Error(), "which no wire protocol declares") {
		t.Fatalf("unknown: %v", err)
	}
	_, _, err = resolveProfiles(base(map[string]any{"supportsStore": nil}, "openai-completions"), true)
	if err == nil || !strings.Contains(err.Error(), "with no value") {
		t.Fatalf("valueless: %v", err)
	}
	_, _, err = resolveProfiles(base(map[string]any{"supportsStore": true}, "anthropic-messages"), true)
	if err == nil || !strings.Contains(err.Error(), `sets compat "supportsStore", but no model on the route speaks a protocol that takes it`) {
		t.Fatalf("unused: %v", err)
	}
	resolved, _, err := resolveProfiles(base(map[string]any{"supportsDeveloperRole": false, "maxTokensField": "max_tokens"}, "openai-completions"), true)
	if err != nil {
		t.Fatal(err)
	}
	model := resolved["x"].piProvider.Models[0]
	if model.compatString("maxTokensField") != "max_tokens" || model.compatBool("supportsDeveloperRole") == nil {
		t.Fatalf("compat = %s", jsStringify(model.Compat))
	}
}

func TestReasoningEffortsBuildThinkingLevelMap(t *testing.T) {
	providers := map[string]any{"x": map[string]any{"api": "openai-completions", "baseURL": "http://x", "models": []any{
		map[string]any{"id": "m", "reasoningEfforts": map[string]any{"off": nil, "high": "max"}},
	}}}
	resolved, _, err := resolveProfiles(providers, true)
	if err != nil {
		t.Fatal(err)
	}
	model := resolved["x"].piProvider.Models[0]
	levels := getSupportedThinkingLevels(model)
	if strings.Join(levels, ",") != "off,high" || *model.ThinkingLevelMap["high"] != "max" {
		t.Fatalf("levels = %v", levels)
	}
	bad := map[string]any{"x": map[string]any{"api": "openai-completions", "baseURL": "http://x", "models": []any{
		map[string]any{"id": "m", "reasoningEfforts": map[string]any{"off": nil}},
	}}}
	if _, _, err := resolveProfiles(bad, true); err == nil || !strings.Contains(err.Error(), `offers no level beyond "off"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestModelOverridesOnCatalogRoute(t *testing.T) {
	id := catalogModels("deepseek")[0].ID
	resolved, _, err := resolveProfiles(map[string]any{"deepseek": map[string]any{"modelOverrides": map[string]any{id: map[string]any{"name": "Renamed", "maxTokens": 99.0}}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	profile := resolved["deepseek"]
	var found *piModel
	for _, m := range profile.piProvider.Models {
		if m.ID == id {
			found = m
		}
	}
	if found == nil || found.Name != "Renamed" || found.MaxTokens != 99 || profile.configuredMaxTokens[id] != 99 {
		t.Fatalf("model = %+v", found)
	}
	_, _, err = resolveProfiles(map[string]any{"deepseek": map[string]any{"modelOverrides": map[string]any{"ghost": map[string]any{}}}}, true)
	if err == nil || !strings.Contains(err.Error(), `modelOverrides names "ghost"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnsupportedAPIIsCatalogError(t *testing.T) {
	_, _, err := resolveProfiles(map[string]any{"x": map[string]any{"api": "mistral-conversations", "baseURL": "http://x", "models": []any{map[string]any{"id": "m"}}}}, true)
	if err == nil || !strings.Contains(err.Error(), `names api "mistral-conversations", which this build cannot serve; supported protocols are openai-completions, openai-responses, anthropic-messages, google-generative-ai`) {
		t.Fatalf("err = %v", err)
	}
}

func TestCatalogProviderIndex(t *testing.T) {
	ids := strings.Join(catalogProviderIDs(), ",")
	if !strings.Contains(ids, "anthropic") || strings.Contains(ids, "typesafe") {
		t.Fatalf("ids = %s", ids)
	}
	entries := directoryEntries(&profileSet{byRoute: map[string]*resolvedProfile{}}, "llm-pi-ai")
	var openai *llm.LlmConfigurableProvider
	for i := range entries {
		if entries[i].Provider == "openai" {
			openai = &entries[i]
		}
	}
	if openai == nil || openai.NativeAuth == nil || openai.NativeAuth.Env[0] != "OPENAI_API_KEY" || openai.DefaultBaseURL != "https://api.openai.com/v1" || *openai.Declared {
		t.Fatalf("openai = %+v", openai)
	}
}

func TestDiscoveryReadsListingsAndCatalog(t *testing.T) {
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"a","context_length":1000,"top_provider":{"max_completion_tokens":50}},{"name":"no id"}]}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	models, err := discoverModels(server.Client(), context.Background(), llm.LlmModelDiscoveryRequest{BaseURL: server.URL + "/v1/", APIKey: "k"}, nil)
	if err != nil || len(models) != 1 || models[0].ID != "a" || *models[0].ContextWindow != 1000 || *models[0].MaxTokens != 50 || gotAuth != "Bearer k" {
		t.Fatalf("models = %+v, err = %v, auth = %q", models, err, gotAuth)
	}
	_, err = discoverModels(server.Client(), context.Background(), llm.LlmModelDiscoveryRequest{BaseURL: server.URL + "/x"}, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "answered 403; check the API key") {
		t.Fatalf("err = %v", err)
	}
	installed, err := discoverModels(server.Client(), context.Background(), llm.LlmModelDiscoveryRequest{Provider: "deepseek"}, nil)
	if err != nil || len(installed) == 0 {
		t.Fatalf("installed = %v, %v", installed, err)
	}
	if _, err := discoverModels(server.Client(), context.Background(), llm.LlmModelDiscoveryRequest{BaseURL: "http://x", API: "mistral-conversations"}, nil); err == nil || !strings.Contains(err.Error(), "has no model listing") {
		t.Fatalf("err = %v", err)
	}
}

func TestStreamIdleTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", server.URL, map[string]any{"streamIdleTimeoutMs": 50.0})}, server.Client())
	start := time.Now()
	_, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "local", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	le, ok := err.(*llm.LlmError)
	if !ok || le.Failure.Code != "TIMEOUT" || le.Failure.Message != "pi-ai stream idle timeout after 50ms" || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v", err)
	}
}
