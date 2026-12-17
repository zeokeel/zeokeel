package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func capQ(id, title, input string) CapabilityInfo {
	return CapabilityInfo{ID: id, Title: title, Kind: contract.KindQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Input: json.RawMessage(input), Output: json.RawMessage(`{"type":"object"}`)}
}

func capM(id, title, input string, risk contract.Risk, confirm contract.ConfirmPolicy, idem bool) CapabilityInfo {
	return CapabilityInfo{ID: id, Title: title, Kind: contract.KindMutation, Risk: risk, Confirm: confirm, Idempotent: idem,
		Input: json.RawMessage(input), Output: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(`{"name":"甲"}`)}}}
}

func indexCaps() []CapabilityInfo {
	return []CapabilityInfo{
		capQ("platform.user.lookup", "查询用户", `{"type":"object","required":["ids"],"properties":{"ids":{"type":"array"}}}`),
		capM("platform.notification.send", "发送通知", `{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"idempotency_key":{"type":"string"}}}`,
			contract.RiskMedium, contract.ConfirmNone, true),
		capM("platform.app.delete", "删除应用", `{"type":"object","required":["key"]}`, contract.RiskCritical, contract.ConfirmHuman, false),
		{ID: "platform.ext.erp.search", Title: "ERP 搜索", Kind: contract.KindQuery, Risk: contract.RiskMedium, Source: contract.SourceFederated,
			Input: json.RawMessage(`{"type":"object","required":["q"]}`)},
		capQ("crm.customer.query", "查询客户", `{"type":"object"}`),
		capM("crm.customer.create", "新建客户", `{"type":"object","required":["name","level"],"properties":{"name":{},"level":{},"idempotency_key":{}}}`,
			contract.RiskLow, contract.ConfirmNone, true),
		capM("crm.customer.delete", "删除客户", `{"type":"object","required":["id","row_version"]}`, contract.RiskMedium, contract.ConfirmHuman, true),
		capQ("crm.dsl.get", "读取 DSL", `{"type":"object"}`),
		capQ("crm.migration.list", "迁移列表", `{"type":"object"}`),
		capQ("oa.leave.get", "查看请假", `{"type":"object","required":["id"]}`),
		capM("oa.leave.approve_all", "全部批准", `{"type":"object"}`, contract.RiskHigh, contract.ConfirmNone, false),
	}
}

// 可调用能力索引（第 14.3.1 节）：本应用、平台（查询类与 system 流程可调用的）、外部工具、其他应用；
// 对象能力每个对象一行（紧凑），其他能力每行 ID、标题、类别·风险·标记、必填参数。
func TestCapabilityIndexSections(t *testing.T) {
	caps := append(indexCaps(),
		capM("crm.customer.win", "赢单", `{"type":"object","required":["id","row_version","reason"]}`, contract.RiskLow, contract.ConfirmNone, true),
		capM("crm.calc_forecast", "预测", `{"type":"object","required":["month"]}`, contract.RiskLow, contract.ConfirmNone, true),
		capQ("crm.approval.list_tasks", "我的审批待办", `{"type":"object"}`),
		capQ("oa.approval.list_tasks", "我的审批待办", `{"type":"object"}`),
		capQ("hidden.job.get", "任务详情", `{"type":"object"}`),
		capQ("hidden.search", "全文检索", `{"type":"object"}`),
	)
	sysFlow := []CapabilityInfo{
		capM("platform.notification.send", "发送通知", `{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"idempotency_key":{"type":"string"}}}`,
			contract.RiskMedium, contract.ConfirmNone, true),
		capQ("crm.customer.query", "查询客户", `{"type":"object"}`),
	}
	idx := newCapIndex("crm", caps, sysFlow)
	txt := idx.text(16 << 10)
	own := strings.Index(txt, "### 本应用 crm")
	plat := strings.Index(txt, "### 平台能力")
	ext := strings.Index(txt, "### 外部工具")
	other := strings.Index(txt, "### 其他应用")
	require.True(t, own >= 0 && plat > own && ext > plat && other > ext, txt)

	assert.Contains(t, txt, "- crm.customer（客户）：query create(name, level)｜流转 / 动作：win(reason)｜流程中不可用（需确认或非幂等）：delete\n")
	assert.Contains(t, txt, "- crm.calc_forecast｜预测｜mutation·low·流程可用｜必填 month\n")
	assert.Contains(t, txt, "- crm.approval.list_tasks｜我的审批待办｜query·low·流程可用\n")
	assert.Contains(t, txt, "- platform.notification.send｜发送通知｜mutation·medium·流程可用｜必填 title\n", "system 流程可调用的平台能力")
	assert.Contains(t, txt, "- platform.user.lookup｜查询用户｜query·low·流程可用｜必填 ids\n")
	assert.Contains(t, txt, "- platform.ext.erp.search｜ERP 搜索｜query·medium·流程可用｜必填 q\n")
	assert.Contains(t, txt, "- oa.leave（leave）：get｜流程中不可用（需确认或非幂等）：approve_all\n")
	assert.NotContains(t, txt, "idempotency_key")
	// 平台能力只列查询类与 system 流程可调用的；构建类能力（dsl、migration）、其他应用的通用领域能力（approval、job）不列
	assert.NotContains(t, txt, "platform.app.delete")
	assert.NotContains(t, txt, "crm.dsl.get")
	assert.NotContains(t, txt, "crm.migration.list")
	assert.NotContains(t, txt, "oa.approval")
	assert.NotContains(t, txt, "hidden", "只有通用领域能力的应用不出现")
}

