package assistant

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 数据问答（第 14.10 节、ADR-056）。

const contractRecordOutput = `{"type":"object","properties":{
  "id":{"type":"string","format":"uuid"},
  "title":{"type":"string","title":"合同名称","description":"合同名称"},
  "region":{"type":"string","title":"区域","description":"区域。可选值：east=华东区、north=华北区","enum":["east","north"]},
  "amount":{"type":"string","title":"金额","description":"金额"},
  "signed_on":{"type":"string","format":"date","title":"签订日期","description":"签订日期"}}}`

func dataCaps() []CapabilityInfo {
	caps := defaultCaps()
	return append(caps,
		CapabilityInfo{ID: "crm.contract.query", Title: "查询合同", Kind: contract.KindQuery, Input: json.RawMessage(`{"type":"object"}`),
			Output: json.RawMessage(`{"type":"object","properties":{"items":{"type":"array","items":` + contractRecordOutput + `},"hasMore":{"type":"boolean"}}}`)},
		CapabilityInfo{ID: "crm.contract.aggregate", Title: "统计合同", Kind: contract.KindQuery, Input: json.RawMessage(`{"type":"object"}`)},
	)
}

func TestInToolsetDataMode(t *testing.T) {
	o := ToolsetOptions{Data: true}
	assert.True(t, InToolset("crm", "crm.contract.query", contract.KindQuery, o))
	assert.True(t, InToolset("crm", "crm.contract.aggregate", contract.KindQuery, o))
	for _, id := range []string{"crm.dsl.get", "crm.dsl.draft.get", "crm.ui.manifest", "crm.testenv.get", "crm.migration.list"} {
		assert.False(t, InToolset("crm", id, contract.KindQuery, o), id)
	}
	assert.False(t, InToolset("crm", "crm.contract.create", contract.KindMutation, o))
	assert.False(t, InToolset("crm", "crm.contract.create", contract.KindMutation, ToolsetOptions{Data: true, AllowTestWrites: true}))

	ts := NewToolset("crm", dataCaps(), ToolsetOptions{Data: true, AllowAsk: true, AllowDescribe: true})
	var names []string
	for _, d := range ts.Tools() {
		names = append(names, d.Name)
	}
	assert.Equal(t, []string{"ask_user", "contract_aggregate", "contract_query", "customer_query"}, names,
		"数据问答没有 propose_changes、capability_describe 与 DSL 工具")
}

func TestDataObjectsFromOutputSchema(t *testing.T) {
	objs := dataObjects("crm", dataCaps())
	require.Len(t, objs, 2)
	assert.Equal(t, "contract", objs[0].Name)
	assert.Equal(t, "合同", objs[0].Title, "去掉能力标题的 \"查询\" 前缀")
	assert.Contains(t, objs[0].Fields, "- region（区域；string；可选值：east=华东区、north=华北区）")
	assert.Contains(t, objs[0].Fields, "- signed_on（签订日期；date）")
	assert.Equal(t, "customer", objs[1].Name)
	assert.Empty(t, objs[1].Fields, "没有输出 Schema 时只列对象")
}

func TestChatDataModeToolsetAndPrompt(t *testing.T) {
	h := newHarness(t,
		toolReply("contract_aggregate", `{"metrics":[{"fn":"count","as":"n"}],"filter":{"field":"region","op":"eq","value":"east"}}`),
		textReply("上月华东区共签了 3 份合同。"),
	)
	h.catalog.caps = dataCaps()
	h.inv.handlers["crm.contract.aggregate"] = value(map[string]any{"items": []any{map[string]any{"n": 3}}})
	h.inv.handlers["platform.app.get"] = value(map[string]any{"description": "APP_DESCRIPTION_MARKER"})
	out, err := h.chat(t, ChatInput{Message: "上月华东区签了多少合同", Mode: ModeData})
	require.NoError(t, err)
	assert.Equal(t, "上月华东区共签了 3 份合同。", out.Reply)
	assert.Nil(t, out.Proposal)

	// 不读取 DSL 与 Schema；查询以当前用户身份、助手通道执行
	assert.Equal(t, []string{"platform.app.get", "crm.contract.aggregate"}, h.inv.ids())
	for _, c := range h.inv.calls {
		assert.Equal(t, h.user.UserID, c.P.UserID)
		assert.Equal(t, contract.ChannelAssistant, c.P.Channel)
		assert.Equal(t, contract.EnvProd, c.P.Env)
	}

	req := h.model.request(0)
	assert.ElementsMatch(t, []string{"ask_user", "contract_aggregate", "contract_query", "customer_query"}, toolNames(req))
	sys := req["system"].(string)
	for _, s := range []string{"数据问答", "2026-12-11", "Markdown 表格", "APP_DESCRIPTION_MARKER", "区域；string；可选值：east=华东区", "有权查看"} {
		assert.Contains(t, sys, s)
	}
	for _, s := range []string{"DSL_SUMMARY_MARKER", "propose_changes", "OBJECT_SCHEMA_MARKER", "## 当前 DSL"} {
		assert.NotContains(t, sys, s)
	}
}

func TestChatDataModeRejectsTestWrites(t *testing.T) {
	h := newHarness(t, textReply("x"))
	_, err := h.chat(t, ChatInput{Message: "生成数据", Mode: ModeData, AllowTestWrites: true})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
	_, err = h.chat(t, ChatInput{Message: "x", Mode: "other"})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
	assert.Zero(t, h.model.calls())
}

func TestChatDataModeSchemaAcceptsMode(t *testing.T) {
	in := compile(t, specByID(t, newHarness(t).svc.Specs("crm"), "crm.assistant.chat").Input)
	assert.NoError(t, validateJSON(t, in, []byte(`{"message":"a","mode":"data"}`)))
	assert.NoError(t, validateJSON(t, in, []byte(`{"message":"a","mode":"build"}`)))
	assert.Error(t, validateJSON(t, in, []byte(`{"message":"a","mode":"x"}`)))
}
