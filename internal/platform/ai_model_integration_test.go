package platform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// 多模型（第 21.15 节，ADR-279、ADR-280）：默认模型仍是 assistant.*；其他模型存 platform.ai_model；按用途选用。

var aiModelTestSettings = []string{
	"assistant.provider", "assistant.base_url", "assistant.model", "assistant.api_key", "assistant.max_output_tokens",
	SettingAIModelKey, SettingAIModelTitle, SettingAIModelRoutes, SettingAILightAuto, SettingAssistantVision, SettingAssistantModelParams,
}

func newAIModelEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(purpose, p string) (string, error) { return "v1:" + purpose + ":n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return c[strings.LastIndex(c, ":")+1:], nil }
	})
	e.isolateSettings(t, aiModelTestSettings...)
	clean := func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM platform.ai_model`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM platform.ai_channel`)
			return err
		})
	}
	clean()
	t.Cleanup(clean)
	return e
}

// seedDefaultModel 以设置写入默认模型（等同既有安装的单模型配置；密钥为既有密文）。
func (e *testEnv) seedDefaultModel(t *testing.T, model string) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for k, v := range map[string]any{"assistant.provider": "openai_compatible", "assistant.base_url": "http://llm.intra/v1",
			"assistant.model": model, "assistant.api_key": "v1:assistant:n:sk-default"} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, to_jsonb($2::text), now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *testEnv) resolveAIModel(t *testing.T, purpose, key string) *AIModelConfig {
	t.Helper()
	var out *AIModelConfig
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = ResolveAIModelTx(ctx, tx, purpose, key, time.Now())
		return err
	})
	return out
}

