package platform

import (
	"strings"
	"testing"
)

// 个人助理的回答面向员工：系统提示必须要求用业务名称（应用、对象、字段、选项的显示名）称呼数据，
// 不得出现应用内部标识（对象键如 asset、选项值如 active、记录 ID 等）（第 21.3.10 节、ADR-224）。
func TestBuildAgentSystemPromptRequiresBusinessNames(t *testing.T) {
	got := buildAgentSystemPrompt(&Task{Goal: "帮我汇总本周商机"}, &agentSkillRuntime{}, false, true)
	for _, want := range []string{
		"显示名",
		"选项值",
		"不要出现内部标识",
		"记录 ID",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("系统提示缺少业务名称要求 %q：\n%s", want, got)
		}
	}
}
