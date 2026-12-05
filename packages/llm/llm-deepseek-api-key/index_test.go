// Port of DSH packages/llm/llm-deepseek-api-key/tests/discovery.spec.ts plus
// an end-to-end turn: Loader row -> llm service -> DeepSeek adapter ->
// httptest SSE server.

package llmdeepseekapikey

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

const sseTurn = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"configured-model\",\"usage\":{\"input_tokens\":12,\"output_tokens\":1}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello 世界\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func mount(t *testing.T, environment map[string]string, config map[string]any) (cordis.Context, *llm.LlmRuntime) {
	t.Helper()
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	// The credentials fallback reads the process environment (DSH vi.stubEnv).
	t.Setenv("DEEPSEEK_API_KEY", "")
	for name, value := range environment {
		t.Setenv(name, value)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: environment}})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []cordis.Plugin{llm.Plugin{}, deepseekauth.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok {
		t.Fatal("llm not live")
	}
	return root, runtime
}

func TestHidesModelsWithoutAPIKey(t *testing.T) {
	for _, environment := range []map[string]string{{}, {"DEEPSEEK_API_KEY": ""}} {
		_, runtime := mount(t, environment, map[string]any{"models": []any{map[string]any{"id": "configured-model"}}})
		models, err := runtime.ListModels(Provider)
		if err != nil || len(models) != 0 {
			t.Fatal(models, err)
		}
	}
}

func TestAdvertisesConfiguredModelsWithAPIKey(t *testing.T) {
	_, runtime := mount(t, map[string]string{"DEEPSEEK_API_KEY": "fixture-api-key"}, map[string]any{"models": []any{map[string]any{"id": "configured-model"}}})
	models, err := runtime.ListModels(Provider)
	if err != nil || len(models) != 1 || models[0].ID != "configured-model" || models[0].Provider != Provider {
		t.Fatal(models, err)
	}
	directory := runtime.ListConfigurableProviders()
	if len(directory) != 1 || directory[0].SettingsNs != Name || directory[0].DisplayName != "DeepSeek API" {
		t.Fatalf("%+v", directory)
	}
}

func TestReportsMalformedCredentialDuringDiscovery(t *testing.T) {
	_, runtime := mount(t, map[string]string{"DEEPSEEK_API_KEY": "invalid\nheader"}, map[string]any{"models": []any{map[string]any{"id": "configured-model"}}})
	_, err := runtime.ListModels(Provider)
	var carrier llm.LlmFailureCarrier
	if !errors.As(err, &carrier) || carrier.LlmFailure().Code != llm.InvalidCredentialCode ||
		!strings.Contains(err.Error(), "llm-deepseek-api-key: the API key resolved from DEEPSEEK_API_KEY contains characters") {
		t.Fatal(err)
	}
}

func TestConnectsRouteDeployment(t *testing.T) {
	root, _ := mount(t, map[string]string{"DEEPSEEK_API_KEY": "default-key", "ROUTE_KEY": "fixture-api-key"},
		map[string]any{"baseURL": "https://route.deepseek.test/anthropic", "apiKeyEnv": "ROUTE_KEY"})
	auth, _ := cordis.Get(root, deepseekauth.Key)
	if auth.RouteKind(Provider) != deepseekauth.KindAPIKey {
		t.Fatal(auth.RouteKind(Provider))
	}
	authorization, err := auth.Authorize(context.Background(), deepseekauth.DeepSeekAuthRequest{Consumer: "web-test", Accepts: []string{"api-key"}, Billing: "api-key",
		Destination: deepseekauth.DeepSeekAuthDestination{Path: "/v1/tools/search"}})
	if err != nil || authorization == nil || authorization.Endpoint != "https://route.deepseek.test/v1/tools/search" || authorization.Reference != "ROUTE_KEY" ||
		authorization.Headers["authorization"] != "Bearer fixture-api-key" {
		t.Fatalf("%+v %v", authorization, err)
	}
}

func TestEndToEndTurnThroughLoaderRow(t *testing.T) {
	var requests []*http.Request
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, r)
		bodies = append(bodies, string(body))
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, sseTurn)
	}))
	t.Cleanup(server.Close)
	_, runtime := mount(t, map[string]string{"DEEPSEEK_API_KEY": "fixture-api-key"},
		map[string]any{"baseURL": server.URL + "/anthropic", "models": []any{map[string]any{"id": "configured-model"}}})
	stream := runtime.Stream(&llm.GenerateOptions{Provider: Provider, Model: "configured-model",
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser})}})
	text := ""
	var last llm.StreamChunk
	for chunk, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		text += chunk.Text
		last = chunk
	}
	if text != "Hello 世界" || last.Type != llm.ChunkFinish {
		t.Fatalf("%q %+v", text, last)
	}
	if len(requests) != 1 || requests[0].URL.Path != "/anthropic/v1/messages" || requests[0].Header.Get("x-api-key") != "fixture-api-key" {
		t.Fatalf("%+v", requests)
	}
	if !strings.HasPrefix(bodies[0], `{"model":"configured-model","stream":true,`) {
		t.Fatal(bodies[0])
	}
}
