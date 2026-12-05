package llmpiai

import (
	"net/http"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

func mountPlugin(t *testing.T, environment map[string]string, config map[string]any) (cordis.Context, *llm.LlmRuntime) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: environment}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok {
		t.Fatal("llm not live")
	}
	return root, runtime
}

func TestPluginRegistersRoutesDirectoryAndStreams(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`,
		`data: [DONE]`)
	root, runtime := mountPlugin(t, map[string]string{"TEST_API_KEY": "sk-env"}, map[string]any{
		"providers": map[string]any{"local": declared("openai-completions", server.URL, map[string]any{"displayName": "Local"})},
	})
	models, err := runtime.ListModels("local")
	if err != nil || len(models) != 1 || models[0].ID != "m1" {
		t.Fatalf("models = %v, %v", models, err)
	}
	var local *llm.LlmConfigurableProvider
	directory := runtime.ListConfigurableProviders()
	for i := range directory {
		if directory[i].Provider == "local" {
			local = &directory[i]
		}
	}
	if local == nil || local.DisplayName != "Local" || local.SettingsNs != Name || strings.Join(local.SettingsPath, "/") != "providers/local" || !*local.Declared {
		t.Fatalf("directory entry = %+v", local)
	}
	var waterfallSaw string
	if _, err := root.OnWaterfall(RequestHeadersEvent, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		waterfallSaw = args[0].(PiAiRequestHeaderContext).Model
		headers := next.Next().(http.Header)
		headers.Set("X-Contributed", "yes")
		return headers
	}); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var last llm.StreamChunk
	for chunk, err := range runtime.Stream(&llm.GenerateOptions{Provider: "local", Model: "m1", Messages: []llm.Message{userMessage("ping")}}) {
		if err != nil {
			t.Fatal(err)
		}
		if chunk.Type == llm.ChunkTextDelta {
			text.WriteString(chunk.Text)
		}
		last = chunk
	}
	if text.String() != "pong" || last.Type != llm.ChunkFinish || last.Reason.Kind != llm.FinishStop {
		t.Fatalf("text = %q, last = %+v", text.String(), last)
	}
	if server.headers[0].Get("Authorization") != "Bearer sk-env" || server.headers[0].Get("X-Contributed") != "yes" || waterfallSaw != "m1" {
		t.Fatalf("headers = %v, waterfall = %q", server.headers[0], waterfallSaw)
	}
}

func TestPluginMissingCredentialHidesModels(t *testing.T) {
	_, runtime := mountPlugin(t, map[string]string{}, map[string]any{
		"providers": map[string]any{"local": declared("openai-completions", "http://127.0.0.1:1", nil)},
	})
	models, err := runtime.ListModels("local")
	if err != nil || len(models) != 0 {
		t.Fatalf("models = %v, %v", models, err)
	}
}
