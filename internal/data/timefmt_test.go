package data

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 平台的 time 格式为 HH:MM:SS（第 5.5.2 节），流转 input 与导入行校验使用 jsonfmt 的编译器。
func TestTransitionInputTimeFormat(t *testing.T) {
	svc := New(Deps{})
	tr := &model.Transition{ID: "trn_time", Name: "book",
		Input: json.RawMessage(`{"type":"object","properties":{"at":{"type":"string","format":"time"}}}`)}
	if err := svc.validateInput(tr, map[string]any{"at": "09:30:00"}); err != nil {
		t.Fatalf("09:30:00 应通过: %v", err)
	}
	for _, bad := range []string{"09:30:00Z", "09:30:00+08:00", "9:30", "09:30:00.5"} {
		if err := svc.validateInput(tr, map[string]any{"at": bad}); codeOf(err) != contract.CodeValidationFailed {
			t.Errorf("%s 应被拒绝: %v", bad, err)
		}
	}
}
