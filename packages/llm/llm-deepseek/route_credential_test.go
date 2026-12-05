// Port of DSH packages/llm/llm-deepseek/tests/route-credential.spec.ts: the
// adapter refuses a request whose provider releases no credential, with the
// provider's diagnostic when it names one.

package llmdeepseek

import (
	"context"
	"net/http"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// adapterWithout is DSH's `adapterWithout(missingCredential?)`: a direct
// adapter whose resolveAuth releases nothing.
func adapterWithout(t *testing.T, calls *int, missingCredential func(conn, string) error) *DeepSeekAdapter[conn] {
	t.Helper()
	dependencies := DeepSeekAdapterOptions[conn]{
		Options: func() (conn, error) {
			return ResolveAdapterOptions(Options{"baseURL": "https://route.deepseek.test/anthropic"}, nil)
		},
		ResolveAuth:       func(context.Context, conn, string) (*DeepSeekRequestAuth, error) { return nil, nil },
		ResolveUserID:     func() string { return "fixture-user" },
		PrepareExtensions: emptyExtensions,
		HTTPClient: doerFunc(func(*http.Request) (*http.Response, error) {
			*calls++
			return sseResponse(sseText(textEvents())), nil
		}),
	}
	if missingCredential != nil {
		dependencies.MissingCredential = missingCredential
	}
	return NewDeepSeekAdapter(dependencies)
}

func TestFailsRequestWithoutCredentialBeforeNetworkIO(t *testing.T) {
	calls := 0
	adapter := adapterWithout(t, &calls, nil)
	_, err := collect(adapter.Stream(testOptions(func(options *llm.GenerateOptions) {
		options.Provider = "fixture-route"
	})))
	wantCode(t, err, "MISSING_CREDENTIAL")
	carrier, ok := err.(llm.LlmFailureCarrier)
	if !ok {
		t.Fatalf("%T is not an LlmFailureCarrier", err)
	}
	if want := `llm-deepseek: no credential for provider route "fixture-route"`; carrier.LlmFailure().Message != want {
		t.Fatalf("message = %q", carrier.LlmFailure().Message)
	}
	if calls != 0 {
		t.Fatalf("HTTP issued %d request(s) without a credential", calls)
	}
}

func TestFailsRequestWithoutCredentialWithTheProvidersDiagnostic(t *testing.T) {
	calls := 0
	adapter := adapterWithout(t, &calls, func(_ conn, provider string) error {
		return llm.NewLlmError("sign in for "+provider, "ACCOUNT_SIGN_IN_REQUIRED", nil)
	})
	_, err := collect(adapter.Stream(testOptions(func(options *llm.GenerateOptions) {
		options.Provider = "fixture-route"
	})))
	wantCode(t, err, "ACCOUNT_SIGN_IN_REQUIRED")
	carrier, ok := err.(llm.LlmFailureCarrier)
	if !ok {
		t.Fatalf("%T is not an LlmFailureCarrier", err)
	}
	if want := "sign in for fixture-route"; carrier.LlmFailure().Message != want {
		t.Fatalf("message = %q", carrier.LlmFailure().Message)
	}
	if calls != 0 {
		t.Fatalf("HTTP issued %d request(s) without a credential", calls)
	}
}