func modelsOf(v map[string]any) []map[string]any {
	var out []map[string]any
	for _, m := range v["models"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

func TestAIModelSingleModelUnchanged(t *testing.T) {
	e := newAIModelEnv(t)
	model := uniq("qwen-max-")
	e.seedDefaultModel(t, model)
	v := e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	ms := modelsOf(v)
	if len(ms) != 1 || ms[0]["isDefault"] != true || ms[0]["key"] != "default" || ms[0]["model"] != model || ms[0]["apiKeySet"] != true {
		t.Fatalf("只有默认模型时列表应只有一行: %v", v)
	}
	if strings.Contains(mustMarshalString(t, v), "sk-default") || strings.Contains(mustMarshalString(t, v), "v1:assistant") {
		t.Fatal("列表不得包含密钥或密文")
	}
	// 只有默认模型：任何用途都解析为默认（nil）
	for _, p := range AIModelPurposes {
		if got := e.resolveAIModel(t, p, ""); got != nil {
			t.Fatalf("用途 %s 应使用默认模型，got %+v", p, got)
		}
	}
}

func TestAIModelCRUDRoutesAndSetDefault(t *testing.T) {
	e := newAIModelEnv(t)
	def := uniq("qwen-max-")
	e.seedDefaultModel(t, def)
	// 新增必须带密钥
	if _, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "便宜", "provider": "openai_compatible",
		"baseUrl": "http://cheap.intra/v1", "model": "qwen-turbo"}); err == nil {
		t.Fatal("新增模型缺少 apiKey 应校验失败")
	}
	if _, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "便宜", "provider": "openai_compatible",
		"baseUrl": "ftp://x", "model": "qwen-turbo", "apiKey": "sk-cheap"}); err == nil {
		t.Fatal("非法地址应校验失败")
	}
	saved := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "便宜", "provider": "openai_compatible",
		"baseUrl": "http://cheap.intra/v1", "model": "qwen-turbo", "apiKey": "sk-cheap", "maxOutputTokens": 4096})
	key, _ := saved["key"].(string)
	if !strings.HasPrefix(key, "m") || saved["apiKeySet"] != true || saved["isDefault"] != false {
		t.Fatalf("保存结果: %v", saved)
	}
	if strings.Contains(mustMarshalString(t, saved), "sk-cheap") {
		t.Fatal("保存结果不得包含密钥")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.ai_model.save' AND args::text LIKE '%sk-cheap%'`); n != 0 {
		t.Fatal("审计不得包含密钥明文")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model m JOIN platform.ai_channel c ON c.key = m.channel_key WHERE m.key = $1 AND c.api_key = 'v1:assistant:n:sk-cheap'`, key); n != 1 {
		t.Fatal("密钥应以 assistant 用途加密保存")
	}
	// 修改：不给 apiKey 时保留原密钥
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "快速", "provider": "openai_compatible",
		"baseUrl": "http://cheap.intra/v1", "model": "qwen-turbo-latest"})
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model m JOIN platform.ai_channel c ON c.key = m.channel_key WHERE m.key = $1 AND c.api_key = 'v1:assistant:n:sk-cheap' AND m.title = '快速' AND m.max_output_tokens IS NULL`, key); n != 1 {
		t.Fatal("修改时应保留原密钥并更新其他字段")
	}
	// 默认模型不能经 save 修改
	if _, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": "default", "provider": "openai_compatible",
		"baseUrl": "http://x/v1", "model": "x"}); err == nil {
		t.Fatal("默认模型应在默认模型表单中修改")
	}
	// 按用途指定：定时任务用便宜模型；未知用途或不存在的模型拒绝
	if _, err := e.invoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"routine": "nope"}}); err == nil {
		t.Fatal("指向不存在的模型应校验失败")
	}
	if _, err := e.invoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"chat": key}}); err == nil {
		t.Fatal("未知用途应校验失败")
	}
	e.mustInvoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"routine": key, "personal": ""}})
	got := e.resolveAIModel(t, "routine", "")
	if got == nil || got.Key != key || got.Model != "qwen-turbo-latest" || got.KeyCipher != "v1:assistant:n:sk-cheap" {
		t.Fatalf("定时任务应使用便宜模型: %+v", got)
	}
	if e.resolveAIModel(t, "personal", "") != nil || e.resolveAIModel(t, "data", "") != nil {
		t.Fatal("未指定的用途应使用默认模型")
	}
	// 按 key 解析（测试连接）
	if got := e.resolveAIModel(t, "", key); got == nil || got.Key != key {
		t.Fatalf("按 key 解析: %+v", got)
	}
	list := e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	if r := list["routes"].(map[string]any); r["routine"] != key || len(r) != 1 {
		t.Fatalf("routes: %v", list["routes"])
	}
	for _, m := range modelsOf(list) {
		uses := mustMarshalString(t, m["usedFor"])
		if m["key"] == key && uses != `["routine"]` {
			t.Fatalf("便宜模型用途: %v", m)
		}
		if m["isDefault"] == true && (strings.Contains(uses, "routine") || !strings.Contains(uses, "personal")) {
			t.Fatalf("默认模型用途: %v", m)
		}
	}
	// settings.update 不能直接改路由与默认模型标识
	if _, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": SettingAIModelRoutes, "value": map[string]any{}}); err == nil {
		t.Fatal("assistant.model_routes 应只读")
	}
	// 设为默认 = 交换：密文原样搬移，key 随模型移动，用途指定不变
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": key})
	var model, apiKey, mkey string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT value #>> '{}' FROM platform.setting WHERE key = 'assistant.model'),
