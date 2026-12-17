package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/store"
)

// insertAPIToken 直接写入一行长期令牌（平台能力 platform.token.create 的效果），返回完整令牌。
func (e *testEnv) insertAPIToken(kind string, user uuid.UUID, client *string, scopes []string, expires time.Time) (uuid.UUID, string) {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	prefix := crypto.APITokenPersonal
	if kind == "service" {
		prefix = crypto.APITokenService
	}
	tok, hash, err := crypto.NewAPIToken(prefix, id)
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO platform.api_token (id, kind, user_id, client_id, name, token_hash, display_prefix, scopes, expires_at, created_by, created_at)
VALUES ($1, $2, $3, $4, 'n', $5, $6, $7, $8, $3, now())`, id, kind, user, client, hash, tok[:12], scopes, expires)
	return id, tok
}

func (e *testEnv) apiResource() string { return e.issuer + "/api" }

// ADR-080：个人访问令牌的校验（前缀、哈希、过期、吊销、用户状态、缓存失效）。
func TestPersonalAccessToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, tok := e.insertAPIToken("personal", e.userID, nil, []string{"app:crm:read"}, e.clock().Add(24*time.Hour))
	p, err := e.srv.VerifyBearer(ctx, tok, e.apiResource())
	if err != nil {
		t.Fatal(err)
	}
	if p.UserID != e.userID || p.ClientID != "pat:"+id.String() || len(p.Scopes) != 1 || p.Scopes[0] != "app:crm:read" || p.Channel != contract.ChannelAPI {
		t.Fatalf("Principal: %+v", p)
	}
	// 长期令牌也可用于 MCP 端点（不受受众限制），设置 api_token.allow_mcp = false 时拒绝
	if _, err := e.srv.VerifyBearer(ctx, tok, e.resource); err != nil {
		t.Fatalf("MCP 端点: %v", err)
	}
	// 随机部分错误、格式错误
	for _, bad := range []string{tok[:len(tok)-2] + "AA", tok[:20], "zkp_x"} {
		if _, err := e.srv.VerifyBearer(ctx, bad, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// 吊销：缓存期内仍通过；auth_revoked {client: pat:<id>} 使缓存失效
	e.exec(`UPDATE platform.api_token SET revoked_at = now() WHERE id = $1`, id)
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); err != nil {
		t.Fatalf("缓存期内: %v", err)
	}
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, Client: "pat:" + id.String()})
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("吊销后: %v", err)
	}
	// 过期
	_, tok2 := e.insertAPIToken("personal", e.userID, nil, []string{"platform:read"}, e.clock().Add(time.Hour))
	if _, err := e.srv.VerifyBearer(ctx, tok2, e.apiResource()); err != nil {
		t.Fatal(err)
	}
	e.advance(2 * time.Hour)
	if _, err := e.srv.VerifyBearer(ctx, tok2, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("过期: %v", err)
	}
	// 用户停用
	_, tok3 := e.insertAPIToken("personal", e.userID, nil, []string{"platform:read"}, e.clock().Add(time.Hour))
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, e.userID)
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, User: e.userID.String()})
	if _, err := e.srv.VerifyBearer(ctx, tok3, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("用户停用: %v", err)
	}
}

func TestAPITokenSettings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, tok := e.insertAPIToken("personal", e.userID, nil, []string{"platform:read"}, e.clock().Add(time.Hour))
	put := func(k string, v any) {
		e.tx(func(ctx context.Context, tx pgx.Tx) error {
			return store.PutSetting(ctx, tx, k, v, e.userID.String(), e.clock())
		})
		e.srv.InvalidateAll()
	}
	t.Cleanup(func() {
		e.exec(`DELETE FROM platform.setting WHERE key IN ('api_token.enabled', 'api_token.allow_mcp')`)
	})
	put("api_token.allow_mcp", false)
	if _, err := e.srv.VerifyBearer(ctx, tok, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("禁止用于 MCP: %v", err)
	}
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); err != nil {
		t.Fatal(err)
	}
	put("api_token.enabled", false)
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("关闭长期令牌: %v", err)
	}
}

// 服务账号密钥：ClientID 为服务客户端，吊销客户端后拒绝；前缀与类型必须一致。
func TestServiceKey(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sc := e.createService(ServiceClientInput{Name: "ERP", CreatedBy: &e.userID})
	_, tok := e.insertAPIToken("service", sc.ServiceUserID, &sc.ClientID, []string{"app:crm:write"}, e.clock().Add(time.Hour))
	p, err := e.srv.VerifyBearer(ctx, tok, e.apiResource())
	if err != nil || p.UserID != sc.ServiceUserID || p.ClientID != sc.ClientID {
		t.Fatalf("%v %+v", err, p)
	}
	// 个人前缀配服务类型的行：拒绝
	id := uuid.Must(uuid.NewV7())
	bad, hash, _ := crypto.NewAPIToken(crypto.APITokenPersonal, id)
	e.exec(`INSERT INTO platform.api_token (id, kind, user_id, client_id, name, token_hash, display_prefix, scopes, expires_at, created_by, created_at)
VALUES ($1, 'service', $2, $3, 'n', $4, 'x', '{platform:read}', $5, $2, now())`, id, sc.ServiceUserID, sc.ClientID, hash, e.clock().Add(time.Hour))
	if _, err := e.srv.VerifyBearer(ctx, bad, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("前缀与类型不符: %v", err)
	}
	e.tx(func(ctx context.Context, tx pgx.Tx) error { return RevokeClient(ctx, tx, sc.ClientID, e.clock()) })
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, Client: sc.ClientID})
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("客户端吊销后: %v", err)
	}
}

// last_used_at / last_used_ip 每个令牌最多每 5 分钟更新一次（异步）。
func TestAPITokenLastUsed(t *testing.T) {
	e := newEnv(t)
	id, tok := e.insertAPIToken("personal", e.userID, nil, []string{"platform:read"}, e.clock().Add(24*time.Hour))
	ctx := registry.WithRequestInfo(context.Background(), registry.RequestInfo{IP: "10.9.8.7"})
	lastUsed := func() (*time.Time, *string) {
		var at *time.Time
		var ip *string
		e.tx(func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT last_used_at, last_used_ip FROM platform.api_token WHERE id = $1`, id).Scan(&at, &ip)
		})
		return at, ip
	}
	waitUsed := func() {
		t.Helper()
		for range 100 {
			if at, _ := lastUsed(); at != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("last_used_at 未更新")
	}
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); err != nil {
		t.Fatal(err)
	}
	waitUsed()
	if _, ip := lastUsed(); ip == nil || *ip != "10.9.8.7" {
		t.Fatalf("last_used_ip: %v", ip)
	}
	e.exec(`UPDATE platform.api_token SET last_used_at = NULL WHERE id = $1`, id)
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if at, _ := lastUsed(); at != nil {
		t.Fatal("5 分钟内不重复更新")
	}
	e.advance(5*time.Minute + time.Second)
	if _, err := e.srv.VerifyBearer(ctx, tok, e.apiResource()); err != nil {
		t.Fatal(err)
	}
	waitUsed()
}

// client_credentials 申请开放 API 资源；PRM /.well-known/oauth-protected-resource/api。
func TestClientCredentialsForAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sc := e.createService(ServiceClientInput{Name: "ERP", CreatedBy: &e.userID})
	f := ccForm(e)
	f.Set("resource", e.apiResource())
	f.Set("scope", "app:crm:read platform:read")
	tr := e.postForm("/oauth/token", f, sc.ClientID, sc.ClientSecret)
	if tr.Status != 200 || tr.AccessToken == "" {
		t.Fatalf("%+v", tr)
	}
	p, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.apiResource())
	if err != nil || p.UserID != sc.ServiceUserID || len(p.Scopes) != 2 {
		t.Fatalf("%v %+v", err, p)
	}
	// 受众为 /api 的令牌不能用于 MCP 端点
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("受众不符: %v", err)
	}
	resp, err := http.Get(e.ts.URL + "/.well-known/oauth-protected-resource/api")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	if resp.StatusCode != 200 || m["resource"] != e.apiResource() {
		t.Fatalf("PRM: %d %v", resp.StatusCode, m)
	}
}
