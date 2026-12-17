package federation

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// oauthFixture 登记一个需要每用户授权的 MCP 服务（外部令牌端点为 fakeIdP）。
func oauthFixture(t *testing.T) (*fixture, *fakeMCP, *fakeIdP, string, string) {
	return oauthFixtureWith(t, newFixture(t))
}

func oauthFixtureWith(t *testing.T, f *fixture) (*fixture, *fakeMCP, *fakeIdP, string, string) {
	idp := newFakeIdP(t)
	ext := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()))
	prefix := uniquePrefix()
	out := f.mustCall(f.admin, "platform.federation.register", `{"prefix":"`+prefix+`","kind":"mcp","title":"工单","url":"`+ext.URL()+`",
 "auth":{"type":"oauth2","authorizationEndpoint":"https://idp.example.com/authorize","tokenEndpoint":"`+idp.srv.URL+`/token","clientId":"cid","scopes":["read"]},
 "clientSecret":"s3cret"}`)
	return f, ext, idp, out["id"].(string), prefix
}

// connect 完成本人授权，返回授权码交换后的访问令牌所在的外部服务调用前提。
func (f *fixture) connect(p *contract.Principal, id, code string) {
	f.t.Helper()
	out := f.mustCall(p, "platform.federation.connect", `{"id":"`+id+`"}`)
	u, err := url.Parse(out["authorizeUrl"].(string))
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("redirect_uri") != "https://paas.example.com/federation/callback" || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cid" {
		f.t.Fatalf("授权地址 %s", u)
	}
	f.mustCall(p, "platform.federation.connect_finish", `{"state":"`+q.Get("state")+`","code":"`+code+`"}`)
}

// 每用户外部授权：令牌加密保存；调用只带外部令牌；过期自动刷新；invalid_grant 删除凭据（规格第 10.14.4 节）。
func TestPerUserOAuth(t *testing.T) {
	f, ext, idp, id, prefix := oauthFixture(t)
	admin := f.admin
	// 管理员先授权，才能同步 oauth2 服务的工具。
	if _, err := f.call(admin, "platform.federation.sync", `{"id":"`+id+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("没有外部授权时同步应为 forbidden: %v", err)
	}
	f.connect(admin, id, "code-admin") // 令牌 at1
	if form := idp.lastForm(); form.Get("client_secret") != "s3cret" || form.Get("code") != "code-admin" || form.Get("code_verifier") == "" {
		t.Fatalf("授权码交换表单 %v", form)
	}
	ext.requireToken = "at1"
	f.mustCall(admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	f.mustCall(admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["get_issue"]}`)
	capID := CapabilityID(prefix, "get_issue")

	u := f.user()
	_, err := f.call(u, capID, `{}`)
	if e := contract.AsError(err); e == nil || e.Code != contract.CodeForbidden || !strings.Contains(e.Hint, "platform.federation.connect") {
		t.Fatalf("未授权用户应得到 forbidden 与授权提示: %+v", e)
	}
	conns := f.mustCall(u, "platform.federation.connections", `{}`)
	for _, x := range conns["servers"].([]any) {
		m := x.(map[string]any)
		if m["id"] == id && (m["connected"] != false || m["per"] != nil) {
			t.Fatalf("尚未授权；非 apikey 服务 per 为 null: %v", m)
		}
	}
	f.connect(u, id, "code-user") // 令牌 at2
	ext.requireToken = "at2"
	if _, err := f.call(u, capID, `{}`); err != nil {
		t.Fatal(err)
	}
	if last := ext.seenAuth(); last[len(last)-1] != "Bearer at2" {
		t.Fatalf("应使用本人的外部令牌: %v", last[len(last)-1])
	}
	// 数据库中只有密文。
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var at, rt string
		if err := tx.QueryRow(ctx, `SELECT access_token, refresh_token FROM platform.fed_credential WHERE user_id = $1`, u.UserID).Scan(&at, &rt); err != nil {
			return err
		}
		if !strings.HasPrefix(at, "enc:") || !strings.HasPrefix(rt, "enc:") || strings.Contains(at, "at2") {
			t.Errorf("令牌未加密: %q %q", at, rt)
		}
		var sec string
		if err := tx.QueryRow(ctx, `SELECT client_secret FROM platform.fed_server WHERE id = $1`, id).Scan(&sec); err != nil {
			return err
		}
		if strings.Contains(sec, "s3cret") {
			t.Error("client_secret 未加密")
		}
		// 令牌过期 → 下一次调用刷新。
		_, err := tx.Exec(ctx, `UPDATE platform.fed_credential SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, u.UserID)
		return err
	})
	ext.requireToken = "at3"
	if _, err := f.call(u, capID, `{}`); err != nil {
		t.Fatalf("刷新后调用: %v", err)
	}
	if form := idp.lastForm(); form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt2" {
		t.Fatalf("刷新表单 %v", form)
	}
	// 刷新令牌失效 → 删除凭据，提示重新授权。
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.fed_credential SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, u.UserID)
		return err
	})
	idp.invalid = true
	if _, err := f.call(u, capID, `{}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("invalid_grant 应为 forbidden: %v", err)
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.fed_credential WHERE user_id = $1`, u.UserID).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Error("invalid_grant 后应删除凭据")
		}
		return nil
	})
	// 解除授权。
	out := f.mustCall(admin, "platform.federation.disconnect", `{"id":"`+id+`"}`)
	if out["removed"] != true {
		t.Fatalf("%v", out)
	}
}

func TestConnectStateBoundToUser(t *testing.T) {
	f, _, _, id, _ := oauthFixture(t)
	a, b := f.user(), f.user()
	out := f.mustCall(a, "platform.federation.connect", `{"id":"`+id+`"}`)
	u, _ := url.Parse(out["authorizeUrl"].(string))
	state := u.Query().Get("state")
	if _, err := f.call(b, "platform.federation.connect_finish", `{"state":"`+state+`","code":"x"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("他人的 state 应被拒绝: %v", err)
	}
	// 过期的 state。
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.fed_oauth_state SET expires_at = $2 WHERE user_id = $1`, a.UserID, time.Now().Add(-time.Minute))
		return err
	})
	if _, err := f.call(a, "platform.federation.connect_finish", `{"state":"`+state+`","code":"x"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("过期的 state 应被拒绝: %v", err)
	}
	// none 类型的服务不能发起授权。
	ext := newFakeMCP(t)
	nid, _ := f.registerMCP(ext.URL())
	if _, err := f.call(a, "platform.federation.connect", `{"id":"`+nid+`"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("none 服务: %v", err)
	}
}