(SELECT value #>> '{}' FROM platform.setting WHERE key = 'assistant.api_key'),
(SELECT value #>> '{}' FROM platform.setting WHERE key = $1)`, SettingAIModelKey).Scan(&model, &apiKey, &mkey)
	})
	if model != "qwen-turbo-latest" || apiKey != "v1:assistant:n:sk-cheap" || mkey != key {
		t.Fatalf("交换后默认模型设置: %s %s %s", model, apiKey, mkey)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model m JOIN platform.ai_channel c ON c.key = m.channel_key WHERE m.key = 'default' AND m.model = $1 AND c.api_key = 'v1:assistant:n:sk-default'`, def); n != 1 {
		t.Fatal("原默认模型应成为一行 ai_model（密文原样）")
	}
	if e.resolveAIModel(t, "routine", "") != nil {
		t.Fatal("定时任务指定的模型现在是默认模型，应解析为默认")
	}
	if got := e.resolveAIModel(t, "", "default"); got == nil || got.Model != def {
		t.Fatalf("原默认模型按 key 解析: %+v", got)
	}
	// 删除：默认模型不能删；删除非默认模型时清除指向它的用途
	if _, err := e.invoke(t, e.admin, "platform.ai_model.delete", map[string]any{"key": key}); err == nil {
		t.Fatal("默认模型不能删除")
	}
	e.mustInvoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"data": "default"}})
	e.mustInvoke(t, e.admin, "platform.ai_model.delete", map[string]any{"key": "default"})
	list = e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	if len(modelsOf(list)) != 1 || len(list["routes"].(map[string]any)) != 0 {
		t.Fatalf("删除后: %v", list)
	}
}

// 轻任务自动用最便宜的已定价模型（ADR-280）；列表显示价目状态。
func TestAIModelLightAutoCheapest(t *testing.T) {
	e := newAIModelEnv(t)
	def := uniq("strong-")
	cheap := uniq("cheap-")
	unpriced := uniq("unpriced-")
	e.seedDefaultModel(t, def)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": def, "inputPerMtok": 4, "outputPerMtok": 12, "effectiveFrom": past})
	e.mustInvoke(t, e.admin, "platform.billing.price.set", map[string]any{"modelId": cheap, "inputPerMtok": 0.3, "outputPerMtok": 0.6, "effectiveFrom": past})
	c := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"provider": "openai_compatible", "baseUrl": "http://a/v1", "model": cheap, "apiKey": "k1"})
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"provider": "openai_compatible", "baseUrl": "http://b/v1", "model": unpriced, "apiKey": "k2"})
	if e.resolveAIModel(t, "light", "") != nil {
		t.Fatal("未开启自动时轻任务用默认模型")
	}
	e.mustInvoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{}, "lightAuto": true})
	if got := e.resolveAIModel(t, "light", ""); got == nil || got.Key != c["key"] {
		t.Fatalf("轻任务应自动用最便宜的已定价模型: %+v", got)
	}
	if e.resolveAIModel(t, "personal", "") != nil {
		t.Fatal("自动选择只作用于轻任务")
	}
	list := e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})
	if list["lightAuto"] != true {
		t.Fatalf("lightAuto: %v", list)
	}
	for _, m := range modelsOf(list) {
		want := m["model"] != unpriced
		if m["priced"] != want {
			t.Fatalf("价目状态: %v", m)
		}
	}
	// 计费前置检查覆盖在用的非默认模型
	var unpricedKey any
	for _, m := range modelsOf(list) {
		if m["model"] == unpriced {
			unpricedKey = m["key"]
		}
	}
	e.mustInvoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"personal": unpricedKey}})
	r, err := e.svc.BillingReadiness(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), unpriced) || !strings.Contains(strings.Join(r.UnpricedModels, ","), unpriced) {
		t.Fatalf("readiness 应提示在用的未定价模型: %+v", r)
	}
}

// seedAIModelExamples 为契约测试准备多模型示例：默认模型 + m0a1b2c3d（设为默认、用途指定）+ m0a1b2c3e（删除）。
func (e *testEnv) seedAIModelExamples(t *testing.T) {
	t.Helper()
	e.isolateSettings(t, aiModelTestSettings...)
	e.seedDefaultModel(t, "qwen-max")
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, k := range []string{"m0a1b2c3d", "m0a1b2c3e"} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.ai_model (key, title, provider, base_url, api_key, model, updated_at, channel_key)
VALUES ($1, '快速', 'openai_compatible', 'http://llm.intra/v1', '', 'qwen-turbo', now(), 'default')
ON CONFLICT (key) DO NOTHING`, k); err != nil {
				return err
			}
		}
		// 渠道示例（ADR-491）：c0a1b2c3d 供 ai_model.save 挂模型，c0a1b2c3e 供 ai_channel.delete
		for _, k := range []string{"c0a1b2c3d", "c0a1b2c3e"} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.ai_channel (key, title, provider, base_url, api_key, updated_at)
