package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 上下文长度按模型（ADR-465）：默认模型读 assistant.context_window；非默认模型用 ai_model.context_window（未设置 = 默认 128000，
// 不继承默认模型的值）；agentModelAdapter 按用途报告给平台。
func TestContextWindowWiring(t *testing.T) {
	s, err := assistantSettingsFrom(map[string]json.RawMessage{"assistant.context_window": json.RawMessage(`32000`)}, nil)
	if err != nil || s.ContextWindow == nil || *s.ContextWindow != 32000 {
		t.Fatalf("默认模型应读 assistant.context_window: %+v %v", s.ContextWindow, err)
	}
	if _, err := assistantSettingsFrom(map[string]json.RawMessage{"assistant.context_window": json.RawMessage(`"x"`)}, nil); err == nil {
		t.Fatal("context_window 必须是整数")
	}
	n := 8000
	out, err := applyAIModel(s, &platform.AIModelConfig{Key: "m1", Provider: "openai_compatible", BaseURL: "http://x", Model: "m", ContextWindow: &n}, nil)
	if err != nil || out.ContextTokens() != 8000 {
		t.Fatalf("非默认模型用自己的上下文长度: %d %v", out.ContextTokens(), err)
	}
	out, _ = applyAIModel(s, &platform.AIModelConfig{Key: "m2", Provider: "openai_compatible", BaseURL: "http://x", Model: "m"}, nil)
	if out.ContextTokens() != assistant.DefaultContextWindow {
		t.Fatalf("非默认模型未设置时按默认值，不继承默认模型: %d", out.ContextTokens())
	}

	src := &purposeRecorder{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "http://x", APIKey: "k", Model: "m", ContextWindow: &n}}
	a := &agentModelAdapter{settings: src}
	var _ platform.AgentContextModel = a
	if got := a.ContextWindow(context.Background(), "routine"); got != 8000 {
		t.Fatalf("ContextWindow = %d", got)
	}
	if len(src.purposes) != 1 || src.purposes[0] != "routine" {
		t.Fatalf("应按用途读取设置: %v", src.purposes)
	}
	if got := (&agentModelAdapter{settings: &purposeRecorder{s: assistant.Settings{}}}).ContextWindow(context.Background(), "x"); got != 0 {
		t.Fatalf("未配置时返回 0（沿用平台全局值）: %d", got)
	}
}
