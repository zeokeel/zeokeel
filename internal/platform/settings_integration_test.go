package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestSettingsGetUpdate(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(purpose, plain string) (string, error) { return "v1:dek_" + purpose + ":n:" + plain + "-enc", nil }
	})
	res := e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "site.name", "value": "某某集团业务平台"})
	if res["value"] != "某某集团业务平台" {
		t.Fatalf("update: %v", res)
	}
	got := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{"site.name", "deployment_id", "no.such"}})
	s := got["settings"].(map[string]any)
	if s["site.name"] != "某某集团业务平台" || s["deployment_id"] == nil {
		t.Fatalf("get: %v", got)
	}
	if _, ok := s["no.such"]; ok {
		t.Fatal("不存在的键不应返回")
	}
	all := e.mustInvoke(t, e.admin, "platform.settings.get", nil)["settings"].(map[string]any)
	if all["dsl.api_group"] == nil {
		t.Fatalf("全部设置: %v", all)
	}

	// 只读键
	for _, k := range []string{"deployment_id", "dsl.api_group", "pg.last_major_version"} {
		_, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": k, "value": "x"})
		wantCode(t, err, contract.CodeValidationFailed)
	}
	// 已知键的取值校验
	bad := []map[string]any{
		{"key": "ratelimit.read_rps", "value": -1},
		{"key": "quota.bulk_max", "value": 1.5},
		{"key": "audit.retention_days", "value": "365"},
		{"key": "security.password_policy", "value": map[string]any{"minLength": 6}},
		{"key": "mcp.client_policy", "value": map[string]any{"agent-x": map[string]any{"maxStage": "admin"}}},
		{"key": "mcp.client_policy", "value": []any{1}},
	}
	for _, b := range bad {
		_, err := e.invoke(t, e.admin, "platform.settings.update", b)
		wantCode(t, err, contract.CodeValidationFailed)
	}
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "mcp.client_policy",
		"value": map[string]any{"agent-x": map[string]any{"maxStage": "readonly", "apps": []string{"crm"}}}})
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "ratelimit.read_rps", "value": 50})

	// 密钥类设置：加密保存，读取与审计中为 ***
	res = e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "assistant.api_key", "value": "sk-test-123"})
	if res["value"] != "***" {
		t.Fatalf("密钥输出: %v", res)
	}
	var stored, audit string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT value #>> '{}' FROM platform.setting WHERE key = 'assistant.api_key'`).Scan(&stored); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT args::text FROM platform.audit WHERE capability_id = 'platform.settings.update' AND args->>'key' = 'assistant.api_key'`).Scan(&audit)
	})
	if !strings.HasPrefix(stored, "v1:dek_assistant:") || strings.Contains(audit, "sk-test-123") {
		t.Fatalf("stored=%s audit=%s", stored, audit)
	}
	if v := e.mustInvoke(t, e.admin, "platform.settings.get", map[string]any{"keys": []string{"assistant.api_key"}})["settings"].(map[string]any); v["assistant.api_key"] != "***" {
		t.Fatalf("读取密钥设置: %v", v)
	}
}

func TestSettingsSecretWithoutEncrypter(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": "assistant.api_key", "value": "sk"})
	wantCode(t, err, contract.CodeUnavailable)
}
