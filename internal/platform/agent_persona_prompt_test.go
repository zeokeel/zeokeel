package platform

import (
	"strings"
	"testing"
	"time"
)

// 系统提示人设段（第 21.14.1 节，ADR-256）：组织守则 > 助理身份 > 员工守则。记忆改为【记忆】索引小节（ADR-343，见 agent_memory_index_test.go）。
func TestBuildAgentPersonaPrompt(t *testing.T) {
	p := agentPersona{
		Name: "小舟", Guidelines: "金额用万元", GuidelinesSet: true, MemoryEnabled: true,
		OrgGuidelines: "不得对外发送客户数据", DefaultName: "小舟", DefaultGuidelines: "默认模板",
	}
	sys := buildAgentPersonaPrompt(p, agentPromptVars{})
	idx := func(s string) int {
		i := strings.Index(sys, s)
		if i < 0 {
			t.Fatalf("系统提示缺少 %q：\n%s", s, sys)
		}
		return i
	}
	org, id, guide := idx("不得对外发送客户数据"), idx("你的名字是「小舟」"), idx("金额用万元")
	if !(org < id && id < guide) {
		t.Fatalf("段顺序错误：org=%d id=%d guide=%d", org, id, guide)
	}
	idx("以组织守则为准")
	idx("不能放宽")
	if strings.Contains(sys, "默认模板") {
		t.Fatalf("员工写过守则时不应使用默认模板")
	}

	// 员工没写过守则：使用组织默认守则模板；没有名字：用默认名字。
	sys = buildAgentPersonaPrompt(agentPersona{DefaultName: "小舟", DefaultGuidelines: "回答先给结论", MemoryEnabled: true}, agentPromptVars{})
	if !strings.Contains(sys, "回答先给结论") || !strings.Contains(sys, "「小舟」") || strings.Contains(sys, "【组织守则") {
		t.Fatalf("默认模板/无组织守则: %s", sys)
	}
	if got := (agentPersona{Name: " ", DefaultName: ""}).EffectiveName(); got != AgentDefaultName {
		t.Fatalf("内置默认名字 = %q", got)
	}
}

// ADR-502：人设段末尾自动附【当前信息】；守则原样使用（不做变量替换）。
func TestBuildAgentPersonaPromptCurrentInfo(t *testing.T) {
	vars := agentPromptVars{UserName: "张三", Department: "华东销售部",
		Now: time.Date(2026, 12, 22, 1, 30, 0, 0, time.UTC), Loc: time.FixedZone("CST", 8*3600)}
	sys := buildAgentPersonaPrompt(agentPersona{Name: "小舟", Guidelines: "称呼我老王", GuidelinesSet: true}, vars)
	if !strings.Contains(sys, "称呼我老王") || !strings.Contains(sys, "【当前信息】今天是 2026-12-22 星期二 09:30") ||
		!strings.Contains(sys, "员工：张三（华东销售部）") {
		t.Fatalf("人设段：%s", sys)
	}
	if strings.Index(sys, "称呼我老王") > strings.Index(sys, "【当前信息】") {
		t.Fatal("【当前信息】在人设段末尾")
	}
}
