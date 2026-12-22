package platform

import (
	"strings"
	"testing"
	"time"
)

// 自动注入的【当前信息】（ADR-502）：今天日期、星期、任务开始的时间、时区与员工姓名、部门，员工不用在守则里写。
// 时间取任务开始时（同一任务内不变，不破坏模型的提示缓存；每条新消息是新任务，时间随之更新）。
func TestAgentCurrentInfo(t *testing.T) {
	v := agentPromptVars{UserName: "张三", Department: "华东销售部",
		Now: time.Date(2026, 12, 22, 1, 30, 0, 0, time.UTC), Loc: time.FixedZone("CST", 8*3600)}
	got := agentCurrentInfo(v)
	for _, want := range []string{"【当前信息】", "2026-12-22 星期二 09:30", "UTC+08:00", "员工：张三（华东销售部）"} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺少 %q：%s", want, got)
		}
	}
	v.Department = ""
	if got := agentCurrentInfo(v); !strings.Contains(got, "员工：张三。") {
		t.Fatalf("无部门：%s", got)
	}
	if agentCurrentInfo(agentPromptVars{}) != "" {
		t.Fatal("没有时间时不注入")
	}
}
