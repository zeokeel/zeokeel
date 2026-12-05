package llmpiai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// sseServer answers every POST with the given SSE events and records the
// request bodies and headers.
type sseServer struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  []map[string]any
	headers []http.Header
	paths   []string
}

func newSSEServer(t *testing.T, status int, events ...string) *sseServer {
	t.Helper()
	s := &sseServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		s.headers = append(s.headers, r.Header.Clone())
		s.paths = append(s.paths, r.URL.RequestURI())
		s.mu.Unlock()
		if status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, events[0])
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			_, _ = io.WriteString(w, event+"\n\n")
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func testAdapter(t *testing.T, providers map[string]any, client *http.Client) *PiAiAdapter {
	t.Helper()
	resolved, order, err := resolveProfiles(providers, false)
	if err != nil {
		t.Fatalf("resolveProfiles: %v", err)
	}
	set := routesInEffect(order, resolved, emptyRowRoutes())
	return newPiAiAdapter(adapterOptions{
		profiles:      func() (*profileSet, error) { return set, nil },
		resolveAPIKey: func(string, *resolvedProfile) (*string, error) { return strPtr("sk-test"), nil },
		client:        client,
	})
}

func drain(t *testing.T, stream llm.ChunkStream) ([]llm.StreamChunk, error) {
	t.Helper()
	var chunks []llm.StreamChunk
	for chunk, err := range stream {
		if err != nil {
			return chunks, err
		}
		chunks = append(chunks, chunk)
	}
	return chunks, nil
}

