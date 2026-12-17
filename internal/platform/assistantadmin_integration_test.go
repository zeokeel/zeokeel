package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// platform.settings.update 的批量形式（values + secrets）：一次确认、一个事务写入多项设置（控制台 "AI 模型" 页保存）。
func TestSettingsUpdateBatch(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(purpose, plain string) (string, error) { return "v1:dek_" + purpose + ":n:" + plain + "-enc", nil }
	})
	model := uniq("qwen-")
	args := map[string]any{
		"values": map[string]any{"assistant.provider": "openai_compatible", "assistant.base_url": "http://127.0.0.1:9/v1",
			"assistant.model": model, "assistant.max_fix_rounds": 2},
		"secrets": map[string]any{"assistant.api_key": "sk-batch-secret"},
	}
	res, err := e.invokeWith(t, mustSpec(t, e, "platform.settings.update"), e.admin, args)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value)
	var outv struct {
		Values map[string]any `json:"values"`
	}
	_ = json.Unmarshal(b, &outv)
	vals := outv.Values
	if vals["assistant.api_key"] != "***" || vals["assistant.provider"] != "openai_compatible" {
		t.Fatalf("输出: %v", res.Value)
	}
	got := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{"assistant.model", "assistant.max_fix_rounds", "assistant.api_key"}})["settings"].(map[string]any)
	if got["assistant.model"] != model || got["assistant.max_fix_rounds"] != float64(2) || got["assistant.api_key"] != "***" {
		t.Fatalf("读取: %v", got)
	}
	var stored, audit string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT value #>> '{}' FROM platform.setting WHERE key = 'assistant.api_key'`).Scan(&stored); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT args::text FROM platform.audit WHERE capability_id = 'platform.settings.update' AND args::text LIKE '%'||$1||'%' ORDER BY at DESC LIMIT 1`, model).Scan(&audit)
	})
	if stored != "v1:dek_assistant:n:sk-batch-secret-enc" || strings.Contains(audit, "sk-batch-secret") || !strings.Contains(audit, model) {
		t.Fatalf("stored=%s audit=%s", stored, audit)
	}

	// 校验失败时整批不写入
	bad := []map[string]any{
		{"values": map[string]any{"assistant.model": uniq("m-"), "assistant.max_fix_rounds": 9}},
		{"values": map[string]any{"assistant.api_key": "sk"}},                // 密钥只能放在 secrets
		{"secrets": map[string]any{"assistant.model": "x"}},                  // secrets 只接受密钥类设置
		{"values": map[string]any{"deployment_id": "x"}},                     // 只读
		{"values": map[string]any{"ui.preferences.x": 1}},                    // 保留前缀
		{"values": map[string]any{"notify.channels": []any{}}},               // 通知渠道单独修改
		{"key": "site.name", "value": "x", "values": map[string]any{"a": 1}}, // 两种形式互斥
		{},
	}
	for _, b := range bad {
		_, err := e.invokeWith(t, mustSpec(t, e, "platform.settings.update"), e.admin, b)
		if err == nil {
			t.Fatalf("应拒绝: %v", b)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.setting WHERE value = '9'::jsonb AND key = 'assistant.max_fix_rounds'`); n != 0 {
		t.Fatal("校验失败的批次不应写入")
	}
}

func mustSpec(t *testing.T, e *testEnv, id string) contract.CapabilitySpec {
	t.Helper()
	sp, ok := e.svc.Spec(id)
	if !ok {
		t.Fatalf("能力 %s 不存在", id)
	}
	return sp
}

// platform.system.status 的 assistant 段：模块开关（配置文件）、是否已配置与今日 token 用量（第 14.2 节、第 12.11.2 节）。
func TestSystemStatusAssistant(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, func(d *Deps) {
		d.AssistantState = func(context.Context) (AssistantState, error) {
			return AssistantState{Enabled: true, Configured: true, TokensToday: 1234, MaxTokensPerDay: 100000}, nil
		}
	})
	st := e.mustInvoke(t, e.admin, "platform.system.status", nil)
	a, _ := st["assistant"].(map[string]any)
	if a["enabled"] != true || a["configured"] != true || a["tokensToday"] != float64(1234) || a["maxTokensPerDay"] != float64(100000) {
		t.Fatalf("assistant: %v", st["assistant"])
	}
	e2 := newTestEnv(t)
	a, _ = e2.mustInvoke(t, e2.admin, "platform.system.status", nil)["assistant"].(map[string]any)
	if a["enabled"] != false || a["configured"] != false {
		t.Fatalf("未注入时: %v", a)
	}
}
