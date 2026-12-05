// Port of the mounted-provider cases of DSH
// packages/llm/llm-deepseek/tests/runtime.spec.ts `plugin registration and
// config`: the shipping api-key row registers the route (and withdraws it on
// dispose), publishes its retry policy, advertises the built-in catalog, and
// resolves the key and the endpoint from the launch environment — while a
// configuration the resolver rejects never registers anything.

package llmdeepseek_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// routeMount is the spec's `harness(baseURL, config)` composition: the llm
// service, the auth service, and the shipping api-key row.
type routeMount struct {
	root    cordis.Context
	runtime *llm.LlmRuntime
	fiber   *cordis.Fiber
}

// mountRouteLayers boots the route over the given launch environment layers.
// The process environment is cleared first, so only the layers and the row
// configuration supply values (DSH's `vi.stubEnv` + `createLaunchEnvironmentSnapshot`).
func mountRouteLayers(t *testing.T, layers []launchenvironment.LaunchEnvironmentLayerInput, config map[string]any) (*routeMount, error) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DEEPSEEK_BASE_URL", "")
	names := map[string]bool{}
	for _, layer := range layers {
		for name, value := range layer.Values {
			// The credential fallback reads the process environment (DSH's
			// `vi.stubEnv`); every other name resolves through the snapshot.
			if layer.Source == launchenvironment.SourceProcess {
				t.Setenv(name, value)
				continue
			}
			if !names[name] {
				names[name] = true
				t.Setenv(name, "")
			}
		}
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot(layers)
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []cordis.Plugin{llm.Plugin{}, deepseekauth.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	fiber, err := root.Plugin(llmdeepseekapikey.Plugin{}, config)
	if err != nil {
		return nil, err
	}
	// The kernel records an activation failure on the fiber instead of
	// returning it: a refused configuration must surface as the mount error.
	if !fiber.IsActive() {
		if activationErr := fiber.Error(); activationErr != nil {
			return nil, activationErr
		}
		return nil, errors.New("llm-deepseek-api-key: the route row did not activate")
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok {
		t.Fatal("llm not live")
	}
	return &routeMount{root: root, runtime: runtime, fiber: fiber}, nil
}

// request drives one model call through the mounted route.
func (m *routeMount) request(t *testing.T, options *llm.GenerateOptions) *llm.FinishReason {
	t.Helper()
	return assemble(t, m.runtime, options)
}

// mountRoute boots the route with one process-like environment layer.
func mountRoute(t *testing.T, environment map[string]string, config map[string]any) *routeMount {
	t.Helper()
	mount, err := mountRouteLayers(t, []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: environment},
	}, config)
	if err != nil {
		t.Fatal(err)
	}
	return mount
}

