package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func (e *testEnv) seedAudit(t *testing.T, capID, outcome string, user uuid.UUID, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.audit (id, at, user_id, client_id, channel, capability_id, outcome, args, result_summary, trace_id, duration_ms)
VALUES ($1, $2, $3, 'web-console', 'ui', $4, $5, '{"id":"x"}', '{"id":"x"}', 'trace-1', 12)`, id, at, user, capID, outcome)
	return id
}

func TestAuditQueryPlatform(t *testing.T) {
	e := newTestEnv(t)
	capID := "platform." + uniq("t") + ".op"
	u := e.seedUser(t, uniq("au"))
	now := time.Now().UTC().Truncate(time.Second)
	a1 := e.seedAudit(t, capID, "ok", u, now.Add(-2*time.Minute))
	a2 := e.seedAudit(t, capID, "denied", u, now.Add(-1*time.Minute))
	a3 := e.seedAudit(t, capID, "ok", e.admin.UserID, now)

	res := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"capabilityId": capID, "limit": 2})
	items := res["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != a3.String() || items[1].(map[string]any)["id"] != a2.String() || res["nextCursor"] == nil {
		t.Fatalf("按时间倒序分页: %v", res)
	}
	first := items[0].(map[string]any)
	if first["capabilityId"] != capID || first["outcome"] != "ok" || first["durationMs"] != float64(12) || first["traceId"] != "trace-1" {
		t.Fatalf("字段: %v", first)
	}
	next := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"capabilityId": capID, "limit": 2, "cursor": res["nextCursor"]})
	if it := next["items"].([]any); len(it) != 1 || it[0].(map[string]any)["id"] != a1.String() || next["nextCursor"] != nil {
		t.Fatalf("第二页: %v", next)
	}
	if r := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"capabilityId": capID, "outcome": "denied"}); len(r["items"].([]any)) != 1 {
		t.Fatalf("按结果过滤: %v", r)
	}
	if r := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"capabilityId": capID, "userId": u}); len(r["items"].([]any)) != 2 {
		t.Fatalf("按用户过滤: %v", r)
	}
	r := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"capabilityId": capID, "from": now.Add(-90 * time.Second).Format(time.RFC3339), "to": now.Format(time.RFC3339)})
	if len(r["items"].([]any)) != 1 {
		t.Fatalf("按时间范围（左闭右开）: %v", r)
	}
	_, err := e.invoke(t, e.admin, "platform.audit.query", map[string]any{"cursor": "!!bad"})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestAuditQueryApp(t *testing.T) {
	e := newTestEnv(t)
	app := e.newAppWithSysTables(t)
	rec := uuid.Must(uuid.NewV7())
	e.execApp(t, app, `INSERT INTO app_`+app+`_sys.audit (id, at, user_id, client_id, channel, capability_id, outcome, args, object_id, record_ids, field_reads)
VALUES ($1, now(), $2, 'web-console', 'ui', $3, 'ok', '{}', 'obj_opportunity', ARRAY[$4::uuid], '{fld_amount}')`,
		uuid.Must(uuid.NewV7()), e.admin.UserID, app+".opportunity.update", rec)
	res := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"app": app})
	items := res["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("应用审计: %v", res)
	}
	it := items[0].(map[string]any)
	if it["objectId"] != "obj_opportunity" || it["recordIds"].([]any)[0] != rec.String() || it["fieldReads"].([]any)[0] != "fld_amount" {
		t.Fatalf("应用审计字段: %v", it)
	}
	_, err := e.invoke(t, e.admin, "platform.audit.query", map[string]any{"app": "nosuchapp"})
	wantCode(t, err, contract.CodeNotFound)
}

// v2（第 6.20.4 节）：platform.audit.query 以 {app, env: "test"} 查询测试环境的审计；两个环境互不可见。
func TestAuditQueryAppTestEnv(t *testing.T) {
	e := newTestEnv(t)
	app := e.newAppWithSysTables(t)
	ref := e.addTestEnv(t, app)
	tn, _ := store.AppNamesFor(ref)
	e.execApp(t, ref, `INSERT INTO `+tn.SysSchema+`.audit (id, at, user_id, client_id, channel, capability_id, outcome, args)
VALUES ($1, now(), $2, 'web-console', 'ui', $3, 'ok', '{}')`, uuid.Must(uuid.NewV7()), e.admin.UserID, app+".opportunity.create")
	if items := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"app": app, "env": "test"})["items"].([]any); len(items) != 1 {
		t.Fatalf("测试环境审计：%v", items)
	}
	if items := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"app": app})["items"].([]any); len(items) != 0 {
		t.Fatalf("正式版不含测试环境审计：%v", items)
	}
	_, err := e.invoke(t, e.admin, "platform.audit.query", map[string]any{"env": "test"})
	wantCode(t, err, contract.CodeInvalidInput)
}

// addTestEnv 为应用建测试环境（角色、schema、授权、系统表，test_env_status = ready），返回 "<key>@test"。
func (e *testEnv) addTestEnv(t *testing.T, app string) string {
	t.Helper()
	ref := app + "@test"
	ctx := context.Background()
	for _, step := range []func() error{
		func() error { return store.CreateAppRoles(ctx, e.env.Migrator, ref) },
		func() error { return store.CreateAppSchemas(ctx, e.env.Migrator, ref) },
		func() error { return store.GrantAppPrivileges(ctx, e.env.Migrator, ref) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	e.addSysTables(t, ref)
	e.exec(t, `UPDATE platform.app SET test_env_status = 'ready' WHERE key = $1`, app)
	return ref
}
