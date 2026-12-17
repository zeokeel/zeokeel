package platform

import (
	"fmt"
	"strings"
	"testing"
)

// 查不到就尽快收敛（ADR-365）：空结果判定。
func TestAgentToolResultEmpty(t *testing.T) {
	empty := []string{
		`{"items":[]}`,
		`{"items":[],"total":0}`,
		`{"results":[],"query":"差旅"}`,
		`[]`, `{}`, `null`, ``,
		`{"exitCode":1,"stdout":"","stderr":""}`,
		`没有找到相关内容`,
		`{"message":"没有找到匹配的应用"}`,
	}
	for _, s := range empty {
		if !agentToolResultEmpty(s) {
			t.Errorf("应判为空结果: %q", s)
		}
	}
	notEmpty := []string{
		`{"items":[{"id":1}]}`,
		`{"items":[],"pages":[{"path":"a"}]}`,
		`{"items":[],"total":3}`,
		`{"ok":true,"id":"x"}`,
		`{"exitCode":0,"stdout":"","stderr":""}`,
		`{"exitCode":1,"stdout":"","stderr":"permission denied"}`,
		`{"exitCode":0,"stdout":"共 25 个"}`,
		`{"content":"上海每晚 600 元"}`,
		`查询结果：共 3 条`,
	}
	for _, s := range notEmpty {
		if agentToolResultEmpty(s) {
			t.Errorf("不应判为空结果: %q", s)
		}
	}
}

// 连续多少轮没有新信息：结果全为空 / 出错 / 与之前同一调用的结果相同；有新信息、助理文字回复、员工文字都会重新计数。
func TestAgentNoProgressRounds(t *testing.T) {
	round := func(i int, name, args, result string, isErr bool) []AgentMessage {
		id := fmt.Sprintf("c%d", i)
		return []AgentMessage{limitsAsst(limitsUse(id, name, args)), limitsUser(agentToolResultBlock(id, result, isErr))}
	}
	msgs := []AgentMessage{limitsUser(limitsText("上海出差住宿每晚最多报多少"))}
	msgs = append(msgs, round(0, "search_capabilities", `{"query":"差旅"}`, `{"items":[]}`, false)...)
	msgs = append(msgs, round(1, "platform_memory_search", `{"query":"住宿"}`, `{"items":[]}`, false)...)
	msgs = append(msgs, round(2, "bash", `{"command":"grep -r 住宿 ."}`, `{"exitCode":1,"stdout":""}`, false)...)
	msgs = append(msgs, round(3, "invoke_capability", `{"id":"x"}`, `{"error":{"message":"没有权限"}}`, true)...)
	if n := agentNoProgressRounds(msgs); n != 4 {
		t.Fatalf("4 轮空结果 / 出错: %d", n)
	}
	// 隔开的同一调用重复得到同样结果算没有新信息（见 TestAgentNoProgressLeavesExactRepeatsToLoopGuard）
	// 业务查询（非检索 / 探索类工具，ADR-371）第一次拿到非空结果算有进展；平台列表类查询见 TestAgentNoProgressLookupWander
	msgs = append(msgs, round(4, "crm_customer_query", `{}`, `{"items":[{"name":"客户关系管理"}]}`, false)...)
	if n := agentNoProgressRounds(msgs); n != 0 {
		t.Fatalf("第一次拿到非空结果算有进展: %d", n)
	}
	msgs = append(msgs, round(5, "crm_customer_query", `{}`, `{"items":[{"name":"客户关系管理"}]}`, false)...)
	if n := agentNoProgressRounds(msgs); n != 0 {
		t.Fatalf("紧挨着的相同调用交给循环保护，这里不计: %d", n)
	}
	// 员工补充文字后重新计数
	msgs = append(msgs, limitsAsst(limitsText("我没有找到，需要你提供制度名称")), limitsUser(limitsText("叫《差旅管理办法》")))
	if n := agentNoProgressRounds(msgs); n != 0 {
		t.Fatalf("员工补充信息后应重新计数: %d", n)
	}
	// 一轮里只要有一个结果带来新信息就算有进展
	id1, id2 := "m1", "m2"
	msgs = append(msgs, limitsAsst(limitsUse(id1, "kb_search", `{"query":"住宿"}`), limitsUse(id2, "platform_memory_search", `{"query":"住宿"}`)),
		limitsUser(agentToolResultBlock(id1, `{"results":[{"path":"差旅/住宿标准"}]}`, false), agentToolResultBlock(id2, `{"items":[]}`, false)))
	if n := agentNoProgressRounds(msgs); n != 0 {
		t.Fatalf("有新信息的一轮应清零: %d", n)
	}
}

// 紧挨着的完全相同调用（同工具同参数）交给循环保护（管理员可设重复次数，默认 20），这里不计也不清零，
// 避免 8 轮就先于循环保护停下；隔开的重复（A、B、A）仍算没有新信息。
func TestAgentNoProgressLeavesExactRepeatsToLoopGuard(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("找客户"))}
	for i := range 20 {
		id := fmt.Sprintf("c%d", i)
		msgs = append(msgs, limitsAsst(limitsUse(id, "crm_customer_query", `{}`)), limitsUser(agentToolResultBlock(id, `{"ok":true}`, false)))
	}
	if n := agentNoProgressRounds(msgs); n != 0 {
		t.Fatalf("紧挨着的相同调用应留给循环保护: %d", n)
	}
	alt := []AgentMessage{limitsUser(limitsText("找客户"))}
	for i := range 6 {
		id := fmt.Sprintf("a%d", i)
		args := []string{`{"q":"甲"}`, `{"q":"乙"}`}[i%2]
		alt = append(alt, limitsAsst(limitsUse(id, "crm_customer_query", args)), limitsUser(agentToolResultBlock(id, `{"items":[{"n":1}]}`, false)))
	}
	if n := agentNoProgressRounds(alt); n != 4 {
		t.Fatalf("隔开的重复（同结果）算没有新信息: %d", n)
	}
}

// 系统提示要求查不到时尽快说明（ADR-365）。
func TestAgentSystemPromptGiveUpEarly(t *testing.T) {
	sys := buildAgentSystemPrompt(&Task{Goal: "上海出差住宿每晚最多报多少"}, &agentSkillRuntime{}, false, true)
	if !strings.Contains(sys, "查不到") || !strings.Contains(sys, "不要反复") {
		t.Fatalf("系统提示应要求查不到时尽快说明: %s", sys)
	}
	if !strings.Contains(agentBudgetStopMessage(agentStopNoProgress), "没有找到") {
		t.Fatalf("没有进展的停止说明: %q", agentBudgetStopMessage(agentStopNoProgress))
	}
}
