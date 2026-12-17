package schema

import "testing"

// 记录校验器使用平台的 time 格式 HH:MM:SS（第 5.5.2 节）。
func TestValidatorTimeFormat(t *testing.T) {
	sch, err := compileValidator("t", []byte(`{"type":"object","properties":{"at":{"type":"string","format":"time"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(map[string]any{"at": "09:30:00"}); err != nil {
		t.Fatalf("09:30:00 应合法: %v", err)
	}
	if err := sch.Validate(map[string]any{"at": "09:30:00Z"}); err == nil {
		t.Fatal("09:30:00Z 应被拒绝")
	}
}
