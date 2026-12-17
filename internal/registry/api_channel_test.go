package registry

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-080：开放 API 通道（ChannelAPI）与 MCP 同属外部通道。

func apiP(scopes ...string) *contract.Principal {
	return &contract.Principal{UserID: userA, ClientID: "pat:0190", Channel: contract.ChannelAPI, Scopes: scopes}
}

func TestAPIChannelExposure(t *testing.T) {
	e := stdEnv(t)
	// 仅界面能力对 API 不可见
	wantCode(t, err2(e.reg.Invoke(ctx, apiP("platform:admin"), "platform.confirmation.view", nil)), contract.CodeNotFound)
	// MCP 可见的能力对 API 可见
	if _, err := e.reg.Invoke(ctx, apiP("platform:read"), "platform.catalog.search", nil); err != nil {
		t.Fatal(err)
	}
	if l := e.log.last(t); l.Channel != contract.ChannelAPI || l.ClientID != "pat:0190" {
		t.Fatalf("调用日志记录 API 通道: %+v", l)
	}
}

func TestAPIChannelScope(t *testing.T) {
	e := stdEnv(t)
	ce := wantCode(t, err2(e.reg.Invoke(ctx, apiP("app:crm:read"), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeInsufficientScope)
	if ce.Details["requiredScopes"] == nil {
		t.Fatalf("requiredScopes: %+v", ce)
	}
	if _, err := e.reg.Invoke(ctx, apiP("app:crm:read"), "crm.opportunity.query", nil); err != nil {
		t.Fatal(err)
	}
}

func TestAPIChannelStage(t *testing.T) {
	e := stdEnv(t)
	p := apiP("app:crm:write")
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageReadonly}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWrite}
	e.apps.limit[p.ClientID] = StageOff
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
}

func TestAPIChannelConfirmation(t *testing.T) {
	e := stdEnv(t)
	// PAT 用户：delete 需要人工确认（428）
	wantCode(t, err2(e.reg.Invoke(ctx, apiP("app:crm:write"), "crm.opportunity.delete", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	// 服务账号：无法完成人工确认
	e.svc.ids[userB] = true
	svc := apiP("app:crm:write")
	svc.UserID = userB
	wantCode(t, err2(e.reg.Invoke(ctx, svc, "crm.opportunity.delete", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationUnavailable)
}

func TestAPIChannelRejectsActAs(t *testing.T) {
	e := testEnvReg(t)
	p := apiP("app:crm:read")
	p.Env, p.ActAs = contract.EnvTest, "sales"
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
}

func TestNeedsConfirmationAPI(t *testing.T) {
	del := &Capability{ID: "crm.opp.delete", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbDelete, Risk: contract.RiskMedium}
	create := &Capability{ID: "crm.opp.create", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate, Risk: contract.RiskLow}
	decide := &Capability{ID: "crm.approval.decide", App: "crm", Kind: contract.KindMutation, Risk: contract.RiskMedium}
	api := contract.ChannelAPI
	if !NeedsConfirmation(del, api, StageWrite, false) || !NeedsConfirmation(create, api, StageWriteConfirm, false) ||
		!NeedsConfirmation(decide, api, StageWrite, true) || NeedsConfirmation(create, api, StageWrite, false) {
		t.Fatal("API 通道的确认规则与 MCP 相同")
	}
}

func TestListForAPIFiltersByScope(t *testing.T) {
	e := stdEnv(t)
	caps, err := e.reg.ListFor(ctx, apiP("app:crm:read"), "")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, c := range caps {
		ids[c.ID] = true
	}
	if !ids["crm.opportunity.query"] || ids["crm.opportunity.create"] || ids["hr.employee.query"] || ids["crm.secret.set"] {
		t.Fatalf("API 通道按 scope 裁剪: %v", ids)
	}
}
