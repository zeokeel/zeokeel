// End-to-end: llm service -> DeepSeek adapter (RegisterDeepSeekProvider) ->
// httptest SSE server -> chunks (cf. DSH tests/runtime.e2e.ts, adapter.e2e.ts).

package llmdeepseek

import (
	"context"
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

func TestEndToEndThroughLlmService(t *testing.T) {
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	server := newLoopback(t, func(w http.ResponseWriter, _ int) {
		_, _ = w.Write(readFixture(t, "tool_use.sse"))
	}, nil)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok {
		t.Fatal("llm service not live")
	}
	err := RegisterDeepSeekProvider(root, "deepseek-official", ProviderHooks[conn]{
		Options: func() (conn, error) { return ResolveAdapterOptions(Options{"baseURL": server.URL()}, nil) },
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "e2e-key"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := collect(runtime.Stream(testOptions(func(o *llm.GenerateOptions) {
		o.Tools = []llm.ToolSchema{{Name: "read", Description: "Read", Parameters: []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`)}}
	})))
	if err != nil {
		t.Fatal(err)
	}
	types := []string{}
	for _, chunk := range chunks {
		types = append(types, chunk.Type)
	}
	if got := strings.Join(types, ","); !strings.HasPrefix(got, "block-start,reasoning-delta") || !strings.HasSuffix(got, "usage,finish") {
		t.Fatalf("chunks = %s", got)
	}
	last := chunks[len(chunks)-1]
	if last.Reason.Kind != llm.FinishToolCalls {
		t.Fatalf("%+v", last.Reason)
	}
	requests := server.Requests()
	if len(requests) != 1 || requests[0].Headers.Get("x-api-key") != "e2e-key" || requests[0].Headers.Get("x-deepseek-harness-user-id") == "" {
		t.Fatalf("%+v", requests)
	}
	if !strings.Contains(string(requests[0].Body), `"tools":[{"name":"read","description":"Read","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}]`) {
		t.Fatalf("%s", requests[0].Body)
	}
	if info := runtime.ListProviders(); len(info) != 1 || info[0].Name != "DeepSeek" {
		t.Fatalf("%+v", info)
	}
}
