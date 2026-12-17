package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 多模型（ADR-279）：非默认模型的接入配置覆盖默认设置；全局上限（每日 token、修复轮数）保持默认设置的值。
func TestApplyAIModel(t *testing.T) {
	fix := 2
	base := assistant.Settings{Provider: assistant.ProviderAnthropic, BaseURL: "https://a", APIKey: "sk-default", Model: "strong",
		MaxTokensPerDay: 1000, MaxFixRounds: &fix}
	out, err := applyAIModel(base, nil, nil)
	if err != nil || out.Model != "strong" || out.APIKey != "sk-default" {
		t.Fatalf("nil 表示默认模型: %+v %v", out, err)
	}
	n := 4096
	m := &platform.AIModelConfig{Key: "m1", Provider: "openai_compatible", BaseURL: "http://cheap/v1", KeyCipher: "enc:sk-cheap", Model: "cheap", MaxOutputTokens: &n}
	dec := func(c string) ([]byte, error) { return []byte(strings.TrimPrefix(c, "enc:")), nil }
	out, err = applyAIModel(base, m, dec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Provider != "openai_compatible" || out.BaseURL != "http://cheap/v1" || out.APIKey != "sk-cheap" || out.Model != "cheap" ||
		out.MaxOutputTokens == nil || *out.MaxOutputTokens != 4096 {
		t.Fatalf("应使用非默认模型的接入配置: %+v", out)
	}
	if out.MaxTokensPerDay != 1000 || out.MaxFixRounds == nil || *out.MaxFixRounds != 2 {
		t.Fatalf("全局上限应保持: %+v", out)
	}
	m.MaxOutputTokens = nil
	if out, _ = applyAIModel(base, m, dec); out.MaxOutputTokens != nil {
		t.Fatal("未设置单次输出上限时取服务默认")
	}
	// "支持读图" 取该模型的开关（ADR-430）
	if out, _ = applyAIModel(base, m, dec); out.Vision {
		t.Fatal("cheap 推断不支持读图")
	}
	on := true
	m.Vision = &on
	if out, _ = applyAIModel(base, m, dec); !out.Vision {
		t.Fatal("显式开启应生效")
	}
	if _, err := applyAIModel(base, m, func(string) ([]byte, error) { return nil, errors.New("bad") }); err == nil ||
		strings.Contains(err.Error(), "sk-") {
		t.Fatalf("解密失败应报错且不含密钥: %v", err)
	}
}

// purposeRecorder 记录 AssistantSettings 读取时上下文中的用途。
type purposeRecorder struct {
	s        assistant.Settings
	purposes []string
}

func (p *purposeRecorder) AssistantSettings(ctx context.Context) (assistant.Settings, error) {
	p.purposes = append(p.purposes, assistant.ModelPurposeFrom(ctx))
	return p.s, nil
}

// Agent 运行时按用途冻结模型：BillingBindingFor 带用途读取设置；无冻结快照时 Stream 按请求的用途读取。
func TestAgentBillingBindingFor(t *testing.T) {
	src := &purposeRecorder{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "https://x", APIKey: "k", Model: "m-routine"}}
	b := &agentBillingModel{settings: src}
	model, binding, err := b.BillingBindingFor(context.Background(), "routine")
	if err != nil || model != "m-routine" {
		t.Fatalf("BillingBindingFor: %s %v", model, err)
	}
	if s, ok := binding.(assistant.Settings); !ok || s.Model != "m-routine" {
		t.Fatalf("binding: %#v", binding)
	}
	if len(src.purposes) != 1 || src.purposes[0] != "routine" {
		t.Fatalf("应按 routine 用途读取设置: %v", src.purposes)
	}
	adapter := &agentModelAdapter{settings: src, doer: testAgentDoer(t)}
	_, _ = adapter.Stream(context.Background(), platform.AgentModelRequest{Purpose: "personal",
		Messages: []platform.AgentMessage{{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "hi"}}}}}, nil)
	if len(src.purposes) != 2 || src.purposes[1] != "personal" {
		t.Fatalf("Stream 无快照时应按请求用途读取设置: %v", src.purposes)
	}
}

type keyRecorder struct {
	s    assistant.Settings
	keys []string
}

func (k *keyRecorder) AssistantSettings(ctx context.Context) (assistant.Settings, error) {
	k.keys = append(k.keys, assistant.ModelKeyFrom(ctx))
	return k.s, nil
}

// 测试连接带 modelKey 时按该模型已保存的设置测试（省略的字段与密钥取该模型的）。
func TestAssistantProbeModelKey(t *testing.T) {
	src := &keyRecorder{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1", APIKey: "k", Model: "m"}}
	_, _ = assistantProbe(context.Background(), src, testAgentDoer(t), time.Minute, platform.AssistantProbe{ModelKey: "m1a2b3c4d"})
	if len(src.keys) != 1 || src.keys[0] != "m1a2b3c4d" {
		t.Fatalf("应按 modelKey 读取设置: %v", src.keys)
	}
}
