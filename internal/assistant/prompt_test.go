package assistant

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fullPromptInput() promptInput {
	return promptInput{
		App: "crm",
		Knowledge: Knowledge{DSLSummary: "DSL_SUMMARY_MARKER", Workflow: "WORKFLOW_MARKER", CELFunctions: "CEL_MARKER",
			TemplateCatalog: "TEMPLATE_MARKER"},
		Schemas:  "SCHEMA_MARKER",
		CapIndex: "CAPINDEX_MARKER",
		Channels: []ChannelInfo{{Name: "sales_bot", Type: "wecom", Kinds: []string{"automation"}}},
		Objects:  []objectInfo{{Name: "customer", Title: "客户"}}, AllowData: true, ClarifyExhausted: true,
		CurrentDSL: "CURRENT_DSL_MARKER", NewApp: true, Description: "DESCRIPTION_MARKER", MaxFixRounds: 3,
	}
}

// 系统提示词的组成与顺序（第 14.3.1 节）：静态内容（说明、DSL 摘要、工作流与脚本、CEL、JSON Schema）在前，
// 随轮次 / 用户 / 应用变化的内容（本轮设置、可调用能力索引、模板目录、应用描述、对象、当前 DSL）在后，利于提示缓存。
func TestSystemPromptSectionOrder(t *testing.T) {
	sys := buildSystemPrompt(fullPromptInput())
	order := []string{"## 工作流程", "## 设计约定", "## DSL 规范摘要", "DSL_SUMMARY_MARKER", "## 工作流与脚本", "WORKFLOW_MARKER",
		"## CEL 函数库", "CEL_MARKER", "## 各 kind 的 JSON Schema", "SCHEMA_MARKER", "## 本轮设置", clarifyLimitNote,
		"## 可调用能力索引", "CAPINDEX_MARKER", "sales_bot（wecom", "## 新应用", "TEMPLATE_MARKER", "## 应用描述", "DESCRIPTION_MARKER",
		"## 本应用的对象", "## 当前 DSL", "CURRENT_DSL_MARKER"}
	last := -1
	for _, s := range order {
		i := strings.Index(sys, s)
		require.GreaterOrEqual(t, i, 0, "缺少 %q", s)
		assert.Greater(t, i, last, "%q 的位置不对", s)
		last = i
	}
	assert.Contains(t, sys, ToolCapabilityDescribe)
}

// 静态前缀与轮次无关：不同用户 / 不同数据开关 / 不同能力索引的请求共享同一前缀（提示缓存）。
func TestSystemPromptStaticPrefixStable(t *testing.T) {
	a := fullPromptInput()
	b := fullPromptInput()
	b.AllowData, b.ClarifyExhausted, b.CapIndex, b.Channels, b.Objects = false, false, "OTHER", nil, nil
	pa, pb := buildSystemPrompt(a), buildSystemPrompt(b)
	cut := strings.Index(pa, "## 本轮设置")
	require.Greater(t, cut, 0)
	assert.Equal(t, pa[:cut], pb[:cut])
}

func TestSystemPromptOmitsEmptySections(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3})
	for _, s := range []string{"## DSL 规范摘要", "## 工作流与脚本", "## CEL 函数库", "## 可调用能力索引", "通知渠道"} {
		assert.NotContains(t, sys, s)
	}
	assert.Contains(t, sys, "## 本轮设置")
}

// 整套应用较大时分多次 propose_changes 提交（第 14.3.1 节、第 14.3.2 节）：每次的资源数按单次输出上限估算。
func TestSystemPromptSplitsLargeProposals(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3, MaxOutputTokens: 16000, NewApp: true})
	assert.Contains(t, sys, "单次输出上限约 16000 tokens")
	assert.Contains(t, sys, "分多次 propose_changes 提交，每次不超过约 8 个资源")
	assert.Contains(t, sys, "累积为一个提议")
	assert.NotContains(t, sys, "请一次生成完整可用的应用")
	sys = buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3, MaxOutputTokens: 4096})
	assert.Contains(t, sys, "每次不超过约 2 个资源")
}

