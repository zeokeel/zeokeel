package platform

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 模型参数（ADR-520，迁移 0073）：默认模型为 assistant.model_params，其他模型为 ai_model.params；
// 修改时省略 = 不变，null 或 {} = 清除；按所属渠道的协议拒绝保留字段；设为默认时随模型移动。
func TestAIModelParams(t *testing.T) {
	e := newAIModelEnv(t)
	e.seedDefaultModel(t, "qwen-max")
	byKey := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, m := range modelsOf(e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})) {
			out[m["key"].(string)] = m
		}
		return out
	}
	if d := byKey()["default"]; d["params"] != nil {
		t.Fatalf("默认模型未设置时为 null: %v", d)
	}
	params := map[string]any{"temperature": 0.3, "reasoning": map[string]any{"effort": "low"}}
	saved := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "推理", "provider": "openai_compatible",
		"baseUrl": "http://r.intra/v1", "model": "o4-mini", "apiKey": "sk-r", "params": params})
	key := saved["key"].(string)
	if !reflect.DeepEqual(saved["params"], params) {
		t.Fatalf("保存后应回显参数: %v", saved["params"])
	}
	if got := e.resolveAIModel(t, "", key); got == nil || !reflect.DeepEqual(got.Params, params) {
		t.Fatalf("解析模型应带参数: %+v", got)
	}
	// 修改时省略 params：不变
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "推理2", "model": "o4-mini"})
	if m := byKey()[key]; !reflect.DeepEqual(m["params"], params) {
		t.Fatalf("省略 params 应保留: %v", m)
	}
	// 保留字段按渠道协议拒绝
	_, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "推理", "model": "o4-mini",
		"params": map[string]any{"max_tokens": 10}})
	if err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("保留字段应拒绝: %v", err)
	}
	// 设为默认：参数写入 assistant.model_params；原默认模型（未设置）为 NULL
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": key})
	ms := byKey()
	if !reflect.DeepEqual(ms[key]["params"], params) || ms["default"]["params"] != nil {
		t.Fatalf("交换后: new=%v old=%v", ms[key], ms["default"])
	}
	if n := e.count(t, `SELECT count(*) FROM platform.setting WHERE key = 'assistant.model_params' AND value @> '{"temperature":0.3}'::jsonb`); n != 1 {
		t.Fatal("新默认模型的参数应写入 assistant.model_params")
	}
	// 换回：设置被删除，参数回到行上
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": "default"})
	if n := e.count(t, `SELECT count(*) FROM platform.setting WHERE key = 'assistant.model_params'`); n != 0 {
		t.Fatal("换回未设置的模型后应删除 assistant.model_params")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model WHERE key = $1 AND params @> '{"temperature":0.3}'::jsonb`, key); n != 1 {
		t.Fatal("参数应随模型回到 ai_model 行")
	}
	// null 清除
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "推理", "model": "o4-mini", "params": nil})
	if m := byKey()[key]; m["params"] != nil {
		t.Fatalf("null 应清除: %v", m)
	}
	// 默认模型读 assistant.model_params（经 settings.update 校验）
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "assistant.model_params", "value": map[string]any{"top_p": 0.5}})
	if d := byKey()["default"]; !reflect.DeepEqual(d["params"], map[string]any{"top_p": 0.5}) {
		t.Fatalf("默认模型读 assistant.model_params: %v", d)
	}
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": "assistant.model_params", "value": map[string]any{"input": "x"}}); err == nil {
		t.Fatal("默认模型参数按全部协议的保留字段校验")
	}
}

// OpenAI Responses 协议（ADR-520）：渠道与默认模型都可以选；渠道下模型按该协议的保留字段校验。
func TestAIChannelOpenAIResponses(t *testing.T) {
	e := newAIModelEnv(t)
	e.seedDefaultModel(t, "qwen-max")
	ch := e.mustInvoke(t, e.admin, "platform.ai_channel.save", map[string]any{"title": "OpenAI", "provider": "openai_responses",
		"baseUrl": "https://api.openai.intra/v1", "apiKey": "sk-o"})
	ck := ch["key"].(string)
	if ch["provider"] != "openai_responses" {
		t.Fatalf("渠道协议: %v", ch)
	}
	if _, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": ck, "model": "gpt-5",
		"params": map[string]any{"instructions": "x"}}); err == nil || !strings.Contains(err.Error(), "instructions") {
		t.Fatalf("Responses 协议的保留字段应拒绝: %v", err)
	}
	m := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": ck, "model": "gpt-5",
		"params": map[string]any{"max_tokens": 1, "reasoning": map[string]any{"effort": "high"}}})
	if m["provider"] != "openai_responses" || m["vision"] != true {
		t.Fatalf("Responses 渠道下的模型: %v", m)
	}
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "assistant.provider", "value": "openai_responses"})
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		d, err := defaultAIModelTx(ctx, tx)
		if err == nil && d.Provider != "openai_responses" {
			t.Errorf("默认模型协议: %s", d.Provider)
		}
		return err
	})
}
