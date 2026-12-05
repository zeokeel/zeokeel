// Port of the `plugin registration and config` validation cases of DSH
// packages/llm/llm-deepseek/tests/runtime.spec.ts that the earlier port left
// open: the offload-quantum bounds, the idle watchdog, the Files API timeout,
// the nested retry policy, the per-model caps and the image-request limits of a
// text-only catalog model.
//
// DSH asserts them through `resolveAdapterOptions` plus a mount that must leave
// no provider registered. The Go peer is `ResolveAdapterOptions` plus
// `ResolveDeepSeek` failing before any provider exists (the configuration is
// resolved before registration in `RegisterDeepSeekProvider`).

package llmdeepseek

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// rejects refuses one option object and asserts the message fragment.
func rejects(t *testing.T, options Options, fragment string) {
	t.Helper()
	_, err := ResolveAdapterOptions(options, nil)
	if err == nil {
		t.Fatalf("%v was accepted", options)
	}
	if !strings.Contains(err.Error(), fragment) {
		t.Fatalf("%v failed with %q, want %q", options, err.Error(), fragment)
	}
}

// TestRejectsOffloadQuantaLargerThanTheirRequestBounds is DSH's `rejects offload
// quanta larger than their request bounds`.
func TestRejectsOffloadQuantaLargerThanTheirRequestBounds(t *testing.T) {
	rejects(t, Options{"maxRequestFilesBytes": 10.0, "imageOffloadByteQuantum": 11.0},
		"imageOffloadByteQuantum must not exceed maxRequestFilesBytes")
	rejects(t, Options{"maxInlineRequestImageBytes": 10.0, "inlineImageOffloadByteQuantum": 11.0},
		"inlineImageOffloadByteQuantum must not exceed maxInlineRequestImageBytes")
	rejects(t, Options{"maxImagesPerRequest": 2.0, "imageOffloadCountQuantum": 3.0},
		"imageOffloadCountQuantum must not exceed maxImagesPerRequest")
	// The equal and smaller quanta are accepted.
	if _, err := ResolveAdapterOptions(Options{"maxRequestFilesBytes": 10.0, "imageOffloadByteQuantum": 10.0}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestRejectsInvalidIdleWatchdogBounds is DSH's `rejects invalid idle watchdog
// bounds for direct and plugin composition`.
func TestRejectsInvalidIdleWatchdogBounds(t *testing.T) {
	_, err := ResolveAdapterOptions(Options{"streamIdleTimeoutMs": 0.0}, nil)
	if err == nil || !strings.Contains(err.Error(), "streamIdleTimeoutMs must be a positive finite") {
		t.Fatalf("%v", err)
	}
	rejects(t, Options{"streamIdleTimeoutMs": float64(timeout.MaxTimerDelayMs + 1)},
		"streamIdleTimeoutMs must be a positive finite number no greater than")
}

// TestValidatesFilesAPITimeoutBoundsIndependently is DSH's `validates Files API
// timeout bounds independently of the stream idle deadline`.
func TestValidatesFilesAPITimeoutBoundsIndependently(t *testing.T) {
	_, err := ResolveAdapterOptions(Options{"filesApiTimeoutMs": 0.0}, nil)
	if err == nil || !strings.Contains(err.Error(), "filesApiTimeoutMs must be a positive finite") {
		t.Fatalf("%v", err)
	}
	rejects(t, Options{"filesApiTimeoutMs": float64(timeout.MaxTimerDelayMs + 1)},
		"filesApiTimeoutMs must be a positive finite number no greater than")
	connection := mustConnection(t, Options{"filesApiTimeoutMs": 100.0, "streamIdleTimeoutMs": 100.0})
	if connection.FilesAPITimeoutMs != 100 || connection.StreamIdleTimeoutMs != 100 {
		t.Fatalf("%+v", connection)
	}
}

// TestRejectsInvalidNestedRetryPolicy is DSH's `rejects invalid nested
// retryPolicy before registering the provider`.
func TestRejectsInvalidNestedRetryPolicy(t *testing.T) {
	rejects(t, Options{"retryPolicy": map[string]any{"mode": "sometimes"}},
		`retryPolicy.mode must be "normal" or "always"`)
}

// TestRejectsInvalidContextCapacityWhenApplyIsCalledDirectly is DSH's `rejects
// invalid context capacity when apply is called directly` plus the
// adapter-wide default capacity.
func TestRejectsInvalidContextCapacityWhenApplyIsCalledDirectly(t *testing.T) {
	rejects(t, Options{"models": []any{map[string]any{"id": "invalid-context", "contextWindow": 0.0}}},
		"contextWindow must be a positive integer")
	rejects(t, Options{"defaultContextWindow": 0.0}, "defaultContextWindow must be a positive integer")
	rejects(t, Options{"defaultContextWindow": 1.5}, "defaultContextWindow must be a positive integer")
}

// TestRejectsAnInvalidPerModelOutputCap is DSH's `rejects a per-model output cap
// of %s`.
func TestRejectsAnInvalidPerModelOutputCap(t *testing.T) {
	for _, value := range []float64{0, 1.5} {
		rejects(t, Options{"models": []any{map[string]any{"id": "bad-cap", "maxTokens": value}}},
			"maxTokens must be a positive integer")
	}
	rejects(t, Options{"maxTokens": 0.0}, "maxTokens must be a positive safe integer")
}

// TestRejectsImageRequestLimitsOnATextOnlyCatalogModel is DSH's `rejects image
// request limits on a text-only catalog model`.
func TestRejectsImageRequestLimitsOnATextOnlyCatalogModel(t *testing.T) {
	rejects(t, Options{"models": []any{map[string]any{
		"id": "text-only", "inputModalities": []any{"text"}, "imagePixelBudget": 1.0,
	}}}, "cannot declare image request limits")
}

// TestRejectsPerModelImageRequestLimits is DSH's `rejects per-model
// imagePixelBudget/imageTargetBytes`.
func TestRejectsPerModelImageRequestLimits(t *testing.T) {
	for _, budget := range []any{0.0, "auto"} {
		rejects(t, Options{"models": []any{map[string]any{
			"id": "vision", "inputModalities": []any{"image"}, "imagePixelBudget": budget,
		}}}, "imagePixelBudget must be")
	}
	for _, target := range []any{0.0, 1.5, float64(32*1024*1024 + 1)} {
		rejects(t, Options{"models": []any{map[string]any{
			"id": "vision", "inputModalities": []any{"image"}, "imageTargetBytes": target,
		}}}, "imageTargetBytes must be a positive safe integer")
	}
}

// TestRejectsTheRemovedImageDetailSetting is DSH's `rejects the removed
// imageDetail model setting through schema and direct construction`.
func TestRejectsTheRemovedImageDetailSetting(t *testing.T) {
	rejects(t, Options{"models": []any{map[string]any{"id": "vision", "imageDetail": "high"}}},
		"imageDetail is no longer supported")
}

// TestRejectsInvalidAdvisoryModelConfig is DSH's `rejects invalid advisory model
// config` table.
func TestRejectsInvalidAdvisoryModelConfig(t *testing.T) {
	cases := []struct {
		models   []any
		fragment string
	}{
		{[]any{map[string]any{"id": ""}}, "ids must be non-empty"},
		{[]any{map[string]any{"id": "m", "name": ""}}, "empty name"},
		{[]any{map[string]any{"id": "m"}, map[string]any{"id": "m"}}, "duplicate catalog model"},
	}
	for _, entry := range cases {
		rejects(t, Options{"models": entry.models}, entry.fragment)
	}
}

// TestAllowsAnExplicitEmptyModelCatalog is DSH's `allows an explicit empty model
// catalog`: the configuration resolves, and the route advertises no model.
func TestAllowsAnExplicitEmptyModelCatalog(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	connection := mustConnection(t, Options{"baseURL": "http://127.0.0.1:1", "models": []any{}})
	err := RegisterDeepSeekProvider(root, "deepseek-official", ProviderHooks[*DeepSeekConnectionOptions]{
		Options: func() (*DeepSeekConnectionOptions, error) { return connection, nil },
		ResolveAuth: func(_ context.Context, _ *DeepSeekConnectionOptions, _ string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "k"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	models, err := runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("advertised models = %+v", models)
	}
}
