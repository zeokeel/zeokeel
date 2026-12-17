package mcpserver

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// confirmationGetTool 是注册表视图中 platform.confirmation.get 的工具（平台能力，scope 含通配）。
func confirmationGetTool() ToolSpec {
	return ToolSpec{Name: "confirmation_get", CapabilityID: ConfirmationGetID, Kind: contract.KindQuery, Title: "查询确认结果",
		Description: "轮询确认结果", Input: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`),
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true}, Risk: contract.RiskLow,
		Tier: contract.TierExtended, Scopes: []string{"platform:read", "app:*:read"}}
}

// 应用端点上的 confirmation_get 需要 app:<key>:read（第 10.6.3 节第 5 步），且始终直接列出（不放进目录）。
func TestBuildToolset_ConfirmationGetOnAppEndpoint(t *testing.T) {
	v := &EndpointView{Tools: []ToolSpec{confirmationGetTool()}, Stage: StageReadonly}
	ts := buildToolset(v, "crm", "app:crm:read")
	if _, ok := ts.direct["confirmation_get"]; !ok {
		t.Fatal("confirmation_get 应直接列出")
	}
	if got, _ := ts.requiredScopes("confirmation_get"); !slices.Equal(got, []string{"app:crm:read"}) {
		t.Fatalf("scopes = %v", got)
	}
	// 平台端点：platform:read
	ts = buildToolset(&EndpointView{Tools: []ToolSpec{confirmationGetTool()}}, "", "platform:read")
	if got, _ := ts.requiredScopes("confirmation_get"); !slices.Equal(got, []string{"platform:read"}) {
		t.Fatalf("platform scopes = %v", got)
	}
}

func TestConfirmationGet_AppEndpointCall(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/cg", "t-read", v2026, nil)
	lt, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(toolNames(lt.Tools), "confirmation_get") {
		t.Fatalf("tools = %v", toolNames(lt.Tools))
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "confirmation_get", Arguments: map[string]any{"id": confID.String()}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(textOf(res), ConfirmationGetID) {
		t.Fatalf("result = %s", textOf(res))
	}
}