// TestRegistersTheDeepSeekProviderAndUnregistersOnDispose is DSH's `registers
// the deepseek provider and unregisters on dispose (HMR safety)`.
func TestRegistersTheDeepSeekProviderAndUnregistersOnDispose(t *testing.T) {
	mount := mountRoute(t, map[string]string{"DEEPSEEK_API_KEY": "test-key"}, map[string]any{"baseURL": "http://127.0.0.1:1"})
	if got := mount.runtime.ListProviders(); !reflect.DeepEqual(got, []llm.LlmProviderInfo{{ID: "deepseek-official", Name: "DeepSeek API"}}) {
		t.Fatalf("%+v", got)
	}
	directory := mount.runtime.ListConfigurableProviders()
	if len(directory) != 1 || directory[0].Provider != "deepseek-official" || directory[0].DisplayName != "DeepSeek API" ||
		directory[0].SettingsNs != "llm-deepseek-api-key" || len(directory[0].SettingsPath) != 0 {
		t.Fatalf("%+v", directory)
	}
	if err := mount.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := mount.runtime.ListProviders(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if got := mount.runtime.ListConfigurableProviders(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// TestRegistersRetryPolicyFromTheProviderConfig is DSH's `registers retryPolicy
// from the provider config`.
func TestRegistersRetryPolicyFromTheProviderConfig(t *testing.T) {
	mount := mountRoute(t, nil, map[string]any{
		"baseURL": "http://127.0.0.1:1",
		"retryPolicy": map[string]any{
			"mode":    "always",
			"backoff": map[string]any{"initialDelayMs": 25.0, "maxDelayMs": 100.0, "jitterRatio": 0.2},
		},
	})
	policy, err := mount.runtime.ProviderRetryPolicy("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	if policy.Mode != "always" || policy.InitialDelayMs != 25 || policy.MaxDelayMs != 100 || policy.JitterRatio != 0.2 {
		t.Fatalf("%+v", policy)
	}
}

// TestAdvertisesTheDefaultModelsWithAnAPIKey is DSH's `owns the deepseek
// provider and advertises the default models` together with `uses the default
// model catalog when apply is called directly`.
func TestAdvertisesTheDefaultModelsWithAnAPIKey(t *testing.T) {
	mount := mountRoute(t, map[string]string{"DEEPSEEK_API_KEY": "catalog-fixture-key"}, map[string]any{"baseURL": "http://127.0.0.1:1"})
	models, err := mount.runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	want := []llm.LlmModelInfo{
		{Provider: "deepseek-official", ID: "deepseek-flash", Name: "DeepSeek-V4.1-Flash",
			InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage}},
		{Provider: "deepseek-official", ID: "deepseek-v4-pro", Name: "DeepSeek-V4-Pro",
			Description:     "Stronger agentic coding, knowledge, and difficult reasoning; suited to complex or quality-critical tasks at higher cost.",
			InputModalities: []llm.ModelModality{llm.ModalityText}},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("%+v", models)
	}
	info, err := mount.runtime.ResolveModelInfo(context.Background(), "deepseek-official", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "DeepSeek-V4.1-Flash" || info.SystemPromptUpdate != llm.SystemPromptUpdateInHistory ||
		info.Context == nil || info.Context.ContextWindow != 1_048_576 ||
		info.DefaultMaxTokens == nil || *info.DefaultMaxTokens != 256_000 ||
		info.Reasoning == nil || info.Reasoning.DefaultEffort != "high" || len(info.Reasoning.Efforts) != 4 {
		t.Fatalf("%+v", info)
	}
}

// TestRejectsConfiguredReasoningEffortWhenThinkingIsDisabled is DSH's `rejects
// configured reasoning effort %s when thinking is disabled`: the row refuses to
// activate and registers no provider.
func TestRejectsConfiguredReasoningEffortWhenThinkingIsDisabled(t *testing.T) {
	for _, effort := range []string{"low", "high", "max"} {
		mount, err := mountRouteLayers(t, nil, map[string]any{
			"baseURL": "http://127.0.0.1:1", "thinking": "disabled", "reasoningEffort": effort,
		})
		if err == nil || !strings.Contains(err.Error(), `only reasoningEffort "off"`) {
			t.Fatalf("%s: %v", effort, err)
		}
		if mount != nil {
			t.Fatalf("%s: a refused configuration mounted a route", effort)
		}
	}
}

// TestReadsTheAmbientAPIKeyAndBaseURL is DSH's `reads the ambient variable when
// no credentials seam is mounted` and `uses DEEPSEEK_BASE_URL when config omits
// baseURL`.
func TestReadsTheAmbientAPIKeyAndBaseURL(t *testing.T) {
	server := startMessagesServer(t, compositionSSE)
	mount := mountRoute(t, map[string]string{
		"DEEPSEEK_API_KEY": "ambient-key", "DEEPSEEK_BASE_URL": server.URL(),
	}, map[string]any{})
	mount.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if server.count() != 1 || server.header(0).Get("x-api-key") != "ambient-key" {
		t.Fatalf("requests %d, key %q", server.count(), server.header(0).Get("x-api-key"))
	}
}

// TestPrefersExplicitConfigOverTheEnvironment is DSH's `prefers explicit config
// over env for key and base URL`.
func TestPrefersExplicitConfigOverTheEnvironment(t *testing.T) {
	explicit := startMessagesServer(t, compositionSSE)
	mount := mountRoute(t, map[string]string{
		"DEEPSEEK_API_KEY": "env-key", "DEEPSEEK_BASE_URL": "http://127.0.0.1:1",
	}, map[string]any{"baseURL": explicit.URL()})
	mount.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if explicit.count() != 1 {
		t.Fatalf("the explicit endpoint got %d requests", explicit.count())
	}
}

// TestUsesTheBaseURLFromAnyEnvironmentLayer is DSH's `takes DEEPSEEK_BASE_URL
// from any environment layer, with explicit config still on top`.
func TestUsesTheBaseURLFromAnyEnvironmentLayer(t *testing.T) {
	// The layer order: a user-env value is outranked by a project-env value,
	// which is outranked by the process environment, and an explicit row
	// configuration outranks every layer.
	layered := startMessagesServer(t, compositionSSE)
	mount, err := mountRouteLayers(t, []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DEEPSEEK_BASE_URL": "http://127.0.0.1:1"}},
		{Source: launchenvironment.SourceProjectEnv, Path: "/work/.env", Values: map[string]string{"DEEPSEEK_BASE_URL": layered.URL()}},
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DEEPSEEK_API_KEY": "layer-key"}},
	}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if finish := mount.request(t, &llm.GenerateOptions{Model: "deepseek-flash"}); finish.Kind != llm.FinishStop {
		t.Fatalf("%+v", finish)
	}
	if layered.count() != 1 || layered.header(0).Get("x-api-key") != "layer-key" {
		t.Fatalf("requests %d, key %q", layered.count(), layered.header(0).Get("x-api-key"))
	}
	// A user-env value alone still routes.
	userOnly := startMessagesServer(t, compositionSSE)
	solo, err := mountRouteLayers(t, []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DEEPSEEK_BASE_URL": userOnly.URL()}},
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DEEPSEEK_API_KEY": "user-key"}},
	}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	solo.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if userOnly.count() != 1 || userOnly.header(0).Get("x-api-key") != "user-key" {
		t.Fatalf("requests %d, key %q", userOnly.count(), userOnly.header(0).Get("x-api-key"))
	}
}

// TestUsesThePublicBaseURLWithoutAnEndpointOverride is DSH's `uses the public
// Messages base URL without an endpoint override`: registration succeeds with
// neither a row baseURL nor an environment value.
func TestUsesThePublicBaseURLWithoutAnEndpointOverride(t *testing.T) {
	mount := mountRoute(t, map[string]string{"DEEPSEEK_API_KEY": "k"}, map[string]any{})
	if got := mount.runtime.ListProviders(); !reflect.DeepEqual(got, []llm.LlmProviderInfo{{ID: "deepseek-official", Name: "DeepSeek API"}}) {
		t.Fatalf("%+v", got)
	}
	connection, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{}, nil)
	if err != nil || connection.BaseURL != llmdeepseek.PublicBaseURL {
		t.Fatalf("%+v %v", connection, err)
	}
}

// TestFailsKeylessWithAnActionableCredentialGuidance is DSH's `loads keyless
// with an empty catalog and fails requests actionably` plus `treats an empty
// ambient variable as no key when no credentials seam is mounted`.
func TestFailsKeylessWithAnActionableCredentialGuidance(t *testing.T) {
	for _, environment := range []map[string]string{nil, {"DEEPSEEK_API_KEY": ""}} {
		mount := mountRoute(t, environment, map[string]any{"baseURL": "http://127.0.0.1:1"})
		models, err := mount.runtime.ListModels("deepseek-official")
		if err != nil || len(models) != 0 {
			t.Fatalf("%v %v", models, err)
		}
		finish := mount.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
		if finish.Kind != llm.FinishError || finish.Failure == nil || finish.Failure.Code != "MISSING_CREDENTIAL" {
			t.Fatalf("%+v", finish)
		}
		// The guidance names both places a credential can come from, and
		// nothing else: configuration carries the reference, never a literal key.
		message := finish.Failure.Message
		if !strings.Contains(message, "store DEEPSEEK_API_KEY through the credentials service") ||
			!strings.Contains(message, "export DEEPSEEK_API_KEY in the launching environment") {
			t.Fatalf("%q", message)
		}
	}
}
