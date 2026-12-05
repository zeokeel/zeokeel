// Port of DSH packages/llm/llm-deepseek/tests/provider-hooks.spec.ts:
// provider-owned connection readiness and model admission on the shared
// DeepSeek adapter.

package llmdeepseek

import (
	"context"
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// fixtureEndpoint is DSH's `endpoint(models = [])`: a connection that can only
// fail at the network, so any issued request is a test failure.
func fixtureEndpoint(t *testing.T, models []any) conn {
	t.Helper()
	connection, err := ResolveAdapterOptions(Options{"baseURL": "http://127.0.0.1:1", "models": models}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

// fixtureRoute is DSH's `route(hooks)`: the `llm` service plus one provider
// registered through RegisterDeepSeekProvider.
func fixtureRoute(t *testing.T, mutate func(*ProviderHooks[conn])) *llm.LlmRuntime {
	t.Helper()
	t.Setenv("DEEPSEEK_API_KEY", "")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm service not live")
	}
	hooks := ProviderHooks[conn]{
		Options: func() (conn, error) { return fixtureEndpoint(t, []any{}), nil },
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "fixture-key"}}, nil
		},
	}
	if mutate != nil {
		mutate(&hooks)
	}
	if err := RegisterDeepSeekProvider(root, "fixture-route", hooks); err != nil {
		t.Fatal(err)
	}
	return runtime
}

func TestResolvesExactModelsAndPreparedCallsFromTheAsynchronousConnection(t *testing.T) {
	signals := []context.Context{}
	runtime := fixtureRoute(t, func(hooks *ProviderHooks[conn]) {
		hooks.Connect = func(signal context.Context) (conn, error) {
			signals = append(signals, signal)
			return fixtureEndpoint(t, []any{map[string]any{"id": "remote", "contextWindow": 42.0}}), nil
		}
	})
	info, err := runtime.ResolveModelInfo(nil, "fixture-route", "remote")
	if err != nil {
		t.Fatal(err)
	}
	if info.Context == nil || info.Context.ContextWindow != 42 {
		t.Fatalf("%+v", info)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	prepared, err := runtime.PrepareCall(signal, llm.LlmCallConfig{Provider: "fixture-route", Model: "remote"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Context == nil || prepared.Context.ContextWindow != 42 {
		t.Fatalf("%+v", prepared)
	}
	seen := false
	for _, recorded := range signals {
		if recorded == signal {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("prepared call did not pass its signal into connect: %d signal(s)", len(signals))
	}
}

func TestRefusesAModelBeforeAPreparedCallExists(t *testing.T) {
	runtime := fixtureRoute(t, func(hooks *ProviderHooks[conn]) {
		hooks.Admit = func(_ conn, model string) error {
			if model == "blocked" {
				return llm.NewLlmError("blocked by fixture", "CLIENT_UPGRADE_REQUIRED", nil)
			}
			return nil
		}
	})
	if _, err := runtime.PrepareCall(nil, llm.LlmCallConfig{Provider: "fixture-route", Model: "blocked"}, nil); err == nil {
		t.Fatal("blocked model was admitted")
	} else {
		wantCode(t, err, "CLIENT_UPGRADE_REQUIRED")
	}
	if _, err := runtime.PrepareCall(nil, llm.LlmCallConfig{Provider: "fixture-route", Model: "open"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesAModelOnADirectAdapterStream(t *testing.T) {
	var calls int
	adapter := NewDeepSeekAdapter(DeepSeekAdapterOptions[conn]{
		Options: func() (conn, error) { return fixtureEndpoint(t, []any{}), nil },
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "fixture-key"}}, nil
		},
		ResolveUserID:     func() string { return "fixture-user" },
		PrepareExtensions: emptyExtensions,
		Admit: func(conn, string) error {
			return llm.NewLlmError("blocked by fixture", "MODEL_UNSUPPORTED", nil)
		},
		HTTPClient: doerFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return sseResponse(sseText(textEvents())), nil
		}),
	})
	// DSH's adapter.stream throws synchronously; the Go stream reports the
	// same failure as its terminal chunk.
	_, err := collect(adapter.Stream(testOptions(func(options *llm.GenerateOptions) {
		options.Provider, options.Model = "fixture-route", "blocked"
	})))
	wantCode(t, err, "MODEL_UNSUPPORTED")
	if !strings.Contains(err.Error(), "blocked by fixture") {
		t.Fatalf("%v", err)
	}
	if calls != 0 {
		t.Fatalf("admission failure still issued %d request(s)", calls)
	}
}
