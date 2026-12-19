package platform

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 渠道 → 模型（ADR-491）：渠道保存接入方式（协议、地址、密钥），模型挂在渠道下只填模型名与参数；
// 默认渠道是 assistant.* 设置，其他渠道存 platform.ai_channel。

func newAIChannelEnv(t *testing.T) *testEnv {
	t.Helper()
	return newAIModelEnv(t)
}

func channelsOf(v map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, c := range v["channels"].([]any) {
		m := c.(map[string]any)
		out[m["key"].(string)] = m
	}
	return out
}

func TestAIChannelModelsUseChannelConnection(t *testing.T) {
	e := newAIChannelEnv(t)
	e.seedDefaultModel(t, uniq("qwen-max-"))

	ch := e.mustInvoke(t, e.admin, "platform.ai_channel.save", map[string]any{"title": "阿里云", "provider": "openai_compatible",
		"baseUrl": "https://dashscope.intra/v1", "apiKey": "sk-ali"})
	ck, _ := ch["key"].(string)
	if ck == "" || ck == "default" || ch["apiKeySet"] != true || strings.Contains(mustMarshalString(t, ch), "sk-ali") {
		t.Fatalf("新增渠道结果: %v", ch)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_channel WHERE key = $1 AND api_key = 'v1:assistant:n:sk-ali'`, ck); n != 1 {
		t.Fatal("渠道密钥应以 assistant 用途加密保存")
	}
	// 渠道下的模型只填模型名
	m := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": ck, "title": "快速", "model": "qwen-turbo"})
	mk, _ := m["key"].(string)
	if m["channelKey"] != ck || m["baseUrl"] != "https://dashscope.intra/v1" || m["apiKeySet"] != true {
		t.Fatalf("渠道下的模型应使用渠道的接入方式: %v", m)
	}
	got := e.resolveAIModel(t, "", mk)
	if got == nil || got.BaseURL != "https://dashscope.intra/v1" || got.KeyCipher != "v1:assistant:n:sk-ali" || got.Model != "qwen-turbo" {
		t.Fatalf("解析模型: %+v", got)
	}
	// 改渠道地址与密钥：渠道下的模型随之生效
	e.mustInvoke(t, e.admin, "platform.ai_channel.save", map[string]any{"key": ck, "title": "阿里云", "provider": "openai_compatible",
		"baseUrl": "https://dashscope2.intra/v1", "apiKey": "sk-ali2"})
	got = e.resolveAIModel(t, "", mk)
	if got.BaseURL != "https://dashscope2.intra/v1" || got.KeyCipher != "v1:assistant:n:sk-ali2" {
		t.Fatalf("改渠道后模型应使用新接入方式: %+v", got)
	}
	// 修改渠道时省略 apiKey 保留原密钥
	e.mustInvoke(t, e.admin, "platform.ai_channel.save", map[string]any{"key": ck, "title": "阿里云（华东）", "provider": "openai_compatible",
		"baseUrl": "https://dashscope2.intra/v1"})
	if got = e.resolveAIModel(t, "", mk); got.KeyCipher != "v1:assistant:n:sk-ali2" {
		t.Fatalf("省略 apiKey 应保留原密钥: %+v", got)
	}

	// 列表：默认渠道 + 新渠道；模型带 channelKey
	v := e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	chs := channelsOf(v)
	if d := chs["default"]; d == nil || d["isDefault"] != true || d["baseUrl"] != "http://llm.intra/v1" || d["apiKeySet"] != true {
		t.Fatalf("默认渠道: %v", chs)
	}
	if c := chs[ck]; c == nil || c["title"] != "阿里云（华东）" || c["isDefault"] != false || c["models"] != float64(1) {
		t.Fatalf("新渠道: %v", chs)
	}
	for _, mm := range modelsOf(v) {
		want := "default"
		if mm["key"] == mk {
			want = ck
		}
		if mm["channelKey"] != want {
			t.Fatalf("模型 %v 的渠道应为 %s", mm, want)
		}
	}
	if strings.Contains(mustMarshalString(t, v), "sk-ali") || strings.Contains(mustMarshalString(t, v), "v1:assistant") {
		t.Fatal("列表不得包含密钥或密文")
	}

	// 渠道下还有模型时不能删除
	_, err := e.invoke(t, e.admin, "platform.ai_channel.delete", map[string]any{"key": ck})
	wantCode(t, err, contract.CodeValidationFailed)
	e.mustInvoke(t, e.admin, "platform.ai_model.delete", map[string]any{"key": mk})
	e.mustInvoke(t, e.admin, "platform.ai_channel.delete", map[string]any{"key": ck})
	if n := e.count(t, `SELECT count(*) FROM platform.ai_channel WHERE key = $1`, ck); n != 0 {
		t.Fatal("渠道应已删除")
	}
	// 默认渠道不能删除；不存在的渠道不能挂模型
	_, err = e.invoke(t, e.admin, "platform.ai_channel.delete", map[string]any{"key": "default"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": "cnope", "model": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
}

func TestAIChannelDefaultChannelModels(t *testing.T) {
	e := newAIChannelEnv(t)
	def := uniq("qwen-max-")
	e.seedDefaultModel(t, def)
	// 默认渠道下再加一个模型：接入方式取 assistant.*
	m := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": "default", "model": "qwen-plus"})
	mk, _ := m["key"].(string)
	got := e.resolveAIModel(t, "", mk)
	if got == nil || got.BaseURL != "http://llm.intra/v1" || got.KeyCipher != "v1:assistant:n:sk-default" || got.ChannelKey != "default" {
		t.Fatalf("默认渠道下的模型: %+v", got)
	}
	// 同在默认渠道：可设为默认，原默认模型留在默认渠道
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": mk})
	v := e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	for _, mm := range modelsOf(v) {
		if mm["channelKey"] != "default" {
			t.Fatalf("交换后两个模型都应在默认渠道: %v", mm)
		}
		if (mm["model"] == "qwen-plus") != (mm["isDefault"] == true) {
			t.Fatalf("qwen-plus 应为默认: %v", mm)
		}
	}
	// 其他渠道的模型设为默认：默认渠道换成该渠道的接入方式；原默认渠道（含两个模型）另存为一个渠道；空出来的渠道删除
	ch := e.mustInvoke(t, e.admin, "platform.ai_channel.save", map[string]any{"provider": "openai_compatible",
		"baseUrl": "https://other.intra/v1", "apiKey": "sk-o"})
	o := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"channelKey": ch["key"], "model": "glm-5"})
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": o["key"]})
	v = e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	chs := channelsOf(v)
	if d := chs["default"]; d["baseUrl"] != "https://other.intra/v1" || d["models"] != float64(1) {
		t.Fatalf("默认渠道应换成 other: %v", chs)
	}
	if chs[ch["key"].(string)] != nil {
		t.Fatalf("空出来的渠道应删除: %v", chs)
	}
	var moved string
	for k, c := range chs {
		if k != "default" {
			if c["baseUrl"] != "http://llm.intra/v1" || c["models"] != float64(2) {
				t.Fatalf("原默认渠道应另存且带两个模型: %v", c)
			}
			moved = k
		}
	}
	for _, mm := range modelsOf(v) {
		if mm["model"] == "glm-5" && (mm["isDefault"] != true || mm["channelKey"] != "default") {
			t.Fatalf("glm-5 应为默认且在默认渠道: %v", mm)
		}
		if mm["model"] != "glm-5" && mm["channelKey"] != moved {
			t.Fatalf("原默认渠道的模型应移到另存的渠道: %v", mm)
		}
	}
	got = e.resolveAIModel(t, "", modelsOf(v)[1]["key"].(string))
	if got.KeyCipher != "v1:assistant:n:sk-default" {
		t.Fatalf("另存渠道应带原密钥: %+v", got)
	}
}

func TestAIModelSaveWithoutChannelCreatesChannel(t *testing.T) {
	e := newAIChannelEnv(t)
	e.seedDefaultModel(t, uniq("qwen-max-"))
	// 兼容旧调用：不给 channelKey、直接给接入方式 → 自动建一个渠道（标题取地址的主机名）
	m := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "便宜", "provider": "openai_compatible",
		"baseUrl": "http://cheap.intra:8000/v1", "model": "qwen-turbo", "apiKey": "sk-cheap"})
	ck, _ := m["channelKey"].(string)
	if ck == "" || ck == "default" {
		t.Fatalf("应自动建渠道: %v", m)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_channel WHERE key = $1 AND title = 'cheap.intra' AND api_key = 'v1:assistant:n:sk-cheap'`, ck); n != 1 {
		t.Fatal("自动建的渠道应带接入方式与密钥")
	}
}
