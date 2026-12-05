// Port of DSH packages/llm/llm-deepseek-account/tests/config.spec.ts.

package llmdeepseekaccount

import (
	"reflect"
	"regexp"
	"testing"

	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func TestDerivesListingEndpointAndCacheDefaults(t *testing.T) {
	resolved, err := ResolveAccountOptions(AccountOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Catalog.URL != "https://api.deepseek.com/models" || resolved.Catalog.TimeoutMs != 5_000 || resolved.Catalog.MaxAgeMs != 600_000 {
		t.Fatalf("%+v", resolved.Catalog)
	}
	resolved, err = ResolveAccountOptions(AccountOptions{"baseURL": "http://127.0.0.1:9/anthropic"}, nil)
	if err != nil || resolved.Catalog.URL != "http://127.0.0.1:9/models" {
		t.Fatal(resolved, err)
	}
}

func TestRejectsInvalidOptions(t *testing.T) {
	cases := []struct {
		options AccountOptions
		message string
	}{
		{AccountOptions{"modelsTimeoutMs": 0.0}, `modelsTimeoutMs must be a positive finite number`},
		{AccountOptions{"modelsTimeoutMs": float64(timeout.MaxTimerDelayMs + 1)}, `modelsTimeoutMs must be a positive finite number`},
		{AccountOptions{"modelsMaxAgeMs": -1.0}, `modelsMaxAgeMs must be a non-negative safe integer`},
		{AccountOptions{"modelsMaxAgeMs": 1.5}, `modelsMaxAgeMs must be a non-negative safe integer`},
		{AccountOptions{"models": []any{}}, `models is no longer configurable`},
		{AccountOptions{"modelOverrides": map[string]any{"": map[string]any{}}}, `modelOverrides keys must be non-empty model ids`},
		{AccountOptions{"modelOverrides": map[string]any{"deepseek-flash": map[string]any{"id": "other"}}}, `modelOverrides\.deepseek-flash sets "id"`},
		{AccountOptions{"modelOverrides": map[string]any{"deepseek-flash": map[string]any{"contextWindow": 0.0}}}, `modelOverrides\.deepseek-flash is invalid: .*contextWindow must be a positive integer`},
		{AccountOptions{"modelOverrides": map[string]any{"deepseek-flash": map[string]any{"inputModalities": []any{"text"}, "imageTargetBytes": 1.0}}}, `modelOverrides\.deepseek-flash is invalid: .*cannot declare image request limits`},
	}
	for _, c := range cases {
		_, err := ResolveAccountOptions(c.options, nil)
		if err == nil || !regexp.MustCompile(c.message).MatchString(err.Error()) {
			t.Errorf("%v: %v, want /%s/", c.options, err, c.message)
		}
	}
}

func TestKeepsDeclaredOverrideFieldsAndDropsEmptyLists(t *testing.T) {
	resolved, err := ResolveAccountOptions(AccountOptions{"modelOverrides": map[string]any{
		"deepseek-flash": map[string]any{"contextWindow": 524_288.0, "imagePixelBudget": "low", "inputModalities": []any{}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	contextWindow := 524_288.0
	want := llmdeepseek.ModelOverride{ContextWindow: &contextWindow, ImagePixelBudget: &llmdeepseek.PixelBudget{Low: true}}
	if got := resolved.ModelOverrides["deepseek-flash"]; len(resolved.ModelOverrides) != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", resolved.ModelOverrides)
	}
}

func validated(t *testing.T, value map[string]any) map[string]any {
	t.Helper()
	out, err := Config.Validate(value)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)
}

func TestReadsCurrentValueBehindEveryConfigReference(t *testing.T) {
	options := PlainAccountOptions(validated(t, map[string]any{"modelsTimeoutMs": 7.0, "modelOverrides": map[string]any{"deepseek-flash": map[string]any{"contextWindow": 9.0}}}))
	if options["modelsTimeoutMs"] != 7.0 || options["modelsMaxAgeMs"] != 600_000.0 {
		t.Fatal(options)
	}
	overrides, _ := options["modelOverrides"].(map[string]any)
	flash, _ := overrides["deepseek-flash"].(map[string]any)
	if flash["contextWindow"] != 9.0 {
		t.Fatal(options)
	}
	if _, ok := options["models"]; ok {
		t.Fatal("models present")
	}
	if _, ok := options["apiKeyEnv"]; ok {
		t.Fatal("apiKeyEnv present")
	}
}

func TestPassesRetiredModelsSettingToTheResolver(t *testing.T) {
	options := PlainAccountOptions(validated(t, map[string]any{"models": []any{}}))
	if list, ok := options["models"].([]any); !ok || len(list) != 0 {
		t.Fatal(options)
	}
	if _, err := ResolveAccountOptions(options, nil); err == nil || !regexp.MustCompile(`models is no longer configurable`).MatchString(err.Error()) {
		t.Fatal(err)
	}
}
