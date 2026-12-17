package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func testActionApp() *dsl.App {
	minLen := 1
	obj := &dsl.Action{Header: dsl.Header{Metadata: dsl.Metadata{Name: "calc_price", Title: "计算报价", Description: "计算建议折扣"}},
		Spec: dsl.ActionSpec{Object: "opportunity", Kind: "query", Run: dsl.ActionRun{Script: "pricing"},
			Input: &dsl.Schema{Type: "object", Properties: dsl.Properties{
				{Name: "note", Schema: &dsl.Schema{Type: "string", MinLength: &minLen}}, {Name: "n", Schema: &dsl.Schema{Type: "integer"}}}, Required: []string{"note"}},
			Output: &dsl.Schema{Type: "object", Properties: dsl.Properties{{Name: "discount", Schema: &dsl.Schema{Type: "number"}}}}}}
	app := &dsl.Action{Header: dsl.Header{Metadata: dsl.Metadata{Name: "close_month", Title: "月结"}},
		Spec: dsl.ActionSpec{Kind: "mutation", Risk: dsl.RiskHigh, Confirm: "approval", Run: dsl.ActionRun{Workflow: "month_close"},
			MCP: &dsl.ActionMCP{Tier: dsl.TierCore}}}
	return &dsl.App{Key: "crm", Actions: []*dsl.Action{obj, app}}
}

func TestActionSpecs(t *testing.T) {
	var got []string
	run := func(_ context.Context, app, action string, call *contract.Call) (*contract.Result, error) {
		got = append(got, app+"/"+action+"/"+call.CapabilityID)
		return &contract.Result{Value: map[string]any{}}, nil
	}
	specs := actionSpecs(testActionApp(), run, nil)
	require.Len(t, specs, 2)
	byID := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		byID[s.ID] = s
		_, err := registry.Build(s) // 生成的能力必须通过注册表校验（含示例）
		require.NoError(t, err, s.ID)
	}

	o := byID["crm.opportunity.calc_price"]
	assert.Equal(t, contract.KindQuery, o.Kind)
	assert.Equal(t, contract.VerbAction, o.Verb)
	assert.Equal(t, "crm", o.App)
	var in map[string]any
	require.NoError(t, json.Unmarshal(o.Input, &in))
	assert.ElementsMatch(t, []any{"id", "note"}, in["required"])
	props := in["properties"].(map[string]any)
	assert.Contains(t, props, "id")
	assert.NotContains(t, props, "idempotency_key", "query 动作不带幂等键")
	assert.JSONEq(t, `{"type":"object","properties":{"discount":{"type":"number"}}}`, string(o.Output))
	assert.Equal(t, "计算建议折扣", o.Description)

	a := byID["crm.close_month"]
	assert.Equal(t, contract.KindMutation, a.Kind)
	assert.Equal(t, contract.RiskHigh, a.Risk)
	assert.Equal(t, contract.ConfirmApproval, a.Confirm)
	assert.Equal(t, contract.TierCore, a.Tier)
	assert.True(t, a.Annotations.Destructive, "destructive 默认 true")
	require.NoError(t, json.Unmarshal(a.Input, &in))
	assert.Contains(t, in["properties"].(map[string]any), "idempotency_key")
	assert.Equal(t, "月结", a.Description, "无说明时用标题")

	_, err := a.Handler(context.Background(), &contract.Call{CapabilityID: a.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"crm/close_month/crm.close_month"}, got)
	// 测试环境的调用在测试环境中执行（第 6.20.3 节）
	_, err = a.Handler(context.Background(), &contract.Call{CapabilityID: a.ID, Principal: &contract.Principal{Env: contract.EnvTest}})
	require.NoError(t, err)
	assert.Equal(t, "crm@test/close_month/crm.close_month", got[1])
}

// 对象级动作使用对象的 tier；无效的动作被丢弃而不影响其他能力。
func TestActionSpecsObjectTierAndInvalid(t *testing.T) {
	app := testActionApp()
	bad := &dsl.Action{Header: dsl.Header{Metadata: dsl.Metadata{Name: "bad", Title: "坏"}},
		Spec: dsl.ActionSpec{Kind: "mutation", Input: &dsl.Schema{Type: "object", Properties: dsl.Properties{{Name: "x", Schema: &dsl.Schema{Type: "string", Pattern: "("}}}}, Run: dsl.ActionRun{Script: "x"}}}
	app.Actions = append(app.Actions, bad)
	var dropped []string
	specs := actionSpecs(app, nil, func(id string, err error) { dropped = append(dropped, id) })
	assert.Len(t, specs, 2)
	assert.Equal(t, []string{"crm.bad"}, dropped)
}
