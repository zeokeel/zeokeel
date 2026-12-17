package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/registry"
)

func confirmGetSnapshot(t *testing.T, mcp bool) *registry.Snapshot {
	t.Helper()
	h := func(context.Context, *contract.Call) (*contract.Result, error) { return &contract.Result{}, nil }
	spec := contract.CapabilitySpec{ID: registry.ConfirmationGetID, Scope: contract.ScopePlatform, Kind: contract.KindQuery,
		Title: "查询确认结果", Description: "轮询", Input: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`),
		Output:   json.RawMessage(`{"type":"object"}`),
		Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(`{"id":"x"}`)}},
		Risk:     contract.RiskLow, Tier: contract.TierCore, Expose: contract.Exposure{MCP: mcp, UI: true}, Handler: h,
		Scopes: []string{"platform:read", "app:*:read"}}
	ps, err := registry.BuildPlatformSet([]contract.CapabilitySpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	as, err := registry.BuildAppSet(registry.AppCapabilities{App: "crm", SnapshotNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := registry.NewSnapshot(ps, as)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// 应用端点视图补上 confirmation_get（规格第 10.6.3 节第 5 步）。
func TestWithConfirmationGet(t *testing.T) {
	snap := confirmGetSnapshot(t, true)
	v := &mcpserver.EndpointView{}
	withConfirmationGet(v, snap, "crm")
	if len(v.Tools) != 1 || v.Tools[0].Name != "confirmation_get" || v.Tools[0].CapabilityID != registry.ConfirmationGetID {
		t.Fatalf("tools = %+v", v.Tools)
	}
	withConfirmationGet(v, snap, "crm") // 不重复
	if len(v.Tools) != 1 {
		t.Fatalf("重复添加：%d", len(v.Tools))
	}
	p := &mcpserver.EndpointView{}
	withConfirmationGet(p, snap, "") // 平台端点已按常规列出
	if len(p.Tools) != 0 {
		t.Fatal("平台端点不应额外添加")
	}
	n := &mcpserver.EndpointView{}
	withConfirmationGet(n, confirmGetSnapshot(t, false), "crm")
	if len(n.Tools) != 0 {
		t.Fatal("未对 MCP 暴露时不添加")
	}
}
