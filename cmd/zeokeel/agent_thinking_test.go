package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 平台侧思考回调桥接到模型适配层：OpenAI 兼容端的 reasoning_content 外送（ADR-325）。
func TestAgentModelAdapterBridgesThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range []string{
			`{"choices":[{"index":0,"delta":{"reasoning_content":"想想"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"好"}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`[DONE]`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
		}
	}))
	defer srv.Close()
	src := &fakeAgentSettingsSource{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "m"}}
	adapter := &agentModelAdapter{settings: src, doer: testAgentDoer(t)}
	var thinking string
	ctx := platform.WithAgentThinkingSink(context.Background(), func(s string) { thinking += s })
	if _, err := adapter.Stream(ctx, platform.AgentModelRequest{MaxTokens: 10}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if thinking != "想想" {
		t.Fatalf("思考回调 = %q", thinking)
	}
}