// 超出体积预算时先折叠其他应用、再折叠平台能力，并提示用 capability_describe {prefix} 查看。
func TestCapabilityIndexBudget(t *testing.T) {
	caps := indexCaps()
	for i := 0; i < 400; i++ {
		caps = append(caps, capQ(fmt.Sprintf("hr.obj%03d.query", i), "查询某个很长名字的对象", `{"type":"object"}`),
			capQ(fmt.Sprintf("hr.obj%03d.get", i), "读取", `{"type":"object"}`))
	}
	txt := newCapIndex("crm", caps, nil).text(4 << 10)
	assert.LessOrEqual(t, len(txt), 4<<10)
	assert.Contains(t, txt, "- crm.customer（客户）：query create(name, level)", "本应用能力优先保留")
	assert.Contains(t, txt, "platform.user.lookup")
	assert.Contains(t, txt, `capability_describe {"prefix":"hr."}`)
	assert.NotContains(t, txt, "hr.obj399")
}

func TestCapabilityDescribe(t *testing.T) {
	idx := newCapIndex("crm", indexCaps(), nil)
	res, e := idx.describe(json.RawMessage(`{"ids":["crm.customer.create","platform.app.delete","nope.x"]}`))
	require.Nil(t, e)
	b, _ := json.Marshal(res)
	var out struct {
		Tools []map[string]any `json:"tools"`
		Not   []string         `json:"notFound"`
	}
	require.NoError(t, json.Unmarshal(b, &out))
	require.Len(t, out.Tools, 2, "describe 可查看全部有权调用的能力（含不在索引中的）")
	c := out.Tools[0]
	assert.Equal(t, "crm.customer.create", c["id"])
	assert.Equal(t, "low", c["risk"])
	assert.Equal(t, "none", c["confirm"])
	assert.Equal(t, true, c["workflowCallable"])
	assert.NotNil(t, c["inputSchema"])
	assert.NotNil(t, c["outputSchema"])
	assert.NotEmpty(t, c["examples"])
	assert.Equal(t, false, out.Tools[1]["workflowCallable"])
	assert.Equal(t, []string{"nope.x"}, out.Not)

	res, e = idx.describe(json.RawMessage(`{"prefix":"oa."}`))
	require.Nil(t, e)
	b, _ = json.Marshal(res)
	assert.Contains(t, string(b), "oa.leave.get")
	assert.NotContains(t, string(b), "crm.customer")

	_, e = idx.describe(json.RawMessage(`{}`))
	require.NotNil(t, e)
	assert.Equal(t, contract.CodeInvalidInput, e.Code)
	_, e = idx.describe(json.RawMessage(`{"ids":["a","b","c","d","e","f","g","h","i","j","k"]}`))
	require.NotNil(t, e)
}
