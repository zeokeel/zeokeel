package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeConsentBackend 模拟 oauth.Server 的授权请求读取与决定（生产由 cmd/zeokeel 适配注入）。
type fakeConsentBackend struct {
	owner   map[string]uuid.UUID // 授权请求 ID → 会话用户
	decided map[string]bool
	keep    bool // 决定后保留授权请求（契约测试中 get 与 decide 的示例共用同一请求）
}

func (f *fakeConsentBackend) ConsentRequest(_ context.Context, p *contract.Principal, id string) (*ConsentView, error) {
	if u, ok := f.owner[id]; !ok || u != p.UserID {
		return nil, contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	return &ConsentView{ID: id, ClientID: "https://agent.example.com/client.json", ClientKind: "cimd", ClientName: "报表助手",
		ClientDomain: "agent.example.com", RedirectHost: "agent.example.com", Resource: "https://zeokeel.example.com/mcp/apps/crm",
		App: "crm", Scopes: []string{"app:crm:read"}, ExpiresAt: time.Now().Add(10 * time.Minute)}, nil
}

func (f *fakeConsentBackend) DecideConsent(_ context.Context, p *contract.Principal, id string, approve bool) (string, error) {
	if u, ok := f.owner[id]; !ok || u != p.UserID {
		return "", contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	f.decided[id] = approve
	if !f.keep {
		delete(f.owner, id)
	}
	if approve {
		return "https://agent.example.com/cb?code=abc&state=s&iss=https%3A%2F%2Fzeokeel.example.com", nil
	}
	return "https://agent.example.com/cb?error=access_denied&state=s", nil
}

// seedConsent 写入一条授权记录（oauth_consent）与对应客户端。
func (e *testEnv) seedConsent(t *testing.T, user uuid.UUID, clientID, resource string) {
	t.Helper()
	e.exec(t, `INSERT INTO platform.oauth_client (id, kind, name, status, created_at) VALUES ($1, 'cimd', '报表助手', 'active', now()) ON CONFLICT DO NOTHING`, clientID)
	e.exec(t, `INSERT INTO platform.oauth_consent (user_id, client_id, resource, scopes, granted_at) VALUES ($1, $2, $3, '{app:crm:read}', now())`,
		user, clientID, resource)
}

func TestConsentListAndRevoke(t *testing.T) {
	rv := &testRevoker{}
	e := newTestEnv(t, func(d *Deps) { d.Revoker = rv })
	u := e.seedUser(t, uniq("cs"))
	other := e.seedUser(t, uniq("cs"))
	client := "https://" + uniq("agent") + ".example.com/client.json"
	res := "https://zeokeel.example.com/mcp/apps/crm"
	e.seedConsent(t, u, client, res)
	e.seedConsent(t, other, client, res)

	list := e.mustInvoke(t, principal(u), "platform.consent.list", nil)
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("只列出本人的授权: %v", list)
	}
	it := items[0].(map[string]any)
	if it["clientId"] != client || it["clientName"] != "报表助手" || it["resource"] != res || it["app"] != "crm" {
		t.Fatalf("授权项: %v", it)
	}
	// 撤销本人的授权：吊销该客户端对该资源的刷新令牌
	out := e.mustInvoke(t, principal(u), "platform.consent.revoke", map[string]any{"clientId": client, "resource": res})
	if out["revoked"] != true || !rv.has("consent:"+u.String()+":"+client+":"+res) {
		t.Fatalf("revoke: %v %v", out, rv.calls)
	}
	if l := e.mustInvoke(t, principal(u), "platform.consent.list", nil); len(l["items"].([]any)) != 0 {
		t.Fatal("撤销后不再列出")
	}
	// 已撤销或不存在：not_found；只影响本人
	_, err := e.invoke(t, principal(u), "platform.consent.revoke", map[string]any{"clientId": client, "resource": res})
	wantCode(t, err, contract.CodeNotFound)
	if l := e.mustInvoke(t, principal(other), "platform.consent.list", nil); len(l["items"].([]any)) != 1 {
		t.Fatal("他人的授权不受影响")
	}
}

func TestConsentGetDecide(t *testing.T) {
	flow := &fakeConsentBackend{owner: map[string]uuid.UUID{}, decided: map[string]bool{}}
	e := newTestEnv(t, func(d *Deps) { d.Consent = flow })
	user := e.seedUser(t, uniq("cg"))
	reqID := uuid.NewString()
	flow.owner[reqID] = user
	p := principal(user)

	v := e.mustInvoke(t, p, "platform.consent.get", map[string]any{"id": reqID})
	if v["clientName"] != "报表助手" || v["app"] != "crm" {
		t.Fatalf("get: %v", v)
	}
	// 只能在浏览器会话中由本人完成
	mcp := *p
	mcp.Channel = contract.ChannelMCP
	_, err := e.invoke(t, &mcp, "platform.consent.get", map[string]any{"id": reqID})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, principal(e.seedUser(t, uniq("cg"))), "platform.consent.get", map[string]any{"id": reqID})
	wantCode(t, err, contract.CodeNotFound)

	d := e.mustInvoke(t, p, "platform.consent.decide", map[string]any{"id": reqID, "decision": "approve"})
	if d["redirectUrl"] == "" || d["decision"] != "approve" || !flow.decided[reqID] {
		t.Fatalf("decide: %v", d)
	}
	_, err = e.invoke(t, p, "platform.consent.decide", map[string]any{"id": reqID, "decision": "approve"})
	wantCode(t, err, contract.CodeNotFound)
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.consent.decide' AND user_id = $1 AND outcome = 'ok'`, user); n != 1 {
		t.Fatal("decide 应写审计")
	}

	none := newTestEnv(t, func(d *Deps) { d.Consent = nil })
	_, err = none.invoke(t, p, "platform.consent.get", map[string]any{"id": reqID})
	wantCode(t, err, contract.CodeUnavailable)
}
