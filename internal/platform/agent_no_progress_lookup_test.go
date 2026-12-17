package platform

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fix5 B3（ADR-371）：检索 / 探索类工具连续几轮都没有带来与问题相关的命中，也算没有新信息。

func TestAgentQuestionTerms(t *testing.T) {
	terms := agentQuestionTerms("公司年会抽奖规则是什么？")
	for _, want := range []string{"年会", "抽奖", "规则"} {
		if !slices.Contains(terms, want) {
			t.Errorf("应含关键词 %q: %v", want, terms)
		}
	}
	for _, bad := range []string{"公司", "什么", "是什"} {
		if slices.Contains(terms, bad) {
			t.Errorf("不应含泛化词 %q: %v", bad, terms)
		}
	}
	if terms := agentQuestionTerms("查一下 ERP 里 PO-2024 的状态"); !slices.Contains(terms, "erp") || !slices.Contains(terms, "po") {
		t.Errorf("英文词应小写保留: %v", terms)
	}
	if terms := agentQuestionTerms("继续"); len(terms) != 0 {
		t.Errorf("没有实义词时应为空: %v", terms)
	}
}

func lookupRound(i int, name, args, result string) []AgentMessage {
	id := fmt.Sprintf("l%d", i)
	return []AgentMessage{limitsAsst(limitsUse(id, name, args)), limitsUser(agentToolResultBlock(id, result, false))}
}

// 走查 B3 的原样复现：能力目录每次都返回非空列表、全局搜索 / 知识库 / 记忆 0 命中、列文件和应用列表与问题无关。
func TestAgentNoProgressLookupWander(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("公司年会抽奖规则是什么？"))}
	rounds := [][3]string{
		{"search_capabilities", `{"query":"年会"}`, `{"results":[{"tool":"crm_customer_query","title":"查询客户","description":"按条件查询公司客户与规则"}],"total":120}`},
		{"invoke_capability", `{"tool":"platform_search","input":{"query":"年会 抽奖"}}`, `{"results":[],"partial":false,"skipped":[]}`},
		{"kb_search", `{"query":"年会抽奖"}`, `{"results":[]}`},
		{"memory_search", `{"query":"年会"}`, `{"items":[]}`},
		{"list_files", `{}`, `{"files":[{"path":"outputs/周例会纪要.docx","bytes":3000}]}`},
		{"platform_app_list", `{}`, `{"items":[{"name":"客户关系管理"},{"name":"费用报销"}]}`},
	}
	for i, r := range rounds {
		msgs = append(msgs, lookupRound(i, r[0], r[1], r[2])...)
		st := agentNoProgress(msgs)
		if st.Lookup != i+1 {
			t.Fatalf("第 %d 轮后检索无命中轮数 = %d，想要 %d", i+1, st.Lookup, i+1)
		}
		if want := i+1 >= agentNoProgressLookupNudgeRounds; st.nudge() != want {
			t.Fatalf("第 %d 轮后 nudge = %v", i+1, st.nudge())
		}
		if want := i+1 >= agentNoProgressLookupStopRounds; st.stop() != want {
			t.Fatalf("第 %d 轮后 stop = %v", i+1, st.stop())
		}
	}
	if agentNoProgressLookupNudgeRounds > 3 || agentNoProgressLookupStopRounds > 6 {
		t.Fatalf("检索类空转应在 3 轮提示、6 轮收尾: %d/%d", agentNoProgressLookupNudgeRounds, agentNoProgressLookupStopRounds)
	}
}

// 检索命中了问题里的关键内容：算有进展。
func TestAgentNoProgressLookupHit(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("出差回来多久内要交报销单？逾期太久会怎样？"))}
	msgs = append(msgs, lookupRound(0, "search_capabilities", `{"query":"报销"}`, `{"results":[{"tool":"x","title":"提交报销单"}]}`)...)
	msgs = append(msgs, lookupRound(1, "kb_search", `{"query":"报销 时限"}`,
		`{"results":[{"kb":"财务制度","path":"报销时限与提交材料","snippet":"出差结束后 15 个工作日内提交报销单，逾期超过 30 天不予受理"}]}`)...)
	if st := agentNoProgress(msgs); st.Lookup != 0 || st.Rounds != 0 {
		t.Fatalf("命中相关内容应清零: %+v", st)
	}
}

