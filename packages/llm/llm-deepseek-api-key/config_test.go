// Port of DSH packages/llm/llm-deepseek-api-key/tests/config.spec.ts: the
// API-key route follows the official listing only for the built-in catalog on
// the official endpoint.

package llmdeepseekapikey

import (
	"reflect"
	"regexp"
	"testing"

	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
)

func resolve(t *testing.T, options Options) *ResolvedDeepSeekOptions {
	t.Helper()
	resolved, err := ResolveAdapterOptions(options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestFollowsOfficialListingForBuiltInCatalog(t *testing.T) {
	want := &llmdeepseek.ListingSettings{URL: "https://api.deepseek.com/models", ListingTiming: llmdeepseek.ListingTiming{TimeoutMs: 5_000, MaxAgeMs: 600_000}}
	validated, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	protocol, _ := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{}, nil)
	for _, options := range []Options{{}, PlainOptions(validated.(map[string]any)), {"models": protocol.Models}} {
		if got := resolve(t, options); !reflect.DeepEqual(got.Listing, want) {
			t.Fatalf("%v: %+v", options, got.Listing)
		}
	}
	got := resolve(t, Options{"baseURL": "https://api.deepseek.com/anthropic/v1", "modelsTimeoutMs": 7.0, "modelsMaxAgeMs": 0.0})
	if !reflect.DeepEqual(got.Listing, &llmdeepseek.ListingSettings{URL: "https://api.deepseek.com/models", ListingTiming: llmdeepseek.ListingTiming{TimeoutMs: 7, MaxAgeMs: 0}}) {
		t.Fatalf("%+v", got.Listing)
	}
	if got.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatal(got.APIKeyEnv)
	}
}

func TestKeepsOwnCatalog(t *testing.T) {
	for _, options := range []Options{
		{"models": []any{map[string]any{"id": "custom"}}},
		{"models": []any{}},
		{"baseURL": "https://gateway.example/anthropic"},
		{"baseURL": "http://api.deepseek.com/anthropic"},
	} {
		if got := resolve(t, options); got.Listing != nil {
			t.Fatalf("%v: %+v", options, got.Listing)
		}
	}
}

func TestRejectsListingTiming(t *testing.T) {
	for _, c := range []struct {
		options Options
		message string
	}{
		{Options{"modelsTimeoutMs": 0.0}, `^llm-deepseek-api-key: modelsTimeoutMs must be a positive finite number`},
		{Options{"modelsMaxAgeMs": 1.5}, `^llm-deepseek-api-key: modelsMaxAgeMs must be a non-negative safe integer`},
	} {
		c.options["models"] = []any{map[string]any{"id": "custom"}}
		_, err := ResolveAdapterOptions(c.options, nil)
		if err == nil || !regexp.MustCompile(c.message).MatchString(err.Error()) {
			t.Fatal(err)
		}
	}
}
