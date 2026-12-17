package platform

import (
	"encoding/json"
	"testing"
)

// 第 10.6.3 节：确认结果保留标识性字段，包括输出顶层以 Id 结尾的字符串字段（如 dsl.publish 的 migrationId）。
func TestIdentProjectionKeepsIDFields(t *testing.T) {
	got := identProjection(map[string]any{"migrationId": "m-1", "status": "applied", "risk": "low", "planText": "长文本",
		"clientId": "c-1", "ownerId": 3, "name": "张三", "nested": map[string]any{"rowId": "x"}})
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"migrationId": "m-1", "status": "applied", "clientId": "c-1"}
	if len(m) != len(want) {
		t.Fatalf("got %v want %v", m, want)
	}
	for k, v := range want {
		if m[k] != v {
			t.Fatalf("got %v want %v", m, want)
		}
	}
}

// ADR-076：停用用户经确认执行后，确认结果仍带 handoverSuggested（界面据此询问是否发起离职交接）。
func TestIdentProjectionKeepsHandoverSuggested(t *testing.T) {
	got := identProjection(map[string]any{"id": "u-1", "status": "disabled", "handoverSuggested": true})
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	if m["handoverSuggested"] != true || m["status"] != "disabled" {
		t.Fatalf("got %v", m)
	}
}