// 只命中问题里一个泛化的词（例如"规则"）不算相关命中。
func TestAgentNoProgressLookupSingleGenericWord(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("公司年会抽奖规则是什么？"))}
	msgs = append(msgs, lookupRound(0, "kb_search", `{"query":"抽奖规则"}`, `{"results":[{"kb":"财务制度","path":"差旅报销规则"}]}`)...)
	if st := agentNoProgress(msgs); st.Lookup != 1 {
		t.Fatalf("只命中泛化词不应算相关: %+v", st)
	}
	// 关键词很少时，命中一个就算
	short := []AgentMessage{limitsUser(limitsText("张三电话"))}
	short = append(short, lookupRound(0, "invoke_capability", `{"tool":"platform_search","input":{"query":"张三"}}`,
		`{"results":[{"app":"crm","title":"张三","snippet":"【张三】 138..."}]}`)...)
	if st := agentNoProgress(short); st.Lookup != 0 {
		t.Fatalf("关键词少时命中一个就算相关: %+v", st)
	}
}

// 正常多步任务不受影响：命令、读文件、业务写操作有结果就清零；命令连续出错只按原有"无进展"计数（8 轮收尾），不按检索计。
func TestAgentNoProgressLookupKeepsNormalTasks(t *testing.T) {
	msgs := []AgentMessage{limitsUser(limitsText("统计 1 到 100 万的孪生质数并写成报告"))}
	msgs = append(msgs, lookupRound(0, "search_capabilities", `{"query":"质数"}`, `{"results":[{"tool":"x","title":"查询客户"}]}`)...)
	msgs = append(msgs, lookupRound(1, "list_files", `{}`, `{"files":[{"path":"a.txt"}]}`)...)
	msgs = append(msgs, lookupRound(2, "bash", `{"command":"python3 count.py"}`, `{"exitCode":0,"stdout":"8169"}`)...)
	if st := agentNoProgress(msgs); st.Lookup != 0 || st.Rounds != 0 {
		t.Fatalf("命令有输出应清零: %+v", st)
	}
	// 目录模式下：查找操作 → 看参数 → 执行
	msgs = append(msgs, lookupRound(3, "search_capabilities", `{"query":"客户 新建"}`, `{"results":[{"tool":"crm_customer_create","title":"新建客户"}]}`)...)
	msgs = append(msgs, lookupRound(4, "describe_capability", `{"tool":"crm_customer_create"}`, `{"tool":"crm_customer_create","input":{}}`)...)
	if st := agentNoProgress(msgs); st.Lookup != 2 || st.nudge() {
		t.Fatalf("查找两次操作不应提示: %+v", st)
	}
	msgs = append(msgs, lookupRound(5, "invoke_capability", `{"tool":"crm_customer_create","input":{"name":"甲"}}`, `{"id":"r1","ok":true}`)...)
	if st := agentNoProgress(msgs); st.Lookup != 0 || st.Rounds != 0 {
		t.Fatalf("业务操作成功应清零: %+v", st)
	}
	// 调试脚本：命令连续出错，检索计数不涨，不会在 6 轮就收尾
	for i := range 7 {
		msgs = append(msgs, []AgentMessage{
			limitsAsst(limitsUse(fmt.Sprintf("e%d", i), "bash", fmt.Sprintf(`{"command":"python3 r.py --v %d"}`, i))),
			limitsUser(agentToolResultBlock(fmt.Sprintf("e%d", i), fmt.Sprintf(`{"exitCode":1,"stderr":"第 %d 行出错"}`, i), true)),
		}...)
	}
	if st := agentNoProgress(msgs); st.Lookup != 0 || st.stop() {
		t.Fatalf("命令出错 7 轮不应按检索收尾: %+v", st)
	}
}

// 系统提示：找资料时各来源查一次仍无相关内容就停；目录模式下说明能力目录不是资料来源（ADR-371）。
func TestAgentSystemPromptLookupOnce(t *testing.T) {
	sys := buildAgentSystemPrompt(&Task{Goal: "公司年会抽奖规则是什么"}, &agentSkillRuntime{}, false, true)
	for _, want := range []string{"各查一次", "停止查找并说明", "能力目录（search_capabilities）只列出可用的操作"} {
		if !strings.Contains(sys, want) {
			t.Errorf("系统提示缺少 %q", want)
		}
	}
	if sys := buildAgentSystemPrompt(&Task{Goal: "x"}, &agentSkillRuntime{}, false, false); strings.Contains(sys, "search_capabilities") {
		t.Errorf("非目录模式不应提到 search_capabilities")
	}
}