func userMessage(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

func finishOf(t *testing.T, chunks []llm.StreamChunk) llm.StreamChunk {
	t.Helper()
	if len(chunks) == 0 || chunks[len(chunks)-1].Type != llm.ChunkFinish {
		t.Fatalf("no finish chunk: %+v", chunks)
	}
	return chunks[len(chunks)-1]
}

func blockEnds(chunks []llm.StreamChunk) []llm.ContentBlock {
	var out []llm.ContentBlock
	for _, c := range chunks {
		if c.Type == llm.ChunkBlockEnd {
			out = append(out, *c.Block)
		}
	}
	return out
}

func usageOf(chunks []llm.StreamChunk) *llm.TokenUsage {
	for _, c := range chunks {
		if c.Type == llm.ChunkUsage {
			return c.Usage
		}
	}
	return nil
}

func declared(api, baseURL string, extra map[string]any) map[string]any {
	profile := map[string]any{"api": api, "baseURL": baseURL, "apiKeyEnv": "TEST_API_KEY",
		"models": []any{map[string]any{"id": "m1", "input": []any{"text"}}}}
	for k, v := range extra {
		profile[k] = v
	}
	return profile
}

var weatherTool = llm.ToolSchema{Name: "weather", Description: "Weather", Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`)}

func TestOpenAICompletionsStreamsTextToolsAndUsage(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"id":"c1","model":"m1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think"}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Hel"}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"lo"}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\""}}]}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":":\"Paris\"}"}}]}}]}`,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}`,
		`data: [DONE]`)
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", server.URL+"/v1", nil)}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{
		Provider: "local", Model: "m1", System: strPtr("Be brief."), Messages: []llm.Message{userMessage("hi")},
		Tools: []llm.ToolSchema{weatherTool},
	}))
	if err != nil {
		t.Fatal(err)
	}
	ends := blockEnds(chunks)
	if len(ends) != 3 || ends[0].Type != llm.BlockReasoning || ends[0].Text != "think" || ends[1].Text != "Hello" ||
		ends[2].Type != llm.BlockToolCall || ends[2].Name != "weather" || ends[2].Arguments != `{"city":"Paris"}` || ends[2].ID != "call_1" {
		t.Fatalf("blocks = %+v", ends)
	}
	finish := finishOf(t, chunks)
	if finish.Reason.Kind != llm.FinishToolCalls || finish.ReplayState == nil {
		t.Fatalf("finish = %+v", finish.Reason)
	}
	usage := usageOf(chunks)
	if usage == nil || usage.InputTokens != 6 || usage.OutputTokens != 5 || usage.CacheReadTokens == nil || *usage.CacheReadTokens != 4 {
		t.Fatalf("usage = %+v", usage)
	}
	if server.paths[0] != "/v1/chat/completions" {
		t.Fatalf("path = %s", server.paths[0])
	}
	body := server.bodies[0]
	if body["model"] != "m1" || body["stream"] != true {
		t.Fatalf("body = %v", body)
	}
	messages := body["messages"].([]any)
	if first := messages[0].(map[string]any); first["role"] != "system" || first["content"] != "Be brief." {
		t.Fatalf("messages = %v", messages)
	}
	if got := server.headers[0].Get("Authorization"); got != "Bearer sk-test" {
		t.Fatalf("authorization = %q", got)
	}
}

func TestOpenAICompletionsHTTPErrorMapsToFailure(t *testing.T) {
	server := newSSEServer(t, http.StatusTooManyRequests, `{"error":{"message":"Rate limit reached","type":"rate_limit"}}`)
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", server.URL, nil)}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "local", Model: "m1", Messages: []llm.Message{userMessage("hi")}}))
	if err != nil {
		t.Fatal(err)
	}
	finish := finishOf(t, chunks)
	if finish.Reason.Kind != llm.FinishError || finish.Reason.Failure.Code != "RATE_LIMIT" || !strings.HasPrefix(finish.Reason.Failure.Message, `429: {"message":"Rate limit reached"`) {
		t.Fatalf("failure = %+v", finish.Reason.Failure)
	}
}

func TestOpenAIResponsesStreamsReasoningTextAndToolCall(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"type":"response.created","response":{"id":"resp_1"}}`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"plan"}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"plan"}]}}`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1"}}`,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"Hi"}`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","content":[{"type":"output_text","text":"Hi"}]}}`,
		`data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"weather"}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"city\":\"Oslo\"}"}`,
		`data: {"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_9","name":"weather","arguments":"{\"city\":\"Oslo\"}"}}`,
		`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","usage":{"input_tokens":20,"output_tokens":7,"total_tokens":27,"input_tokens_details":{"cached_tokens":5}}}}`)
	adapter := testAdapter(t, map[string]any{"resp": declared("openai-responses", server.URL, map[string]any{
		"models": []any{map[string]any{"id": "m1", "reasoningEfforts": map[string]any{"off": nil, "high": "high"}}},
	})}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "resp", Model: "m1", ReasoningEffort: "high",
		Messages: []llm.Message{userMessage("weather?")}, Tools: []llm.ToolSchema{weatherTool}}))
	if err != nil {
		t.Fatal(err)
	}
	ends := blockEnds(chunks)
	if len(ends) != 3 || ends[0].Text != "plan" || ends[1].Text != "Hi" || ends[2].ID != "call_9|fc_1" || ends[2].Arguments != `{"city":"Oslo"}` {
		t.Fatalf("blocks = %+v", ends)
	}
	if finish := finishOf(t, chunks); finish.Reason.Kind != llm.FinishToolCalls {
		t.Fatalf("finish = %+v", finish.Reason)
	}
	if usage := usageOf(chunks); usage.InputTokens != 15 || *usage.CacheReadTokens != 5 || *usage.TotalTokens != 27 {
		t.Fatalf("usage = %+v", usage)
	}
	body := server.bodies[0]
	reasoning := body["reasoning"].(map[string]any)
	if reasoning["effort"] != "high" || reasoning["summary"] != "auto" || body["store"] != false {
		t.Fatalf("body = %v", body)
	}
	tools := body["tools"].([]any)
	if tool := tools[0].(map[string]any); tool["type"] != "function" || tool["name"] != "weather" {
		t.Fatalf("tools = %v", tools)
	}
}

