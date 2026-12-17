package platform

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 工具名映射与工具集瘦身（第 20.4.2 节、ADR-195）：
//   - 发给模型的工具名只含 [A-Za-z0-9_-]、长度 ≤ 64（Anthropic / OpenAI 的约束），点换下划线（与 assistant.ToolName 同规则）；
//   - 同一请求内名称唯一，且能从模型返回的工具名还原出能力 ID（往返）；
//   - 可调能力超过直接下发上限时改为「核心工具 + 目录工具（搜索/描述/调用）」，不再因能力数量失败。

var agentModelToolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func TestAgentToolNamesRoundTrip(t *testing.T) {
	long := "crm." + strings.Repeat("very_long_object_name", 4) + ".query"
	long2 := "crm." + strings.Repeat("very_long_object_name", 4) + ".update"
	ids := []string{
		"platform.agent.task.get",
		"crm.customer.query",
		"crm.customer.update",
		"a.b_c", "a_b.c", // 点换下划线后冲突
		long, long2, // 截断后前缀相同
		"hr.员工.query", // 非 ASCII
		"ext.github-tools.search",
		"load.skill", // 下划线化后与元工具同名
	}
	names := newAgentToolNames(ids)
	seen := map[string]string{}
	for _, id := range ids {
		n := names.name(id)
		if !agentModelToolNamePattern.MatchString(n) {
			t.Fatalf("工具名 %q（能力 %s）不满足提供方约束", n, id)
		}
		if isAgentMetaTool(n) {
			t.Fatalf("能力 %s 的工具名 %q 与元工具冲突", id, n)
		}
		if prev, dup := seen[n]; dup {
			t.Fatalf("工具名 %q 同时映射 %s 与 %s", n, prev, id)
		}
		seen[n] = id
		back, ok := names.capID(n)
		if !ok || back != id {
			t.Fatalf("往返失败：%s → %q → %q(%v)", id, n, back, ok)
		}
	}
	if got := names.name("platform.agent.task.get"); got != "platform_agent_task_get" {
		t.Fatalf("无冲突时应按点转下划线：%q", got)
	}
	// 兼容：模型（或旧检查点）直接返回能力 ID 时仍可识别。
	if back, ok := names.capID("crm.customer.query"); !ok || back != "crm.customer.query" {
		t.Fatalf("应接受原始能力 ID：%q %v", back, ok)
	}
	if _, ok := names.capID("crm_unknown_query"); ok {
		t.Fatal("未知工具名不应解析成功")
	}
	// 名称与集合内其它成员无关时应稳定（同一能力跨回合同名）。
	again := newAgentToolNames([]string{"crm.customer.query", "platform.agent.task.get"})
	if again.name("crm.customer.query") != names.name("crm.customer.query") {
		t.Fatal("同一能力在不同集合中的工具名应稳定")
	}
}

func agentManyInfos(n int) []AgentToolInfo {
	out := make([]AgentToolInfo, 0, n)
	for i := 0; i < n; i++ {
		kind := contract.KindQuery
		if i%2 == 1 {
			kind = contract.KindMutation
		}
		out = append(out, AgentToolInfo{ID: fmt.Sprintf("app%d.obj%d.query", i/10, i), Title: fmt.Sprintf("能力 %d", i), Kind: kind,
			Input: json.RawMessage(`{"type":"object"}`)})
	}
	return out
}

func TestBuildAgentToolDefsDirectAndCatalog(t *testing.T) {
	t.Run("能力较少：直接下发，工具名合法", func(t *testing.T) {
		infos := agentManyInfos(5)
		ids := make([]string, 0, len(infos))
		for _, in := range infos {
			ids = append(ids, in.ID)
		}
		ix := buildAgentToolDefs(AgentToolset{Caps: ids}, infos, nil, false)
		capTools := 0
		for _, d := range ix.Defs {
			if !agentModelToolNamePattern.MatchString(d.Name) {
				t.Fatalf("工具名不合法：%q", d.Name)
			}
			if d.CapabilityID != "" {
				capTools++
			}
			if d.Name == AgentToolInvokeCap {
				t.Fatal("能力较少时不应下发目录工具")
			}
		}
		if capTools != 5 || len(ix.Known) != 5 || ix.Catalog {
			t.Fatalf("capTools=%d known=%d catalog=%v", capTools, len(ix.Known), ix.Catalog)
		}
	})
	t.Run("能力很多：核心工具 + 目录工具，超 1000 也不失败", func(t *testing.T) {
		infos := agentManyInfos(1500)
		ids := make([]string, 0, len(infos))
		for _, in := range infos {
			ids = append(ids, in.ID)
		}
		core := []string{ids[7], ids[1400]}
		ix := buildAgentToolDefs(AgentToolset{Caps: ids, LoadedCaps: core}, infos, nil, true)
		if !ix.Catalog {
			t.Fatal("应进入目录模式")
		}
		if len(ix.Known) != 1500 {
			t.Fatalf("目录模式下全部能力仍应可调用：known=%d", len(ix.Known))
		}
		names := map[string]bool{}
		capTools := 0
		for _, d := range ix.Defs {
			if !agentModelToolNamePattern.MatchString(d.Name) {
				t.Fatalf("工具名不合法：%q", d.Name)
			}
			names[d.Name] = true
			if d.CapabilityID != "" {
				capTools++
			}
		}
		for _, n := range []string{AgentToolSearchCaps, AgentToolDescribeCap, AgentToolInvokeCap, AgentToolFinish, AgentToolAskUser, AgentToolBash} {
			if !names[n] {
				t.Fatalf("缺少工具 %s", n)
			}
		}
		if capTools != 2 || !names[ix.Names.name(ids[7])] || !names[ix.Names.name(ids[1400])] {
			t.Fatalf("目录模式只直接下发核心工具（已加载 Skill 能力）：capTools=%d", capTools)
		}
	})
}

