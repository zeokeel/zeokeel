package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 新应用的系统提示词附模板目录摘要（第 14.3.1 节）：每个模板一行，含主要对象与审批。
func TestAssistantTemplateSummary(t *testing.T) {
	ts := []platform.Template{{
		Name: "expense", Title: "费用报销", Summary: "员工在线提交报销",
		ScopeDetail: platform.TemplateScopeDetail{
			Objects:   []platform.TemplateObject{{Name: "expense_claim", Title: "报销单"}, {Name: "payment", Title: "付款"}},
			Roles:     []platform.TemplateRole{{Name: "employee", Title: "员工"}},
			Approvals: []platform.TemplateItem{{Name: "claim_approval", Title: "报销审批"}},
		},
	}}
	assert.Equal(t, "- expense 费用报销：员工在线提交报销。对象：expense_claim（报销单）、payment（付款）；角色：employee（员工）；审批：claim_approval（报销审批）\n",
		assistantTemplateSummary(ts))
	assert.Empty(t, assistantTemplateSummary(nil))
}

// AI 构建助手的静态知识（第 14.3.1 节）：DSL 规范摘要、工作流与脚本、CEL 函数库均由各包注册表生成，非空、
// 覆盖查询 / 聚合的操作符与函数，且在体积预算内。
func TestAssistantKnowledge(t *testing.T) {
	k := assistantKnowledge("paas.example.com")
	require.NotEmpty(t, k.DSLSummary)
	require.NotEmpty(t, k.Workflow)
	require.NotEmpty(t, k.CELFunctions)
	for _, op := range query.Ops {
		assert.Contains(t, k.DSLSummary, "`"+op+"`", "过滤操作符 %s", op)
	}
	for _, fn := range query.AggFns {
		assert.Contains(t, k.DSLSummary, fn, "聚合函数 %s", fn)
	}
	for _, s := range []string{"### Object", "`money`", "call: zeokeel", "ctx.call", "daysBetween", "com.example.paas.record.transitioned"} {
		assert.Contains(t, k.DSLSummary+k.Workflow+k.CELFunctions, s)
	}
	static := len(k.DSLSummary) + len(k.Workflow) + len(k.CELFunctions)
	assert.LessOrEqual(t, static, assistantStaticKnowledgeBudget, "静态知识 %d 字节", static)
	t.Logf("DSL 摘要 %d B（≈%d tokens），工作流与脚本 %d B（≈%d），CEL %d B（≈%d），合计 ≈%d tokens",
		len(k.DSLSummary), estTokens(k.DSLSummary), len(k.Workflow), estTokens(k.Workflow), len(k.CELFunctions), estTokens(k.CELFunctions),
		estTokens(k.DSLSummary)+estTokens(k.Workflow)+estTokens(k.CELFunctions))
}

// assistantInfos 携带可调用能力索引需要的字段（风险、确认、幂等、来源、输出与示例）。
func TestAssistantInfosCarryIndexFields(t *testing.T) {
	infos := assistantInfos([]*registry.Capability{{ID: "crm.x.create", Kind: contract.KindMutation, Risk: contract.RiskHigh,
		Confirm: contract.ConfirmHuman, Idempotent: true, Source: contract.SourceDSL, InputDoc: []byte(`{"type":"object"}`),
		OutputDoc: []byte(`{"type":"object"}`), Examples: []contract.Example{{Title: "e"}}}})
	require.Len(t, infos, 1)
	i := infos[0]
	assert.Equal(t, contract.RiskHigh, i.Risk)
	assert.Equal(t, contract.ConfirmHuman, i.Confirm)
	assert.True(t, i.Idempotent)
	assert.Equal(t, contract.SourceDSL, i.Source)
	assert.JSONEq(t, `{"type":"object"}`, string(i.Output))
	assert.Len(t, i.Examples, 1)
}

// 通知渠道只把名称、类型、类别交给助手（不含地址与密钥）。
func TestAssistantChannelsStripSecrets(t *testing.T) {
	src := assistantChannels{p: func() channelConfigs {
		return fakeChannelConfigs{chs: []platform.NotifyChannelConfig{{Name: "bot", Type: "dingtalk",
			URL: "https://oapi.dingtalk.com/robot/send?access_token=SECRET_TOKEN", Secret: "SEC_SECRET", Kinds: []string{"approval"}}}}
	}}
	chs, err := src.NotifyChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []assistant.ChannelInfo{{Name: "bot", Type: "dingtalk", Kinds: []string{"approval"}}}, chs)
	b, _ := json.Marshal(chs)
	assert.NotContains(t, string(b), "SECRET")

	none := assistantChannels{p: func() channelConfigs { return nil }}
	chs, err = none.NotifyChannels(context.Background())
	require.NoError(t, err)
	assert.Empty(t, chs)
}

// 可调用能力索引按生成动词紧凑列出对象能力：assistant 中的列表与 naming 的生成动词一致。
func TestAssistantObjectVerbsMatchNaming(t *testing.T) {
	assert.Equal(t, naming.GeneratedVerbs, assistant.ObjectVerbs)
}
