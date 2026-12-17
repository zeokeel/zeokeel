package platform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ADR-080：个人访问令牌（zkp_）的创建、scope 校验、列表与吊销。
func TestPersonalAPITokens(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, settingAPITokenMaxDays, settingAPITokenEnabled)
	me, other := e.seedUser(t, uniq("tk_me")), e.seedUser(t, uniq("tk_other"))
	pm, po := principal(me), principal(other)
	app := e.newAppWithSysTables(t)
	e.bindAppRole(t, app, "rol_sales", "user", me, false)

	res, err := e.invoke(t, pm, "platform.token.create", map[string]any{"name": "报表脚本", "scopes": []string{"platform:read", "app:" + app + ":read"}, "expiresInDays": 30})
	if err != nil {
		t.Fatal(err)
	}
	out := mustJSON(t, res.Value)
	tok, _ := out["token"].(string)
	id := uuid.MustParse(out["id"].(string))
	if !strings.HasPrefix(tok, crypto.APITokenPersonal) || out["displayPrefix"] != tok[:12] || out["kind"] != "personal" || out["status"] != "active" {
		t.Fatalf("创建结果: %v", out)
	}
	var hash string
	var exp time.Time
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_hash, expires_at FROM platform.api_token WHERE id = $1`, id).Scan(&hash, &exp)
	})
	if hash != crypto.HashAPIToken(tok) || exp.Sub(time.Now()) < 29*24*time.Hour || exp.Sub(time.Now()) > 31*24*time.Hour {
		t.Fatalf("只存哈希、有效期: %s %s", hash, exp)
	}
	// 审计中不出现令牌
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.token.create' AND user_id = $1`, me); n != 1 {
		t.Fatalf("创建应记审计: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = $1 AND (args::text LIKE '%'||$2||'%' OR coalesce(result_summary::text, '') LIKE '%'||$2||'%')`, me, tok[13:]); n != 0 {
		t.Fatal("审计中不得出现令牌")
	}

	// scope 只能是本人当前有权的子集
	bad := map[string][]string{
		"平台管理":    {"platform:admin"},
		"应用管理":    {"app:" + app + ":admin"},
		"无角色的应用":  {"app:nosuchapp:read"},
		"格式不合法":   {"app:CRM:read"},
		"offline": {"offline_access"},
	}
	for name, sc := range bad {
		_, err := e.invoke(t, pm, "platform.token.create", map[string]any{"name": name, "scopes": sc, "expiresInDays": 1})
		if err == nil || (asErr(t, err).Code != contract.CodeValidationFailed && asErr(t, err).Code != contract.CodeInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 平台管理员可以申请 platform:admin
	if _, err := e.invoke(t, e.admin, "platform.token.create", map[string]any{"name": "运维", "scopes": []string{"platform:admin"}, "expiresInDays": 1}); err != nil {
		t.Fatal(err)
	}
	// 有效期上限
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, settingAPITokenMaxDays, 30, me.String(), time.Now())
	})
	_, err = e.invoke(t, pm, "platform.token.create", map[string]any{"name": "x", "scopes": []string{"platform:read"}, "expiresInDays": 31})
	wantCode(t, err, contract.CodeValidationFailed)

	// 列表：本人；他人需平台管理员
	res, err = e.invoke(t, pm, "platform.token.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	items := mustJSON(t, res.Value)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != id.String() || items[0].(map[string]any)["token"] != nil {
		t.Fatalf("列表: %v", items)
	}
	_, err = e.invoke(t, po, "platform.token.list", map[string]any{"userId": me})
	wantCode(t, err, contract.CodeForbidden)
	if _, err := e.invoke(t, e.admin, "platform.token.list", map[string]any{"userId": me}); err != nil {
		t.Fatal(err)
	}

	// 吊销：他人不能吊销；本人吊销后 NOTIFY auth_revoked {client: pat:<id>}
	_, err = e.invoke(t, po, "platform.token.revoke", map[string]any{"id": id})
	wantCode(t, err, contract.CodeNotFound)
	l := e.listen(t)
	if _, err := e.invoke(t, pm, "platform.token.revoke", map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	revs := eventsOf(l.drain(t), store.EventAuthRevoked)
	if len(revs) != 1 || revs[0].Client != "pat:"+id.String() {
		t.Fatalf("吊销通知: %+v", revs)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.api_token WHERE id = $1 AND revoked_at IS NOT NULL AND revoked_by = $2`, id, me); n != 1 {
		t.Fatal("revoked_at")
	}
	if _, err := e.invoke(t, pm, "platform.token.revoke", map[string]any{"id": id}); err != nil {
		t.Fatalf("重复吊销: %v", err)
	}
	res, _ = e.invoke(t, pm, "platform.token.list", nil)
	if items := mustJSON(t, res.Value)["items"].([]any); len(items) != 1 || items[0].(map[string]any)["status"] != "revoked" {
		t.Fatalf("吊销后列表: %v", items)
	}

	// 关闭长期令牌
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, settingAPITokenEnabled, false, me.String(), time.Now())
	})
	_, err = e.invoke(t, pm, "platform.token.create", map[string]any{"name": "x", "scopes": []string{"platform:read"}, "expiresInDays": 1})
	wantCode(t, err, contract.CodeUnavailable)
}

// 服务账号密钥（zks_）：平台管理员为 kind = service 的客户端创建。
func TestServiceAPIKeys(t *testing.T) {
	e := newTestEnv(t)
	res, err := e.invoke(t, e.admin, "platform.oauth.client.create", map[string]any{"kind": "service", "name": uniq("ERP")})
	if err != nil {
		t.Fatal(err)
	}
	cl := mustJSON(t, res.Value)
	cid := cl["id"].(string)
	res, err = e.invoke(t, e.admin, "platform.token.service.create", map[string]any{"clientId": cid, "name": "生产", "scopes": []string{"app:crm:write"}, "expiresInDays": 365})
	if err != nil {
		t.Fatal(err)
	}
	out := mustJSON(t, res.Value)
	if !strings.HasPrefix(out["token"].(string), crypto.APITokenService) || out["kind"] != "service" || out["clientId"] != cid ||
		out["userId"] != cl["serviceUserId"] {
		t.Fatalf("服务密钥: %v", out)
	}
	// 非服务客户端
	_, err = e.invoke(t, e.admin, "platform.token.service.create", map[string]any{"clientId": "web-console", "name": "x", "scopes": []string{"platform:read"}, "expiresInDays": 1})
	wantCode(t, err, contract.CodeValidationFailed)
	// 超过服务密钥上限（默认 730 天）
	_, err = e.invoke(t, e.admin, "platform.token.service.create", map[string]any{"clientId": cid, "name": "x", "scopes": []string{"platform:read"}, "expiresInDays": 731})
	wantCode(t, err, contract.CodeValidationFailed)
	res, err = e.invoke(t, e.admin, "platform.token.list", map[string]any{"clientId": cid})
	if err != nil {
		t.Fatal(err)
	}
	if items := mustJSON(t, res.Value)["items"].([]any); len(items) != 1 {
		t.Fatalf("按客户端列出: %v", items)
	}
}

// 到期前 7 天给本人发站内通知（每日维护任务）。
func TestAPITokenExpiryNotice(t *testing.T) {
	e := newTestEnv(t)
	me := e.seedUser(t, uniq("tk_exp"))
	now := time.Now()
	ins := func(name string, exp time.Time, revoked bool) {
		var rev *time.Time
		if revoked {
			rev = &now
		}
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO platform.api_token (id, kind, user_id, name, token_hash, display_prefix, scopes, expires_at, revoked_at, created_by, created_at)
VALUES ($1, 'personal', $2, $3, 'h', 'zkp_x', '{platform:read}', $4, $5, $2, now())`, uuid.Must(uuid.NewV7()), me, name, exp, rev)
			return err
		})
	}
	ins("七天后到期", now.Add(6*24*time.Hour+12*time.Hour), false)
	ins("三天后到期", now.Add(3*24*time.Hour), false)
	ins("已吊销", now.Add(6*24*time.Hour+12*time.Hour), true)
	if err := e.svc.NotifyExpiringAPITokens(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND title LIKE '%七天后到期%' AND link = '{"page":"me_tokens"}'::jsonb`, me); n != 1 {
		t.Fatalf("到期提醒: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1`, me); n != 1 {
		t.Fatalf("只提醒一次: %d", n)
	}
}