func TestAgentSearchCapabilities(t *testing.T) {
	infos := []AgentToolInfo{
		{ID: "crm.customer.query", Title: "查询客户", Description: "按条件查询客户", Kind: contract.KindQuery},
		{ID: "crm.customer.update", Title: "更新客户", Kind: contract.KindMutation},
		{ID: "hr.leave.create", Title: "提交请假", Kind: contract.KindMutation},
	}
	ids := []string{"crm.customer.query", "crm.customer.update", "hr.leave.create"}
	ix := buildAgentToolDefs(AgentToolset{Caps: ids}, infos, nil, false)
	got := agentSearchCapabilities(ix, "客户", 10)
	if len(got) != 2 || got[0]["tool"] != "crm_customer_query" {
		t.Fatalf("搜索结果 = %v", got)
	}
	if w, _ := got[1]["write"].(bool); !w {
		t.Fatalf("写操作应标记 write=true：%v", got[1])
	}
	if got := agentSearchCapabilities(ix, "leave", 10); len(got) != 1 || got[0]["tool"] != "hr_leave_create" {
		t.Fatalf("按能力 ID 片段搜索 = %v", got)
	}
	if got := agentSearchCapabilities(ix, "", 2); len(got) != 2 {
		t.Fatalf("空查询应列出前 limit 项：%v", got)
	}
}

func TestComputeAgentToolsetWildcard(t *testing.T) {
	ts := ComputeAgentToolset(AgentToolsetInput{
		AllowedCaps:     []string{contract.AgentAllCaps},
		CallableCaps:    []string{"a", "b", "c"},
		AvailableSkills: []AgentSkillToolScope{{Name: "s", Capabilities: []string{"c"}}},
	})
	if !agentSlicesEqual(ts.Caps, []string{"a", "b"}) || !agentSlicesEqual(ts.HeldCaps, []string{"c"}) {
		t.Fatalf("通配 allowedCaps 应等于 callable：%+v", ts)
	}
	if got := IntersectSkillCaps([]string{"a", "x"}, []string{"a", "b"}, []string{contract.AgentAllCaps}); !agentSlicesEqual(got, []string{"a"}) {
		t.Fatalf("通配 allowedCaps 求交 = %v", got)
	}
	if !contract.AgentCapAllowed([]string{contract.AgentAllCaps}, "x.y.z") || contract.AgentCapAllowed(nil, "x.y.z") ||
		!contract.AgentCapAllowed([]string{"x.y.z"}, "x.y.z") || contract.AgentCapAllowed([]string{"x.y"}, "x.y.z") {
		t.Fatal("AgentCapAllowed 语义错误")
	}
}

// ADR-301：保存为记录附件的工具名为 save_file_to_record（别名），目录模式下也直接下发。
func TestAgentToolNameAliasSaveFileToRecord(t *testing.T) {
	n := newAgentToolNames([]string{"crm.contract.get", assistantFileAttachID})
	if got := n.name(assistantFileAttachID); got != AgentToolSaveFileToRecord {
		t.Fatalf("工具名 = %q", got)
	}
	if id, ok := n.capID(AgentToolSaveFileToRecord); !ok || id != assistantFileAttachID {
		t.Fatalf("还原 = %q %v", id, ok)
	}
	if n.name("crm.contract.get") != "crm_contract_get" {
		t.Fatal("其他能力仍按点转下划线")
	}
	infos := agentManyInfos(60)
	infos = append(infos, AgentToolInfo{ID: assistantFileAttachID, Title: "保存工作区文件到记录附件", Kind: contract.KindMutation})
	ids := make([]string, 0, len(infos))
	for _, in := range infos {
		ids = append(ids, in.ID)
	}
	ix := buildAgentToolDefs(AgentToolset{Caps: ids}, infos, nil, false)
	if !ix.Catalog {
		t.Fatal("应进入目录模式")
	}
	found := false
	for _, d := range ix.Defs {
		if d.Name == AgentToolSaveFileToRecord && d.CapabilityID == assistantFileAttachID {
			found = true
		}
	}
	if !found {
		t.Fatal("目录模式下 save_file_to_record 应直接下发")
	}
}