VALUES ($1, '阿里云', 'openai_compatible', 'https://dashscope.intra/v1', 'v1:assistant:n:sk-x', now())
ON CONFLICT (key) DO NOTHING`, k); err != nil {
				return err
			}
		}
		return nil
	})
	t.Cleanup(func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM platform.ai_model`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM platform.ai_channel`)
			return err
		})
	})
}

// "支持读图" 开关（ADR-430）：新增时省略按推断（visionAuto）；显式值保存；修改时省略不变、null 恢复推断；
// 默认模型读 assistant.supports_vision；设为默认（交换）时开关随模型移动；status.personal.seesImages 按个人助理用途选用的模型。
func TestAIModelVisionFlag(t *testing.T) {
	e := newAIModelEnv(t)
	e.seedDefaultModel(t, "qwen-max") // 推断不支持
	byKey := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, m := range modelsOf(e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})) {
			out[m["key"].(string)] = m
		}
		return out
	}
	if d := byKey()["default"]; d["vision"] != false || d["visionAuto"] != true {
		t.Fatalf("默认模型未设置时按推断: %v", d)
	}
	saved := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "看图", "provider": "openai_compatible",
		"baseUrl": "http://vl.intra/v1", "model": "qwen-vl-max", "apiKey": "sk-vl"})
	key := saved["key"].(string)
	if saved["vision"] != true || saved["visionAuto"] != true {
		t.Fatalf("新增省略 vision 时按推断: %v", saved)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model WHERE key = $1 AND supports_vision IS NULL`, key); n != 1 {
		t.Fatal("省略时存 NULL（推断）")
	}
	// 显式关闭
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "看图", "provider": "openai_compatible",
		"baseUrl": "http://vl.intra/v1", "model": "qwen-vl-max", "vision": false})
	if m := byKey()[key]; m["vision"] != false || m["visionAuto"] != false {
		t.Fatalf("显式关闭: %v", m)
	}
	// 修改时省略：不变
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "看图2", "provider": "openai_compatible",
		"baseUrl": "http://vl.intra/v1", "model": "qwen-vl-max"})
	if m := byKey()[key]; m["vision"] != false || m["title"] != "看图2" {
		t.Fatalf("修改时省略 vision 应保持: %v", m)
	}
	// null 恢复推断
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "看图", "provider": "openai_compatible",
		"baseUrl": "http://vl.intra/v1", "model": "qwen-vl-max", "vision": nil})
	if m := byKey()[key]; m["vision"] != true || m["visionAuto"] != true {
		t.Fatalf("null 恢复推断: %v", m)
	}
	// 显式开启后用于个人助理：status.personal.seesImages = true；回到默认模型（不支持）为 false
	e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "看图", "provider": "openai_compatible",
		"baseUrl": "http://vl.intra/v1", "model": "qwen-vl-max", "vision": true})
	cfg := true
	e2 := newTestEnv(t, func(d *Deps) { d.AssistantConfigured = func(context.Context) (bool, error) { return cfg, nil } })
	seen := func() any {
		r := e2.mustInvoke(t, e2.admin, "platform.assistant.status", map[string]any{})
		return r["personal"].(map[string]any)["seesImages"]
	}
	if got := seen(); got != false {
		t.Fatalf("个人助理用默认模型（不支持）: seesImages=%v", got)
	}
	e.mustInvoke(t, e.admin, "platform.ai_model.routes.set", map[string]any{"routes": map[string]any{"personal": key}})
	if got := seen(); got != true {
		t.Fatalf("个人助理指定看图模型: seesImages=%v", got)
	}
	// 设为默认：开关随模型移动（显式 true 写入 assistant.supports_vision；原默认模型推断值保存为 NULL）
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": key})
	ms := byKey()
	if ms[key]["isDefault"] != true || ms[key]["vision"] != true || ms[key]["visionAuto"] != false {
		t.Fatalf("交换后新默认模型的开关: %v", ms[key])
	}
	if ms["default"]["isDefault"] != false || ms["default"]["vision"] != false || ms["default"]["visionAuto"] != true {
		t.Fatalf("交换后原默认模型的开关: %v", ms["default"])
	}
	// 默认模型经 settings 写入显式值
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.setting SET value = 'false'::jsonb WHERE key = $1`, SettingAssistantVision)
		return err
	})
	if d := byKey()[key]; d["vision"] != false || d["visionAuto"] != false {
		t.Fatalf("默认模型的显式关闭: %v", d)
	}
}
