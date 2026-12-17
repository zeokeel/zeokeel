package platform

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// recLifecycle 记录 EnqueueProvision 收到的请求，并在同一事务中写入 platform.job。
type recLifecycle struct {
	fakeLifecycle
	mu   sync.Mutex
	reqs []ProvisionRequest
}

func (f *recLifecycle) EnqueueProvision(ctx context.Context, tx pgx.Tx, app AppRecord, req ProvisionRequest, by uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	return f.enqueue(ctx, tx, "app.provision", app, by)
}

func (e *testEnv) seedCreator(t *testing.T) (uuid.UUID, *contract.Principal) {
	t.Helper()
	u := e.seedUser(t, uniq("builder"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('app_creator', 'user', $1)`, u)
	return u, principal(u)
}

// platform.app.create v2：medium、无确认；description / stage / testEnv；origin；testEnvStatus（第 6.19.1 节、第 10.13 节）。
func TestAppCreateV2(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	lc := &recLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	spec, _ := e.svc.Spec("platform.app.create")
	if spec.Risk != contract.RiskMedium || spec.Confirm != contract.ConfirmNone || spec.Reauth {
		t.Fatalf("create 应为 medium、无确认: %v %v", spec.Risk, spec.Confirm)
	}
	_, p := e.seedCreator(t)
	key := appKey()
	res := e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": key, "name": "报销", "description": "员工报销与审批",
		"template": "crm", "stage": "draft"})
	if res["status"] != "provisioning" || res["testEnvStatus"] != "provisioning" || res["jobId"] == nil {
		t.Fatalf("create: %v", res)
	}
	r := lc.reqs[len(lc.reqs)-1]
	if r.Template != "crm" || r.Stage != "draft" || !r.TestEnv || r.Description != "员工报销与审批" {
		t.Fatalf("stage = draft 默认 testEnv = true: %+v", r)
	}
	var desc, origin, tes string
	var launched *string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT description, origin, test_env_status, launched_at::text FROM platform.app WHERE key = $1`, key).
			Scan(&desc, &origin, &tes, &launched)
	})
	if desc != "员工报销与审批" || origin != "template:crm" || tes != "provisioning" || launched != nil {
		t.Fatalf("app 行: %s %s %s %v", desc, origin, tes, launched)
	}
	// 默认 stage = published、testEnv = false
	key2 := appKey()
	res = e.mustInvoke(t, e.admin, "platform.app.create", map[string]any{"key": key2, "name": "空白"})
	if res["testEnvStatus"] != "none" {
		t.Fatalf("create: %v", res)
	}
	r = lc.reqs[len(lc.reqs)-1]
	if r.Stage != "published" || r.TestEnv || r.Template != "" {
		t.Fatalf("默认请求: %+v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.app WHERE key = $1 AND origin = 'blank' AND test_env_status = 'none'`, key2); n != 1 {
		t.Fatal("空白应用 origin = blank")
	}
	e.mustInvoke(t, e.admin, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "published", "testEnv": true})
	if r = lc.reqs[len(lc.reqs)-1]; !r.TestEnv {
		t.Fatalf("显式 testEnv: %+v", r)
	}
	// description ≤ 2000 字符
	_, err := e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "description": strings.Repeat("长", 2001)})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "beta"})
	wantCode(t, err, contract.CodeInvalidInput)
}

// app.max_unlaunched_per_user（默认 5）：第 6 个构建中应用返回 conflict；已上线、已删除的不计；platform_admin 不受限（第 6.20.8 节）。
func TestAppCreateUnlaunchedLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	lc := &recLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	u, p := e.seedCreator(t)
	var keys []string
	for i := 0; i < 5; i++ {
		k := appKey()
		keys = append(keys, k)
		e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": k, "name": "x", "stage": "draft"})
	}
	_, err := e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	wantCode(t, err, contract.CodeConflict)
	if !strings.Contains(asErr(t, err).Message, "构建中的应用过多") {
		t.Fatalf("消息: %s", asErr(t, err).Message)
	}
	// stage = published 新建的应用在创建完成前同样是构建中（launched_at 为空），也计入
	_, err = e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x"})
	wantCode(t, err, contract.CodeConflict)
	// 一个上线、一个丢弃后可以再建
	e.exec(t, `UPDATE platform.app SET launched_at = now() WHERE key = $1`, keys[0])
	e.exec(t, `UPDATE platform.app SET status = 'deleted' WHERE key = $1`, keys[1])
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	_, err = e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	wantCode(t, err, contract.CodeConflict)
	// 平台设置覆盖
	e.mustInvoke(t, e.admin, "platform.settings.update", map[string]any{"key": "app.max_unlaunched_per_user", "value": 6})
	t.Cleanup(func() { e.exec(t, `DELETE FROM platform.setting WHERE key = 'app.max_unlaunched_per_user'`) })
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	_, err = e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": "app.max_unlaunched_per_user", "value": 0})
	wantCode(t, err, contract.CodeValidationFailed)
	// platform_admin 不受限
	for i := 0; i < 7; i++ {
		e.mustInvoke(t, e.admin, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "stage": "draft"})
	}
	if n := e.count(t, `SELECT count(*) FROM platform.app WHERE created_by = $1 AND launched_at IS NULL AND status NOT IN ('deleting', 'deleted')`, u); n != 6 {
		t.Fatalf("构建中 = %d", n)
	}
}

