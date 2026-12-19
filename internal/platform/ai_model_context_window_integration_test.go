package platform

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 每个模型单独设置上下文长度（ADR-465，迁移 0063）：默认模型为 assistant.context_window，其他模型为 ai_model.context_window；
// 未设置 = null（平台按 128000）；设为默认时随模型移动。
func TestAIModelContextWindow(t *testing.T) {
	e := newAIModelEnv(t)
	e.seedDefaultModel(t, "qwen-max")
	byKey := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, m := range modelsOf(e.mustInvoke(t, e.admin, "platform.ai_model.list", map[string]any{})) {
			out[m["key"].(string)] = m
		}
		return out
	}
	if d := byKey()["default"]; d["contextWindow"] != nil {
		t.Fatalf("默认模型未设置时为 null: %v", d)
	}
	saved := e.mustInvoke(t, e.admin, "platform.ai_model.save", map[string]any{"title": "小窗口", "provider": "openai_compatible",
		"baseUrl": "http://small.intra/v1", "model": "small-8k", "apiKey": "sk-s", "contextWindow": 8000})
	key := saved["key"].(string)
	if saved["contextWindow"] != float64(8000) && saved["contextWindow"] != 8000 {
		t.Fatalf("保存后应回显 8000: %v", saved)
	}
	if m := byKey()[key]; m["contextWindow"] != float64(8000) {
		t.Fatalf("列表应为 8000: %v", m)
	}
	if _, err := e.invoke(t, e.admin, "platform.ai_model.save", map[string]any{"key": key, "title": "小窗口", "provider": "openai_compatible",
		"baseUrl": "http://small.intra/v1", "model": "small-8k", "contextWindow": 100}); err == nil {
		t.Fatal("小于 8000 应拒绝")
	}
	// 设为默认：8000 写入 assistant.context_window；原默认模型（未设置）保存为 NULL
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": key})
	ms := byKey()
	if ms[key]["contextWindow"] != float64(8000) || ms["default"]["contextWindow"] != nil {
		t.Fatalf("交换后: new=%v old=%v", ms[key], ms["default"])
	}
	if n := e.count(t, `SELECT count(*) FROM platform.setting WHERE key = 'assistant.context_window' AND value = '8000'::jsonb`); n != 1 {
		t.Fatal("新默认模型的上下文长度应写入 assistant.context_window")
	}
	// 再换回：设置被删除（未设置随模型移动），8000 回到行上
	e.mustInvoke(t, e.admin, "platform.ai_model.set_default", map[string]any{"key": "default"})
	if n := e.count(t, `SELECT count(*) FROM platform.setting WHERE key = 'assistant.context_window'`); n != 0 {
		t.Fatal("换回未设置的模型后应删除 assistant.context_window")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.ai_model WHERE key = $1 AND context_window = 8000`, key); n != 1 {
		t.Fatal("8000 应随模型回到 ai_model 行")
	}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.setting (key, value, updated_by, updated_at) VALUES ('assistant.context_window', '32000'::jsonb, NULL, now())`)
		return err
	})
	if d := byKey()["default"]; d["contextWindow"] != float64(32000) {
		t.Fatalf("默认模型读 assistant.context_window: %v", d)
	}
}
