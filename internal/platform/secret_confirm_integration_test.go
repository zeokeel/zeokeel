package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 一次性密钥（SecretOutput，第 10.1.1 节）：确认后执行的结果只在 decide 的响应中出现一次，不写入 pending_confirmation.result。
func TestConfirmationSecretOutputShownOnce(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"username": "zeokeel_bi_crm", "password": "p@ss-once", "schema": "app_crm_bi"}}}
	e := newTestEnv(t, func(d *Deps) {
		d.Confirmed = inv
		d.Catalog = fakeCatalog{"crm.bi.credentials.reset": {Title: "重置 BI 登录密码", App: "crm", Input: json.RawMessage(`{"type":"object"}`),
			SecretOutput: []string{"password"}}}
	})
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent-1", "crm.bi.credentials.reset", `{}`)
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	res := e.mustInvoke(t, principal(e.admin.UserID), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	r, _ := res["result"].(map[string]any)
	if res["status"] != "executed" || r["password"] != "p@ss-once" {
		t.Fatalf("decide 响应应带一次性密钥：%v", res)
	}
	got, _ := e.svc.GetConfirmation(ctx, c.ID)
	if strings.Contains(string(got.Result), "p@ss-once") {
		t.Fatalf("确认结果不得保存密钥：%s", got.Result)
	}
	owner := &contract.Principal{UserID: e.admin.UserID, ClientID: "agent-1", Channel: contract.ChannelMCP, Scopes: []string{"platform:read"}}
	g := e.mustInvoke(t, owner, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	if b, _ := json.Marshal(g); strings.Contains(string(b), "p@ss-once") {
		t.Fatalf("confirmation.get 不再返回密钥：%s", b)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE (args::text || coalesce(result_summary::text, '')) LIKE '%p@ss-once%'`); n != 0 {
		t.Fatal("审计不得包含密钥")
	}
}

// dsl.publish 经确认执行后，decide 与 confirmation.get（MRTR 重试与幂等重放返回同一 result）都带 migrationId 与 status。
func TestConfirmationResultKeepsMigrationID(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"migrationId": "mig-42", "status": "applied", "risk": "high", "planText": "计划"}}}
	e := newTestEnv(t, func(d *Deps) {
		d.Confirmed = inv
		d.Catalog = fakeCatalog{"crm.dsl.publish": {Title: "发布", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
	})
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent-1", "crm.dsl.publish", `{}`)
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	res := e.mustInvoke(t, principal(e.admin.UserID), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if r, _ := res["result"].(map[string]any); r["migrationId"] != "mig-42" || r["status"] != "applied" || r["planText"] != nil {
		t.Fatalf("decide 结果: %v", res)
	}
	owner := &contract.Principal{UserID: e.admin.UserID, ClientID: "agent-1", Channel: contract.ChannelMCP, Scopes: []string{"platform:read"}}
	g := e.mustInvoke(t, owner, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	if r, _ := g["result"].(map[string]any); r["migrationId"] != "mig-42" || r["status"] != "applied" {
		t.Fatalf("get 结果: %v", g)
	}
}