func TestOpenAIResponsesFailedEvent(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"boom"}}}`)
	adapter := testAdapter(t, map[string]any{"resp": declared("openai-responses", server.URL, nil)}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "resp", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	if err != nil {
		t.Fatal(err)
	}
	failure := finishOf(t, chunks).Reason.Failure
	if failure.Message != "server_error: boom" || failure.Code != "PI_AI_ERROR" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestAnthropicMessagesStreamsThinkingTextAndToolUse(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"m1\",\"usage\":{\"input_tokens\":12,\"output_tokens\":1,\"cache_read_input_tokens\":3}}}",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"hmm\"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sig\"}}",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"Sure\"}}",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"weather\",\"input\":{}}}",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"city\\\":\\\"Rome\\\"}\"}}",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":9}}",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}")
	adapter := testAdapter(t, map[string]any{"claude": declared("anthropic-messages", server.URL, nil)}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "claude", Model: "m1",
		Messages: []llm.Message{userMessage("weather?")}, Tools: []llm.ToolSchema{weatherTool}}))
	if err != nil {
		t.Fatal(err)
	}
	ends := blockEnds(chunks)
	if len(ends) != 3 || ends[0].Text != "hmm" || ends[1].Text != "Sure" || ends[2].ID != "toolu_1" || ends[2].Arguments != `{"city":"Rome"}` {
		t.Fatalf("blocks = %+v", ends)
	}
	finish := finishOf(t, chunks)
	if finish.Reason.Kind != llm.FinishToolCalls {
		t.Fatalf("finish = %+v", finish.Reason)
	}
	var response map[string]any
	_ = json.Unmarshal(finish.ReplayState.Response, &response)
	if response["kind"] != "pi-ai" || response["api"] != "anthropic-messages" || response["prefixDigest"] == nil {
		t.Fatalf("replay response = %v", response)
	}
	if usage := usageOf(chunks); usage.InputTokens != 12 || usage.OutputTokens != 9 || *usage.CacheReadTokens != 3 {
		t.Fatalf("usage = %+v", usage)
	}
	// pi-ai calls the beta messages resource, whose SDK path carries ?beta=true.
	if server.paths[0] != "/v1/messages?beta=true" || server.headers[0].Get("x-api-key") != "sk-test" || server.headers[0].Get("anthropic-version") != anthropicVersion {
		t.Fatalf("request = %s %v", server.paths[0], server.headers[0])
	}

	// The replay state carries the thinking signature back into history.
	history := []llm.Message{userMessage("weather?"), {
		Role: llm.RoleAssistant, ID: "a1",
		Content: []llm.ContentBlock{llm.ReasoningBlock("hmm"), llm.TextBlock("Sure"), llm.ToolCallBlock("toolu_1", "weather", `{"city":"Rome"}`)},
		Source:  llm.MessageSource{Kind: llm.SourceModel, Provider: "claude", Model: "m1", ReplayState: mustJSON(t, finish.ReplayState)},
	}, {Role: llm.RoleTool, ToolCallID: "toolu_1", Content: []llm.ContentBlock{llm.TextBlock("sunny")}}}
	if _, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "claude", Model: "m1", Messages: history, Tools: []llm.ToolSchema{weatherTool}})); err != nil {
		t.Fatal(err)
	}
	second := server.bodies[1]["messages"].([]any)
	assistant := second[1].(map[string]any)["content"].([]any)
	if block := assistant[0].(map[string]any); block["type"] != "thinking" || block["signature"] != "sig" {
		t.Fatalf("replayed assistant = %v", assistant)
	}
	toolResult := second[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if toolResult["type"] != "tool_result" || toolResult["tool_use_id"] != "toolu_1" {
		t.Fatalf("tool result = %v", toolResult)
	}
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAnthropicHTTPErrorIsAuth(t *testing.T) {
	server := newSSEServer(t, http.StatusUnauthorized, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	adapter := testAdapter(t, map[string]any{"claude": declared("anthropic-messages", server.URL, nil)}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "claude", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	if err != nil {
		t.Fatal(err)
	}
	failure := finishOf(t, chunks).Reason.Failure
	if failure.Code != "AUTH" || !strings.HasPrefix(failure.Message, "401 ") {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestGoogleGenerativeAIStreamsThoughtTextAndFunctionCall(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"responseId":"r1","candidates":[{"content":{"role":"model","parts":[{"text":"ponder","thought":true}]}}]}`,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Answer"}]}}]}`,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"fc1","name":"weather","args":{"city":"Lima"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":30,"cachedContentTokenCount":10,"candidatesTokenCount":4,"thoughtsTokenCount":2,"totalTokenCount":36}}`)
	adapter := testAdapter(t, map[string]any{"gem": declared("google-generative-ai", server.URL+"/v1beta", map[string]any{
		"models": []any{map[string]any{"id": "gemini-2.5-flash", "reasoningEfforts": map[string]any{"off": nil, "low": "low", "high": "high"}}},
	})}, server.Client())
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "gem", Model: "gemini-2.5-flash", ReasoningEffort: "low",
		System: strPtr("sys"), Messages: []llm.Message{userMessage("weather?")}, Tools: []llm.ToolSchema{weatherTool}}))
	if err != nil {
		t.Fatal(err)
	}
	ends := blockEnds(chunks)
	if len(ends) != 3 || ends[0].Type != llm.BlockReasoning || ends[1].Text != "Answer" || ends[2].ID != "fc1" || ends[2].Arguments != `{"city":"Lima"}` {
		t.Fatalf("blocks = %+v", ends)
	}
	if finishOf(t, chunks).Reason.Kind != llm.FinishToolCalls {
		t.Fatal("expected tool-calls finish")
	}
	if usage := usageOf(chunks); usage.InputTokens != 20 || usage.OutputTokens != 6 || *usage.CacheReadTokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
	if server.paths[0] != "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse" || server.headers[0].Get("x-goog-api-key") != "sk-test" {
		t.Fatalf("request = %s", server.paths[0])
	}
	body := server.bodies[0]
	generation := body["generationConfig"].(map[string]any)
	thinking := generation["thinkingConfig"].(map[string]any)
	if thinking["includeThoughts"] != true || thinking["thinkingBudget"] != float64(2048) {
		t.Fatalf("thinking = %v", thinking)
	}
	if body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] != "sys" {
		t.Fatalf("system = %v", body["systemInstruction"])
	}
}

func TestGoogleErrorBodyAndMissingFinish(t *testing.T) {
	server := newSSEServer(t, http.StatusBadRequest, `{"error":{"code":400,"message":"bad","status":"INVALID_ARGUMENT"}}`)
	adapter := testAdapter(t, map[string]any{"gem": declared("google-generative-ai", server.URL, nil)}, server.Client())
	chunks, _ := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "gem", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	failure := finishOf(t, chunks).Reason.Failure
	if failure.Code != "INVALID_REQUEST" || !strings.Contains(failure.Message, `"INVALID_ARGUMENT"`) {
		t.Fatalf("failure = %+v", failure)
	}
	empty := newSSEServer(t, http.StatusOK, `data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`)
	adapter = testAdapter(t, map[string]any{"gem": declared("google-generative-ai", empty.URL, nil)}, empty.Client())
	chunks, _ = drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "gem", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	failure = finishOf(t, chunks).Reason.Failure
	if failure.Message != "Google stream ended without a finish reason after receiving 1 chunk" || failure.Code != "TRANSPORT" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestCatalogRouteReusesInstalledModels(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `data: [DONE]`)
	adapter := testAdapter(t, map[string]any{"deepseek": map[string]any{"baseURL": server.URL}}, server.Client())
	models, err := adapter.ListModels("deepseek")
	if err != nil || len(models) == 0 {
		t.Fatalf("models = %v, %v", models, err)
	}
	info, err := adapter.ResolveModel(context.Background(), "deepseek", models[0].ID)
	if err != nil || info.Context == nil || info.Context.ContextWindow <= 0 {
		t.Fatalf("info = %+v, %v", info, err)
	}
	chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "deepseek", Model: models[0].ID, Messages: []llm.Message{userMessage("x")}}))
	if err != nil {
		t.Fatal(err)
	}
	if finishOf(t, chunks).Reason.Kind != llm.FinishStop {
		t.Fatalf("chunks = %+v", chunks)
	}
}

// Every catalog provider is now dispatched: the Cloudflare wrappers and the
// Copilot provider were the last three that failed with pi-ai's "has no API
// implementation" (see pi_cloudflare.go / pi_copilot.go). Their request bytes
// are pinned in testdata/pi-ai-wire.json (the `via: "models"` scenarios); what
// is left here is the unconfigured path, which pi-ai resolves before dispatch.
func TestCloudflareAndCopilotCatalogProvidersAreConfiguredByTheirOwnAuth(t *testing.T) {
	empty := &mapAuthContext{values: map[string]string{}}
	for _, provider := range []string{"cloudflare-ai-gateway", "cloudflare-workers-ai"} {
		provider := provider
		t.Run(provider, func(t *testing.T) {
			// A key alone is not enough: both need the account id, and the
			// gateway needs its id too.
			resolved, err := catalogProvider(provider).auth().APIKey.resolve(empty, nil)
			if err != nil || resolved != nil {
				t.Fatalf("unconfigured resolve = %+v, %v", resolved, err)
			}
			adapter := testAdapter(t, map[string]any{provider: map[string]any{}}, http.DefaultClient)
			models, err := adapter.ListModels(provider)
			if err != nil || len(models) == 0 {
				t.Fatalf("models = %v, %v", models, err)
			}
			chunks, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: provider, Model: models[0].ID, Messages: []llm.Message{userMessage("x")}}))
			if err != nil {
				t.Fatal(err)
			}
			if failure := finishOf(t, chunks).Reason.Failure; failure == nil || failure.Message != "Provider is not configured: "+provider {
				t.Fatalf("failure = %+v", failure)
			}
		})
	}
	t.Run("github-copilot", func(t *testing.T) {
		auth := catalogProvider("github-copilot").auth()
		if resolved, err := auth.APIKey.resolve(empty, nil); err != nil || resolved != nil {
			t.Fatalf("unconfigured resolve = %+v, %v", resolved, err)
		}
		resolved, err := auth.APIKey.resolve(&mapAuthContext{values: map[string]string{"COPILOT_GITHUB_TOKEN": "copilot-token-1"}}, nil)
		if err != nil || resolved == nil || resolved.APIKey != "copilot-token-1" {
			t.Fatalf("COPILOT_GITHUB_TOKEN resolve = %+v, %v", resolved, err)
		}
	})
}

func TestAdapterRejectsUnsupportedOptions(t *testing.T) {
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", "http://127.0.0.1:1", nil)}, http.DefaultClient)
	cases := []struct {
		options *llm.GenerateOptions
		code    string
	}{
		{&llm.GenerateOptions{Provider: "local", Model: "m1", Stop: []string{"x"}}, "UNSUPPORTED_OPTION"},
		{&llm.GenerateOptions{Provider: "other", Model: "m1"}, "NO_ADAPTER"},
		{&llm.GenerateOptions{Provider: "local", Model: "nope"}, "UNKNOWN_MODEL"},
		{&llm.GenerateOptions{Provider: "local", Model: "m1", ReasoningEffort: "high"}, "UNSUPPORTED_REASONING_EFFORT"},
	}
	for _, c := range cases {
		_, err := drain(t, adapter.Stream(c.options))
		var llmErr *llm.LlmError
		if le, ok := err.(*llm.LlmError); ok {
			llmErr = le
		}
		if llmErr == nil || llmErr.Failure.Code != c.code {
			t.Fatalf("%+v: err = %v", c.options, err)
		}
	}
}

func TestInvalidToolArgumentsFailTheCall(t *testing.T) {
	server := newSSEServer(t, http.StatusOK,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"weather","arguments":"[1"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, `data: [DONE]`)
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", server.URL, nil)}, server.Client())
	_, err := drain(t, adapter.Stream(&llm.GenerateOptions{Provider: "local", Model: "m1", Messages: []llm.Message{userMessage("x")}}))
	if le, ok := err.(*llm.LlmError); !ok || le.Failure.Code != "INVALID_TOOL_ARGUMENTS" || !strings.HasPrefix(le.Failure.Message, `Tool call "weather": `) {
		t.Fatalf("err = %v", err)
	}
}

func TestReplayDegradesOnMismatchedState(t *testing.T) {
	var reasons []string
	message := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("hi")},
		Source: llm.MessageSource{Kind: llm.SourceModel, Provider: "p", Model: "m", ReplayState: json.RawMessage(`{"response":{"kind":"pi-ai","version":1}}`)}}
	assistant, err := toPiAssistant(message, func(reason string) { reasons = append(reasons, reason) }, nil)
	if err != nil || assistant.API != "dsh-foreign" || len(reasons) != 1 || reasons[0] != "invalid pi-ai replay state: unsupported version 1" {
		t.Fatalf("assistant = %+v, reasons = %v, err = %v", assistant, reasons, err)
	}
}

func TestPrefixBindingOmitsStaleSignedThinking(t *testing.T) {
	signed := &piMessage{Role: roleAssistant, API: prefixBoundAPI, Content: []piContent{{Type: piThinking, Thinking: "t", ThinkingSignature: strPtr("s")}, {Type: piText, Text: "a"}}}
	context := &piContext{Messages: []*piMessage{{Role: roleUser, UserText: strPtr("q")}, signed, {Role: roleUser, UserText: strPtr("q2")}}}
	omitted := 0
	bound, digest := bindThinkingToPrefix(context, prefixBoundAPI, prefixDigests{}, false, func(n int) { omitted = n })
	if omitted != 1 || len(bound.Messages[1].Content) != 1 || digest == "" {
		t.Fatalf("omitted = %d, bound = %+v", omitted, bound.Messages[1])
	}
	// A recorded digest equal to the prefix keeps the thinking.
	head := chainDigest(chainDigest(digestSeed, contextHeadImage(context)), context.Messages[0].toJS())
	kept, _ := bindThinkingToPrefix(context, prefixBoundAPI, prefixDigests{signed: head}, false, func(int) { t.Fatal("unexpected omission") })
	if kept != context {
		t.Fatal("context should be unchanged")
	}
}

func TestRequestHeadersApplyWaterfallAndAttribution(t *testing.T) {
	headers, err := requestHeaders(map[string]string{"X-Route": "a"}, &llm.GenerateOptions{Provider: "p", Model: "m"}, "http://x",
		func(request PiAiRequestHeaderContext, h http.Header) (http.Header, error) {
			if request.Provider != "p" || request.BaseURL != "http://x" {
				return nil, fmt.Errorf("bad request %+v", request)
			}
			h.Set("X-Extra", "b")
			return h, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := headers.get("x-route"); v != "a" {
		t.Fatalf("headers = %+v", headers)
	}
	if v, _ := headers.get("x-extra"); v != "b" {
		t.Fatalf("headers = %+v", headers)
	}
	_, err = requestHeaders(nil, &llm.GenerateOptions{Provider: "p"}, "", func(PiAiRequestHeaderContext, http.Header) (http.Header, error) {
		return nil, &HeaderTypeError{Detail: "secret"}
	})
	if le, ok := err.(*llm.LlmError); !ok || le.Failure.Code != "REQUEST_HEADERS" || strings.Contains(le.Failure.Message, "secret") {
		t.Fatalf("err = %v", err)
	}
}

// DSH imageRequestTarget throws for an unknown route/model; the Go seam
// returns that failure instead of panicking.
func TestImageRequestTargetReturnsUnknownModel(t *testing.T) {
	adapter := testAdapter(t, map[string]any{"local": declared("openai-completions", "http://127.0.0.1:1/v1", nil)}, nil)
	image := llm.ImageAttachmentRef{Width: 10, Height: 10, Bytes: 100}
	if _, err := adapter.ImageRequestTarget("local", "missing", image); err == nil || !strings.Contains(err.Error(), `has no configured model "missing"`) {
		t.Fatalf("%v", err)
	}
	if _, err := adapter.ImageRequestTarget("local", "m1", image); err != nil {
		t.Fatal(err)
	}
}
