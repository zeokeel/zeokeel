// Port of DSH packages/llm/llm-deepseek/tests/prepared-call.spec.ts: prepared
// calls retain their endpoint and credential generation.
//
// The spec's second case ("keeps the prepared credential reference and
// endpoint after configuration changes") is TestPreparedCallFreezesSettings in
// adapter_test.go; this file holds the first one, which also covers a
// schema-validated configuration.

package llmdeepseek

import (
	"context"
	"strings"
	"testing"
)

// The DSH case builds the schema variant with the API-key route's `Config`
// and `plainOptions`. That configuration only adds the credential reference
// (`apiKeyEnv`) and the listing timing on top of this package's fields, and
// `llm-deepseek-api-key` imports this package, so an in-package test cannot
// import it back; the protocol schema is validated here instead and the
// credential reference is supplied by the test's ResolveAuth.
func resolvePreparedConnection(t *testing.T, schemaValidated bool, baseURL string) conn {
	t.Helper()
	raw := map[string]any{"baseURL": baseURL}
	options := Options(raw)
	if schemaValidated {
		validated, err := Config.Validate(raw)
		if err != nil {
			t.Fatal(err)
		}
		options = PlainOptions(validated.(map[string]any))
	}
	connection, err := ResolveAdapterOptions(options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func TestPreparedCallUsesMessages(t *testing.T) {
	for _, schemaValidated := range []bool{false, true} {
		server := newLoopback(t, nil, nil)
		connection := resolvePreparedConnection(t, schemaValidated, server.URL())
		adapter := NewDeepSeekAdapter(DeepSeekAdapterOptions[conn]{
			Options: func() (conn, error) { return connection, nil },
			ResolveAuth: func(_ context.Context, _ conn, _ string) (*DeepSeekRequestAuth, error) {
				return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "key-for-DEEPSEEK_API_KEY"}}, nil
			},
			ResolveUserID:     func() string { return "00000000-0000-4000-8000-000000000001" },
			PrepareExtensions: emptyExtensions,
		})
		assembled := assembleStream(t, adapter.Stream(testOptions()))
		if len(assembled.blocks) != 1 || assembled.blocks[0].Text != "Hello 世界" {
			t.Fatalf("schema=%v: %+v", schemaValidated, assembled.blocks)
		}
		requests := server.Requests()
		if len(requests) != 1 {
			t.Fatalf("schema=%v: %d request(s)", schemaValidated, len(requests))
		}
		request := requests[0]
		if request.Path != "/anthropic/v1/messages" {
			t.Fatalf("schema=%v: path %q", schemaValidated, request.Path)
		}
		if got := request.Headers.Get("x-api-key"); got != "key-for-DEEPSEEK_API_KEY" {
			t.Fatalf("schema=%v: x-api-key %q", schemaValidated, got)
		}
		if got := request.Headers.Get("anthropic-version"); got != "2023-06-01" {
			t.Fatalf("schema=%v: anthropic-version %q", schemaValidated, got)
		}
		body := string(request.Body)
		for _, want := range []string{`"model":"deepseek-v4-flash"`,
			`"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]`} {
			if !strings.Contains(body, want) {
				t.Fatalf("schema=%v: body %s", schemaValidated, body)
			}
		}
	}
}