// platform.app.discard：创建者本人或 platform_admin；已上线 conflict；构建中应用直接进入删除，无需人工确认（第 6.20.8 节、ADR-029）。
func TestAppDiscard(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	lc := &recLifecycle{}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = lc })
	spec, _ := e.svc.Spec("platform.app.discard")
	// ADR-029：丢弃从未上线的应用与创建对等，medium、无需人工确认、不要求重新认证。
	if spec.Risk != contract.RiskMedium || spec.Confirm != contract.ConfirmNone || spec.Reauth {
		t.Fatalf("discard 应为 medium、无需人工确认、不要求重新认证: %v %v %v", spec.Risk, spec.Confirm, spec.Reauth)
	}
	_, p := e.seedCreator(t)
	_, other := e.seedCreator(t)
	key := appKey()
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": key, "name": "x", "stage": "draft"})
	e.exec(t, `UPDATE platform.app SET status = 'active' WHERE key = $1`, key)

	_, err := e.invoke(t, other, "platform.app.discard", map[string]any{"key": key})
	wantCode(t, err, contract.CodeNotFound) // 不泄露他人应用
	res := e.mustInvoke(t, p, "platform.app.discard", map[string]any{"key": key})
	if res["status"] != "deleting" || res["jobId"] == nil || res["key"] != key {
		t.Fatalf("discard: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE kind = 'app.delete' AND app_key = $1`, key); n != 1 {
		t.Fatal("应入队删除任务")
	}
	_, err = e.invoke(t, p, "platform.app.discard", map[string]any{"key": key})
	wantCode(t, err, contract.CodeValidationFailed) // 已在删除中

	// 已上线：conflict
	launched := appKey()
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": launched, "name": "x"})
	e.exec(t, `UPDATE platform.app SET status = 'active', launched_at = now() WHERE key = $1`, launched)
	_, err = e.invoke(t, p, "platform.app.discard", map[string]any{"key": launched})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, e.admin, "platform.app.discard", map[string]any{"key": launched})
	wantCode(t, err, contract.CodeConflict)

	// platform_admin 可以丢弃他人的构建中应用；provisioning 也可丢弃
	k3 := appKey()
	e.mustInvoke(t, other, "platform.app.create", map[string]any{"key": k3, "name": "x", "stage": "draft"})
	if r := e.mustInvoke(t, e.admin, "platform.app.discard", map[string]any{"key": k3}); r["status"] != "deleting" {
		t.Fatalf("admin discard: %v", r)
	}
	_, err = e.invoke(t, p, "platform.app.discard", map[string]any{"key": appKey()})
	wantCode(t, err, contract.CodeNotFound)
	// key 不可复用（Q13）
	_, err = e.invoke(t, p, "platform.app.create", map[string]any{"key": key, "name": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
}

// testEnvRoles 是测试用的 AppRoles：正式版读 role_binding，测试环境（"<key>@test"）取内存表。
type testEnvRoles struct {
	sqlAppRoles
	test map[string]map[uuid.UUID][]string
}

func (r testEnvRoles) AppRoleIDs(ctx context.Context, app string, user uuid.UUID) ([]string, error) {
	if key, env := store.SplitAppRef(app); env.IsTest() {
		return r.test[key][user], nil
	}
	return r.sqlAppRoles.AppRoleIDs(ctx, app, user)
}

type fakeBranding struct{ *fakeAppInfo }

func (fakeBranding) Branding(app string, draft bool) (AppBrandingInfo, bool) {
	if app == "nobrand" {
		return AppBrandingInfo{}, false
	}
	title := "正式版标题"
	if draft {
		title = "草稿标题"
	}
	return AppBrandingInfo{Title: title, Icon: "wallet", PrimaryColor: "#1A7F4B"}, true
}

// platform.app.list / get v2：新字段、myAccess、branding、构建中应用的可见性（第 8.11 节、第 10.13 节）。
func TestAppListV2(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	roles := testEnvRoles{test: map[string]map[uuid.UUID][]string{}}
	e := newTestEnv(t, func(d *Deps) {
		d.Lifecycle = &recLifecycle{}
		roles.sqlAppRoles = sqlAppRoles{d.DB}
		d.Roles = roles
		d.Apps = fakeBranding{&fakeAppInfo{}}
	})
	builder, bp := e.seedCreator(t)
	tester := e.seedUser(t, uniq("tester"))
	user := e.seedUser(t, uniq("user"))

	building := uniq("bld")
	e.createNamedApp(t, building)
	e.exec(t, `UPDATE platform.app SET created_by = $2, launched_at = NULL, description = '需求', origin = 'template:crm', test_env_status = 'ready' WHERE key = $1`,
		building, builder)
	e.bindAppRole(t, building, "rol_admin", "user", builder, false)
	e.bindAppRole(t, building, "rol_sales", "user", user, false) // 正式版非管理员角色：构建中不可见
	roles.test[building] = map[uuid.UUID][]string{tester: {"rol_sales"}}

	live := uniq("live")
	e.createNamedApp(t, live)
	e.exec(t, `UPDATE platform.app SET launched_at = now() WHERE key = $1`, live)
	e.bindAppRole(t, live, "rol_sales", "user", user, false)

	keysOf := func(p *contract.Principal) map[string]map[string]any {
		res := e.mustInvoke(t, p, "platform.app.list", map[string]any{})
		out := map[string]map[string]any{}
		for _, it := range res["items"].([]any) {
			m := it.(map[string]any)
			out[m["key"].(string)] = m
		}
		return out
	}
	b := keysOf(bp)
	if _, ok := b[building]; !ok {
		t.Fatal("构建者应看到自己的构建中应用")
	}
	if _, ok := b[live]; ok {
		t.Fatal("构建者不应看到他人应用")
	}
	it := b[building]
	if it["description"] != "需求" || it["origin"] != "template:crm" || it["testEnvStatus"] != "ready" || it["launchedAt"] != nil {
		t.Fatalf("字段: %v", it)
	}
	acc := it["myAccess"].(map[string]any)
	if acc["prod"] != true || acc["admin"] != true || acc["test"] != true {
		t.Fatalf("myAccess（管理员隐式拥有测试版）: %v", acc)
	}
	br := it["branding"].(map[string]any)
	if br["title"] != "草稿标题" || br["primaryColor"] != "#1A7F4B" || br["icon"] != "wallet" {
		t.Fatalf("构建中应用的 branding 取草稿: %v", br)
	}

	tl := keysOf(principal(tester))
	if _, ok := tl[building]; !ok {
		t.Fatal("测试环境成员应看到构建中应用")
	}
	acc = tl[building]["myAccess"].(map[string]any)
	if acc["prod"] != false || acc["admin"] != false || acc["test"] != true {
		t.Fatalf("测试成员 myAccess: %v", acc)
	}

	ul := keysOf(principal(user))
	if _, ok := ul[building]; ok {
		t.Fatal("构建中应用不应对正式版非管理员返回")
	}
	if _, ok := ul[live]; !ok {
		t.Fatal("已上线应用对有角色的用户可见")
	}
	acc = ul[live]["myAccess"].(map[string]any)
	if acc["prod"] != true || acc["admin"] != false || acc["test"] != false {
		t.Fatalf("myAccess: %v", acc)
	}
	if ul[live]["launchedAt"] == nil || ul[live]["branding"].(map[string]any)["title"] != "正式版标题" {
		t.Fatalf("已上线: %v", ul[live])
	}

	// get 同样的可见性
	if r := e.mustInvoke(t, principal(tester), "platform.app.get", map[string]any{"key": building}); r["key"] != building {
		t.Fatalf("get: %v", r)
	}
	_, err := e.invoke(t, principal(user), "platform.app.get", map[string]any{"key": building})
	wantCode(t, err, contract.CodeNotFound)
	// 创建者在创建完成前（provisioning，尚未绑定 rol_admin）就能读到自己的应用（向导轮询 platform.app.get）
	prov := uniq("prov")
	e.mustInvoke(t, bp, "platform.app.create", map[string]any{"key": prov, "name": "x", "stage": "draft"})
	if r := e.mustInvoke(t, bp, "platform.app.get", map[string]any{"key": prov}); r["status"] != "provisioning" {
		t.Fatalf("创建者读取 provisioning 应用: %v", r)
	}
	if _, ok := keysOf(bp)[prov]; !ok {
		t.Fatal("创建者的列表应包含创建中的应用")
	}
	_, err = e.invoke(t, principal(tester), "platform.app.get", map[string]any{"key": prov})
	wantCode(t, err, contract.CodeNotFound)
	e.exec(t, `UPDATE platform.app SET status = 'deleted' WHERE key = $1`, prov)
	_, err = e.invoke(t, bp, "platform.app.get", map[string]any{"key": prov})
	wantCode(t, err, contract.CodeNotFound)
	// 平台管理员看到全部，myAccess 按实际角色
	a := keysOf(e.admin)
	if a[building] == nil || a[building]["myAccess"].(map[string]any)["admin"] != false {
		t.Fatalf("admin: %v", a[building])
	}
	// 快照不可用时 branding 取默认值
	nb := "nobrand"
	if e.count(t, `SELECT count(*) FROM platform.app WHERE key = $1`, nb) == 0 {
		e.createNamedApp(t, nb)
	}
	r := e.mustInvoke(t, e.admin, "platform.app.get", map[string]any{"key": nb})
	if br := r["branding"].(map[string]any); br["title"] != nb || br["primaryColor"] != DefaultPrimaryColor {
		t.Fatalf("默认 branding: %v", br)
	}
}
