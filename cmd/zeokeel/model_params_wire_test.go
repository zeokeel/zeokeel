package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// bodyDoer 记录请求体后返回错误（不真正发请求）。
type bodyDoer struct{ body map[string]any }

func (d *bodyDoer) DoWith(_ context.Context, req *http.Request, _ outbound.RequestOptions) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	d.body = nil
	_ = json.Unmarshal(b, &d.body)
	return nil, errors.New("测试：不发请求")
}

// 模型参数（ADR-520）：默认模型读 assistant.model_params；非默认模型用 ai_model.params（不继承默认模型的）；
// 连接测试可带未保存的参数（覆盖已保存的）。
func TestModelParamsWiring(t *testing.T) {
	s, err := assistantSettingsFrom(map[string]json.RawMessage{"assistant.model_params": json.RawMessage(`{"temperature":0.2}`)}, nil)
	if err != nil || !reflect.DeepEqual(s.Params, map[string]any{"temperature": 0.2}) {
		t.Fatalf("默认模型应读 assistant.model_params: %v %v", s.Params, err)
	}
	if _, err := assistantSettingsFrom(map[string]json.RawMessage{"assistant.model_params": json.RawMessage(`[1]`)}, nil); err == nil {
		t.Fatal("model_params 必须是对象")
	}
	out, err := applyAIModel(s, &platform.AIModelConfig{Key: "m1", Provider: "openai_responses", BaseURL: "http://x", Model: "m",
		Params: map[string]any{"top_p": 0.5}}, nil)
	if err != nil || !reflect.DeepEqual(out.Params, map[string]any{"top_p": 0.5}) {
		t.Fatalf("非默认模型用自己的参数: %v %v", out.Params, err)
	}
	out, _ = applyAIModel(s, &platform.AIModelConfig{Key: "m2", Provider: "openai_compatible", BaseURL: "http://x", Model: "m"}, nil)
	if out.Params != nil {
		t.Fatalf("非默认模型未设置时没有参数，不继承默认模型: %v", out.Params)
	}

	d := &bodyDoer{}
	src := &keyRecorder{s: assistant.Settings{Provider: assistant.ProviderOpenAICompatible, BaseURL: "http://x/v1", APIKey: "k", Model: "m",
		Params: map[string]any{"temperature": 0.2}}}
	_, _ = assistantProbe(context.Background(), src, d, time.Minute, platform.AssistantProbe{})
	if d.body["temperature"] != 0.2 {
		t.Fatalf("连接测试应带已保存的参数: %v", d.body)
	}
	_, _ = assistantProbe(context.Background(), src, d, time.Minute, platform.AssistantProbe{Params: map[string]any{"top_k": 3.0}, ParamsGiven: true})
	if d.body["top_k"] != 3.0 || d.body["temperature"] != nil {
		t.Fatalf("连接测试给出参数时覆盖已保存的: %v", d.body)
	}
}
