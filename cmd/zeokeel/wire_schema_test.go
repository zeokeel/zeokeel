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

// dslCatalog 实现 dsl.CapabilityCatalog（schema.Deps.Capabilities）：按当前注册表快照给出 Kind、Idempotent 与 MCP 暴露。
func TestDSLCapabilityCatalog(t *testing.T) {
	reg, err := registry.New(registry.Deps{Apps: noApps{}, Decider: allowAll{}, Confirmations: nilConfirm{}}, registry.Options{})
	require.NoError(t, err)
	q := contract.CapabilitySpec{ID: "platform.user.me", Scope: contract.ScopePlatform, Kind: contract.KindQuery, Title: "我", Description: "我",
		Input: json.RawMessage(`{"type":"object"}`), Output: json.RawMessage(`{"type":"object"}`), Risk: contract.RiskLow,
		Examples: []contract.Example{{Title: "e", Input: json.RawMessage(`{}`)}}, Tier: contract.TierCore, Expose: contract.Exposure{UI: true, MCP: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return &contract.Result{}, nil }}
	m := q
	m.ID, m.Kind, m.Idempotent, m.Expose = "platform.user.create", contract.KindMutation, true, contract.Exposure{UI: true}
	m.Input = json.RawMessage(`{"type":"object","properties":{"idempotency_key":{"type":"string"}}}`)
	require.NoError(t, reg.SetPlatform([]contract.CapabilitySpec{q, m}))
	var cat dsl.CapabilityCatalog = dslCatalog{func() *registry.Registry { return reg }}
	info, ok := cat.CapabilityInfo("platform.user.me")
	assert.True(t, ok)
	assert.Equal(t, dsl.CapabilityInfo{Kind: "query", MCP: true, Input: q.Input}, info)
	info, ok = cat.CapabilityInfo("platform.user.create")
	assert.True(t, ok)
	assert.Equal(t, dsl.CapabilityInfo{Kind: "mutation", Idempotent: true, Input: m.Input}, info, "带上 inputSchema，保存时检查流程参数（ADR-505）")
	_, ok = cat.CapabilityInfo("x.y")
	assert.False(t, ok)
	_, ok = dslCatalog{func() *registry.Registry { return nil }}.CapabilityInfo("platform.user.me")
	assert.False(t, ok)
}

// dslApps 实现 dsl.AppLookup（schema.Deps.Apps）：目标应用已加载且存在 <app>.<object>.get 能力即视为对象存在（第 5.5.3 节）。
func TestDSLAppLookup(t *testing.T) {
	reg, err := registry.New(registry.Deps{Apps: noApps{}, Decider: allowAll{}, Confirmations: nilConfirm{}}, registry.Options{})
	require.NoError(t, err)
	get := contract.CapabilitySpec{ID: "hr.employee.get", Scope: contract.ScopeApp, App: "hr", Kind: contract.KindQuery, Title: "员工", Description: "读取员工",
		Input: json.RawMessage(`{"type":"object"}`), Output: json.RawMessage(`{"type":"object"}`), Risk: contract.RiskLow,
		Examples: []contract.Example{{Title: "e", Input: json.RawMessage(`{}`)}}, Tier: contract.TierCore, Expose: contract.Exposure{UI: true, MCP: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return &contract.Result{}, nil }}
	require.NoError(t, reg.PutApp(registry.AppCapabilities{App: "hr", SnapshotNo: 1, Specs: []contract.CapabilitySpec{get}}))
	var apps dsl.AppLookup = dslApps{func() *registry.Registry { return reg }}
	assert.True(t, apps.ObjectExists("hr", "employee"))
	assert.False(t, apps.ObjectExists("hr", "dept"))
	assert.False(t, apps.ObjectExists("crm", "employee"))
	assert.False(t, dslApps{func() *registry.Registry { return nil }}.ObjectExists("hr", "employee"))
}
