package main

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 企业机器人指定模型（ADR-392）：BillingBindingKey 按「AI 模型」页保存的模型 key 读取设置并冻结。
func TestAgentBillingBindingKey(t *testing.T) {
	src := &keyRecorder{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "https://x", APIKey: "k", Model: "m-bot"}}
	b := &agentBillingModel{settings: src}
	var _ platform.AgentBillingBindingKey = b
	model, binding, err := b.BillingBindingKey(context.Background(), "cheap")
	if err != nil || model != "m-bot" {
		t.Fatalf("BillingBindingKey: %s %v", model, err)
	}
	if s, ok := binding.(assistant.Settings); !ok || s.Model != "m-bot" {
		t.Fatalf("binding: %#v", binding)
	}
	if len(src.keys) != 1 || src.keys[0] != "cheap" {
		t.Fatalf("应按模型 key 读取设置: %v", src.keys)
	}
}