// 模板目录不仅是参考列表：需求与模板场景相近时沿用其对象划分与命名，不把核心数据对象合并成状态或动作。
func TestSystemPromptTemplateAdherence(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", Knowledge: Knowledge{TemplateCatalog: "TEMPLATE_MARKER"}, NewApp: true, MaxFixRounds: 3})
	assert.Contains(t, sys, "沿用该模板的对象划分与命名")
	assert.Contains(t, sys, "不要把模板里的核心数据对象合并成状态或动作")
	assert.Contains(t, sys, "模板列出的核心对象都要保留")
	assert.Contains(t, sys, "不要用流程或状态替代对象")
	assert.Contains(t, sys, "template_get")
}

// 提交前自检清单：把评测里高频出现的结构/工作流/表达式/表单错误写进静态提示，减少修复轮次与无效循环。
func TestSystemPromptSelfCheckChecklist(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 5, MaxOutputTokens: 16000, NewApp: true})
	for _, want := range []string{
		"## 提交前自检",
		"Application 顶层只允许 apiVersion、kind、metadata、spec",
		"spec.branding",
		"args 必须带 row_version",
		"one 是单个过滤对象，any 是过滤器数组",
		"double 与 int 不能直接比较",
		"100.0",
		"同时给出 scope 与 schema",
		"final: true",
	} {
		assert.Contains(t, sys, want)
	}
}

// 分批提交的完成信号与修复轮次（第 14.3.2 节、ADR-034）：提示词说明 final、待定引用与修正指引。
func TestSystemPromptExplainsBatchesAndFinal(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3, MaxOutputTokens: 16000, NewApp: true})
	assert.Contains(t, sys, "final: true")
	assert.Contains(t, sys, "pending")
	assert.Contains(t, sys, "不计修复轮次")
	assert.Contains(t, sys, "hint")
	assert.Contains(t, sys, "每个对象的 Form 与 table 类型的 View")
}

// 回复面向业务用户（ADR-040）：用业务语言说明变更，不展示 SQL / DDL、表名列名与内部 ID、哈希。
func TestSystemPromptBusinessLanguage(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3})
	assert.Contains(t, sys, "不要在回复中展示 SQL、DDL")
	assert.Contains(t, sys, "plan.summary")
}

// 测试版同步失败时的修复流程（ADR-468）：读原因 → 修草稿 → 重试测试版同步；正式发布仍只由用户完成。
func TestSystemPromptTestEnvRepairLoop(t *testing.T) {
	sys := buildSystemPrompt(promptInput{App: "crm", MaxFixRounds: 3})
	for _, s := range []string{"testenv_get", "migration_get", "dsl_load_status", "migration_drift_check", "testenv_sync", "propose_changes"} {
		assert.Contains(t, sys, s)
	}
	assert.Contains(t, sys, "测试版同步失败时")
	assert.Contains(t, sys, "crm.dsl.publish")
	assert.NotContains(t, sys, "重置测试版：这些只能由用户")
}

// 大应用（ADR-511）：当前 DSL 超过上限时系统提示只给大纲，并说明按需读取与按路径修改的工具。
func TestSystemPromptLargeAppOutline(t *testing.T) {
	big := strings.Repeat("# x\n", maxPromptDSLBytes)
	out := buildSystemPrompt(promptInput{App: "crm", CurrentDSL: big, Outline: "- Object/customer「客户」 2 个字段：name, level"})
	assert.Contains(t, out, "Object/customer「客户」")
	for _, tool := range []string{"dsl_read", "dsl_search", "dsl_refs", "op=patch", "renames"} {
		assert.Contains(t, out, tool)
	}
	assert.NotContains(t, out, big[:1000])
}

// 对话中：当前 DSL 超过上限时经 dsl.outline 取大纲放进系统提示（ADR-511）。
func TestChatLargeAppUsesOutline(t *testing.T) {
	h := newHarness(t, textReply("好"))
	big := draftYAML + strings.Repeat("# 注释\n", maxPromptDSLBytes/4)
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"id": "v1", "status": "published", "source": big})
	h.inv.handlers["crm.dsl.outline"] = value(map[string]any{"total": 1, "items": []any{
		map[string]any{"kind": "Object", "name": "customer", "title": "客户", "summary": "OUTLINE_MARKER"}}})
	_, err := h.chat(t, ChatInput{Message: "看看"})
	if err != nil {
		t.Fatal(err)
	}
	sys := fmt.Sprint(h.model.request(0)["system"])
	assert.Contains(t, sys, "Object/customer「客户」 OUTLINE_MARKER")
	assert.NotContains(t, sys, "# 注释\n# 注释")
}
