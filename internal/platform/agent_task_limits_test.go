package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func limitsAsst(blocks ...AgentContentBlock) AgentMessage {
	return AgentMessage{Role: AgentRoleAssistant, Content: blocks}
}

func limitsUser(blocks ...AgentContentBlock) AgentMessage {
	return AgentMessage{Role: AgentRoleUser, Content: blocks}
}

func limitsUse(id, name, args string) AgentContentBlock {
	return AgentContentBlock{Type: AgentBlockToolUse, ID: id, Name: name, Input: json.RawMessage(args)}
}

func limitsText(s string) AgentContentBlock { return AgentContentBlock{Type: AgentBlockText, Text: s} }

// 循环检测（ADR-308）：同一工具相同参数连续重复 / 同一错误连续重复。
func TestAgentDetectLoop(t *testing.T) {
	build := func(n int, args func(i int) string, errText func(i int) (string, bool)) []AgentMessage {
		msgs := []AgentMessage{limitsUser(limitsText("分析文件"))}
		for i := range n {
			id := "c" + string(rune('a'+i%26)) + string(rune('a'+i/26))
			msgs = append(msgs, limitsAsst(limitsUse(id, "bash", args(i))))
			txt, isErr := errText(i)
			msgs = append(msgs, limitsUser(agentToolResultBlock(id, txt, isErr)))
		}
		return msgs
	}
	same := func(int) string { return `{"command":"cat a.txt"}` }
	ok := func(i int) (string, bool) { return "输出" + string(rune('0'+i%10)), false }
	if k, _ := agentDetectLoop(build(19, same, ok), 20, 5); k != "" {
		t.Fatalf("19 次相同调用不应判定循环: %s", k)
	}
	k, detail := agentDetectLoop(build(20, same, ok), 20, 5)
	if k != agentStopLoop || !strings.Contains(detail, "bash") {
		t.Fatalf("20 次相同调用应判定循环: %s %s", k, detail)
	}
	// 参数键顺序不同也算相同参数。
	swap := func(i int) string {
		if i%2 == 0 {
			return `{"a":1,"b":2}`
		}
		return `{"b":2,"a":1}`
	}
	if k, _ := agentDetectLoop(build(3, swap, ok), 3, 5); k != agentStopLoop {
		t.Fatalf("参数键顺序不同应视为相同: %s", k)
	}
	// 参数不同（分段读文件）不算循环。
	diff := func(i int) string {
		return `{"command":"sed -n ` + string(rune('0'+i%10)) + string(rune('a'+i/10)) + `p f"}`
	}
	if k, _ := agentDetectLoop(build(30, diff, ok), 20, 5); k != "" {
		t.Fatalf("不同参数不应判定循环: %s", k)
	}
	// 中间夹一条纯文字助理回复即打断连续（收尾回复之后点继续不会立刻再次判定）。
	msgs := build(20, same, ok)
	msgs = append(msgs[:21:21], append([]AgentMessage{limitsAsst(limitsText("小结")), limitsUser(limitsText("继续"))}, msgs[21:]...)...)
	if k, _ := agentDetectLoop(msgs, 20, 5); k != "" {
		t.Fatalf("文字回复之后应重新计数: %s", k)
	}
	// 同一错误连续 5 次（参数不同）。
	errSame := func(int) (string, bool) { return `{"error":{"message":"文件不存在"}}`, true }
	if k, _ := agentDetectLoop(build(4, diff, errSame), 20, 5); k != "" {
		t.Fatalf("4 次同一错误不应判定: %s", k)
	}
	if k, _ := agentDetectLoop(build(5, diff, errSame), 20, 5); k != agentStopErrorLoop {
		t.Fatalf("5 次同一错误应判定 error_loop: %s", k)
	}
	// 错误内容不同不算。
	errDiff := func(i int) (string, bool) { return "错误" + string(rune('0'+i)), true }
	if k, _ := agentDetectLoop(build(6, diff, errDiff), 20, 5); k != "" {
		t.Fatalf("不同错误不应判定: %s", k)
	}
}

// 旧个人助理默认预算按 "未设置" 处理（ADR-310）。
func TestAgentLegacyPersonalBudget(t *testing.T) {
	b := parseAgentBudget(json.RawMessage(`{"maxModelCalls":12,"maxTokens":120000,"maxWrites":10}`))
	b = dropLegacyAgentBudget(b)
	if b.MaxModelCalls != nil || b.MaxTokens != nil || b.MaxWrites != nil {
		t.Fatalf("旧默认预算应视为未设置: %+v", b)
	}
	b = dropLegacyAgentBudget(parseAgentBudget(json.RawMessage(`{"maxModelCalls":12,"maxTokens":120000,"maxWrites":3}`)))
	if b.MaxModelCalls == nil || *b.MaxModelCalls != 12 || b.MaxWrites == nil {
		t.Fatalf("其他显式预算应保留: %+v", b)
	}
}

