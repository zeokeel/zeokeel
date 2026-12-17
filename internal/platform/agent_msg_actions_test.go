package platform

import "testing"

func TestCleanAutoTitle(t *testing.T) {
	cases := map[string]string{
		"「服务器内存检查。」\n":            "服务器内存检查",
		"标题：上季度合同整理":              "上季度合同整理",
		"\n\n  \"Q3 销售汇总\"  \n多余": "Q3 销售汇总",
		"**客户回访清单！**":             "客户回访清单",
		"":                        "",
		"这是一个非常非常非常非常非常非常长的标题超过二十个字了吧": "这是一个非常非常非常非常非常非常长的标题",
	}
	for in, want := range cases {
		if got := cleanAutoTitle(in); got != want {
			t.Errorf("cleanAutoTitle(%q) = %q，want %q", in, got, want)
		}
	}
}

// B2（ADR-365）：推理模型可能把思考写进正文（<think>…</think>），清洗时去掉；只有思考没有正文时得到空串。
func TestCleanAutoTitleStripsThinking(t *testing.T) {
	cases := map[string]string{
		"<think>员工想看内存情况，标题可以是……</think>\n服务器内存检查": "服务器内存检查",
		"<think>还没想完":            "",
		"<think></think>上季度合同整理": "上季度合同整理",
	}
	for in, want := range cases {
		if got := cleanAutoTitle(in); got != want {
			t.Errorf("cleanAutoTitle(%q) = %q，want %q", in, got, want)
		}
	}
}

// B2（ADR-365）：标题调用要给推理模型留足输出预算，64 个 token 会被思考用光。
func TestAutoTitleBudget(t *testing.T) {
	if autoTitleMaxTokens < 512 {
		t.Fatalf("autoTitleMaxTokens = %d，至少 512", autoTitleMaxTokens)
	}
}

// B2（ADR-365）：带 light 用途的计量调用按 light 记用量，其余仍按任务来源。
func TestAgentCallBillingPurpose(t *testing.T) {
	task := &Task{}
	if p := agentCallBillingPurpose(task, &AgentModelRequest{Purpose: "light"}); p != "light" {
		t.Fatalf("light 用途应记 light: %q", p)
	}
	if p := agentCallBillingPurpose(task, &AgentModelRequest{Purpose: "personal"}); p != "personal" {
		t.Fatalf("personal 调用应按任务来源: %q", p)
	}
	if p := agentCallBillingPurpose(task, &AgentModelRequest{}); p != "personal" {
		t.Fatalf("无用途时按任务来源: %q", p)
	}
}