// 预算追加：显式上限按 (grants+1) 倍。
func TestAgentBudgetScaled(t *testing.T) {
	calls, tokens, writes := 4, int64(100), 2
	b := agentBudgetSpec{MaxModelCalls: &calls, MaxTokens: &tokens, MaxWrites: &writes}
	s := b.scaled(2)
	if *s.MaxModelCalls != 12 || *s.MaxTokens != 300 || *s.MaxWrites != 6 {
		t.Fatalf("scaled = %d/%d/%d", *s.MaxModelCalls, *s.MaxTokens, *s.MaxWrites)
	}
	if *b.MaxModelCalls != 4 {
		t.Fatal("scaled 不应修改原值")
	}
	if (agentBudgetSpec{}).scaled(3).MaxModelCalls != nil {
		t.Fatal("未设置保持未设置")
	}
}

// 任务上限设置的取值校验（ADR-310）。
func TestValidateAgentTaskLimitSetting(t *testing.T) {
	cases := []struct {
		key string
		v   any
		ok  bool
	}{
		{SettingAgentTaskMaxActiveMinutes, float64(120), true},
		{SettingAgentTaskMaxActiveMinutes, float64(4), false},
		{SettingAgentTaskMaxActiveMinutes, float64(1441), false},
		{SettingAgentTaskLoopRepeat, float64(20), true},
		{SettingAgentTaskLoopRepeat, float64(2), false},
		{SettingAgentTaskErrorRepeat, float64(5), true},
		{SettingAgentTaskErrorRepeat, float64(1), false},
		{SettingAssistantContextWindow, float64(128000), true},
		{SettingAssistantContextWindow, float64(1000), false},
		{SettingAgentTaskMaxCost, float64(0), true},
		{SettingAgentTaskMaxCost, float64(2.5), true},
		{SettingAgentTaskMaxCost, float64(-1), false},
		{SettingAgentTaskMaxCost, "5", false},
	}
	for _, c := range cases {
		handled, msg := validateAgentTaskLimitSetting(c.key, c.v)
		if !handled {
			t.Fatalf("%s 应由任务上限校验处理", c.key)
		}
		if (msg == "") != c.ok {
			t.Fatalf("%s=%v ok=%v msg=%q", c.key, c.v, c.ok, msg)
		}
	}
	if handled, _ := validateAgentTaskLimitSetting("assistant.model", "x"); handled {
		t.Fatal("其他键不应处理")
	}
	if err := validateSetting(SettingAgentTaskLoopRepeat, json.RawMessage(`1`)); err == nil {
		t.Fatal("settings 校验应接入任务上限设置")
	}
}

// 预算即将用尽的判定（ADR-308）。
func TestAgentBudgetNearLimit(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	calls := 5
	b := agentBudgetSpec{MaxModelCalls: &calls}
	if agentBudgetNear(b, agentUsedCounters{ModelCalls: 3}, now, time.Hour, 0, 0) {
		t.Fatal("还剩 2 次不算将尽")
	}
	if !agentBudgetNear(b, agentUsedCounters{ModelCalls: 4}, now, time.Hour, 0, 0) {
		t.Fatal("只剩本次应将尽")
	}
	tok := int64(1000)
	if !agentBudgetNear(agentBudgetSpec{MaxTokens: &tok}, agentUsedCounters{InputTokens: 800, OutputTokens: 100}, now, time.Hour, 0, 0) {
		t.Fatal("token 余量 < 15% 应将尽")
	}
	dl := now.Add(5 * time.Minute)
	if !agentBudgetNear(agentBudgetSpec{DeadlineAt: &dl}, agentUsedCounters{}, now, 2*time.Hour, 0, 0) {
		t.Fatal("墙钟余量 < 10% 应将尽")
	}
	if !agentBudgetNear(agentBudgetSpec{}, agentUsedCounters{}, now, time.Hour, 900, 1000) {
		t.Fatal("花费余量 < 15% 应将尽")
	}
	if agentBudgetNear(agentBudgetSpec{}, agentUsedCounters{}, now, time.Hour, 100, 1000) {
		t.Fatal("花费充足不应将尽")
	}
}

// 员工可见文案业务化：不出现 token、调用次数等术语（ADR-308）。
func TestAgentBudgetStopMessages(t *testing.T) {
	for _, k := range []string{agentStopModelCalls, agentStopTokens, agentStopWrites, agentStopCost, agentStopDeadline, agentStopLoop, agentStopErrorLoop, agentStopBalance} {
		msg := agentBudgetStopMessage(k)
		if msg == "" || strings.Contains(strings.ToLower(msg), "token") || strings.Contains(msg, "调用次数") {
			t.Fatalf("%s 文案不业务化: %q", k, msg)
		}
	}
	if !strings.Contains(agentBudgetStopMessage(agentStopBalance), "管理员") {
		t.Fatal("余额不足文案应提示联系管理员")
	}
	if !strings.Contains(agentBudgetStopMessage(agentStopModelCalls), "上面是目前的进展") {
		t.Fatal("上限文案应说明上面是目前进展")
	}
}
