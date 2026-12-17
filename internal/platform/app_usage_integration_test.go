package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fakeUsageModel 是测试用的应用模型（对象与角色显示名）。
type fakeUsageModel struct{}

func (fakeUsageModel) MCPSettings(string) (string, contract.ConfirmPolicy, bool) {
	return "", "", false
}
func (fakeUsageModel) RoleID(string, string) (string, bool) { return "", false }

func (fakeUsageModel) UsageModel(app string) (AppUsageModelInfo, bool) {
	return AppUsageModelInfo{
		Objects: []AppUsageObject{{Name: "customer", Title: "客户"}, {Name: "deal", Title: "商机"}},
		Roles:   []AppUsageRole{{ID: "rol_sales", Name: "sales", Title: "销售"}},
	}, true
}

// 应用运营视图（ADR-291）：活跃用户、角色人数、卡住的审批、数据增长、助理调用与失败率、最近错误；按角色裁剪分区。
func TestAppUsage(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, func(d *Deps) { d.Apps = fakeUsageModel{}; d.Location = time.UTC })
	app := e.newAppWithSysTables(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// 过去 31 天的调用日志分区（测试库只预建当天起）
	err := store.MigratorTx(ctx, e.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		return store.EnsureDailyPartitions(ctx, tx, store.PlatformSchema, "call_log", now.AddDate(0, 0, -31), 32)
	})
	if err != nil {
		t.Fatal(err)
	}

	owner, biz, dev, outsider := e.seedUser(t, uniq("own")), e.seedUser(t, uniq("biz")), e.seedUser(t, uniq("dev")), e.seedUser(t, uniq("out"))
	u1, u2, u3 := e.seedUser(t, uniq("u")), e.seedUser(t, uniq("u")), e.seedUser(t, uniq("u"))
	e.bindAppRole(t, app, store.RoleAdminID, "user", owner, false)
	e.bindAppRole(t, app, store.RoleBizAdminID, "user", biz, false)
	e.bindAppRole(t, app, store.RoleDeveloperID, "user", dev, false)
	grp := e.seedGroup(t, uniq("销售组"), u1, u2)
	e.bindAppRole(t, app, "rol_sales", "group", grp, false)
	e.bindAppRole(t, app, "rol_sales", "user", u1, false) // 重复授予只算一人

	logCall := func(user uuid.UUID, ch contract.Channel, a, capID, outcome, code string, at time.Time) {
		e.exec(t, `INSERT INTO platform.call_log (id, at, user_id, client_id, channel, app_key, capability_id, outcome, error_code, duration_ms, env)
VALUES ($1, $2, $3, 'c', $4, $5, $6, $7, nullif($8, ''), 5, 'prod')`, uuid.New(), at, user, string(ch), a, capID, outcome, code)
	}
	day := 24 * time.Hour
	logCall(u1, contract.ChannelUI, app, app+".customer.query", "ok", "", now.Add(-time.Hour))
	logCall(u1, contract.ChannelUI, app, app+".customer.create", "ok", "", now.Add(-2*day))
	logCall(u2, contract.ChannelUI, app, app+".customer.query", "ok", "", now.Add(-3*day))
	logCall(u3, contract.ChannelUI, app, app+".customer.query", "ok", "", now.Add(-10*day)) // 上一周
	logCall(u1, contract.ChannelAgent, app, app+".customer.query", "ok", "", now.Add(-time.Hour))
	logCall(u1, contract.ChannelAgent, app, app+".customer.update", "error", "internal", now.Add(-time.Hour))
	logCall(u2, contract.ChannelAssistant, app, app+".deal.query", "ok", "", now.Add(-20*day))
	logCall(u2, contract.ChannelUI, app, app+".customer.update", "error", "validation_failed", now.Add(-2*time.Hour))
	logCall(u2, contract.ChannelUI, app, app+".customer.update", "error", "validation_failed", now.Add(-3*time.Hour))
	logCall(contract.SystemUserID, contract.ChannelWorkflow, app, app+".customer.update", "ok", "", now.Add(-time.Hour)) // 不算活跃
	logCall(outsider, contract.ChannelUI, "other_app", "other_app.x.query", "ok", "", now.Add(-time.Hour))               // 其他应用

	// 审批待办：一条超时、一条未到期；已处理与测试版不算
	todo := func(user uuid.UUID, title string, created time.Time, due *time.Time, status, env string) {
		e.exec(t, `INSERT INTO platform.todo (id, user_id, source, app_key, env, ref_id, title, status, due_at, created_at, updated_at)
VALUES ($1, $2, 'approval', $3, $4, $5, $6, $7, $8, $9, $9)`, uuid.New(), user, app, env, uniq("ref"), title, status, due, created)
	}
	past, future := now.Add(-day), now.Add(day)
	todo(u1, "报销单 #12 审批", now.Add(-5*day), &past, "open", "prod")
	todo(u2, "采购申请审批", now.Add(-time.Hour), &future, "open", "prod")
	todo(u2, "已处理", now.Add(-9*day), nil, "done", "prod")
	todo(u2, "测试版", now.Add(-9*day), nil, "open", "test")

	// 业务表与审计：customer 3 条（统计信息），近 3 天新建 2 条 + 导入 5 条
	names, _ := store.AppNamesFor(app)
	err = store.MigratorTx(ctx, e.env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		tbl := pgx.Identifier{names.Schema, "customer"}.Sanitize()
		for _, s := range []string{`CREATE TABLE ` + tbl + ` (id uuid PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now())`,
			`INSERT INTO ` + tbl + ` (id) SELECT gen_random_uuid() FROM generate_series(1, 3)`, `ANALYZE ` + tbl} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	audit := func(capID string, n int, at time.Time) {
		ids := make([]uuid.UUID, n)
		for i := range ids {
			ids[i] = uuid.New()
		}
		e.execApp(t, app, `INSERT INTO `+pgx.Identifier{names.SysSchema}.Sanitize()+`.audit (id, at, user_id, capability_id, outcome, record_ids)
VALUES ($1, $2, $3, $4, 'ok', $5)`, uuid.New(), at, u1, capID, ids)
	}
	audit(app+".customer.create", 1, now.Add(-2*day))
	audit(app+".customer.create", 1, now.Add(-time.Hour))
	audit(app+".customer.import", 5, now.Add(-20*day))
	audit(app+".customer.update", 1, now.Add(-time.Hour)) // 不算新增

	get := func(p *contract.Principal) (map[string]any, error) {
		res, err := e.invoke(t, p, "platform.app.usage", map[string]any{"app": app})
		if err != nil {
			return nil, err
		}
		return mustJSON(t, res.Value), nil
	}

	full, err := get(principal(owner))
	if err != nil {
		t.Fatal(err)
	}
	if got := full["sections"].([]any); len(got) != 6 {
		t.Fatalf("负责人应看到全部分区: %v", got)
	}
	act := full["activity"].(map[string]any)
	if act["active7"] != float64(2) || act["active30"] != float64(3) || act["prevActive7"] != float64(1) {
		t.Fatalf("活跃用户: %v", act)
	}
	if days := act["daily"].([]any); len(days) != 30 {
		t.Fatalf("每天活跃应有 30 天: %d", len(days))
	}
	roles := map[string]float64{}
	for _, r := range full["roles"].([]any) {
		m := r.(map[string]any)
		roles[m["title"].(string)] = m["members"].(float64)
	}
	if roles["应用负责人"] != 1 || roles["业务管理员"] != 1 || roles["应用开发者"] != 1 || roles["销售"] != 2 {
		t.Fatalf("角色人数: %v", roles)
	}
	ap := full["approvals"].(map[string]any)
	if ap["open"] != float64(2) || ap["overdue"] != float64(1) {
		t.Fatalf("审批: %v", ap)
	}
	oldest := ap["oldest"].([]any)[0].(map[string]any)
	if oldest["title"] != "报销单 #12 审批" || oldest["overdue"] != true || oldest["assignee"] == "" {
		t.Fatalf("最久未处理: %v", oldest)
	}
	data := full["data"].(map[string]any)["objects"].([]any)
	cust := data[0].(map[string]any)
	if cust["name"] != "customer" || cust["title"] != "客户" || cust["total"] != float64(3) || cust["new7"] != float64(2) || cust["new30"] != float64(7) {
		t.Fatalf("数据增长: %v", cust)
	}
	as := full["assistant"].(map[string]any)
	if as["calls30"] != float64(3) || as["failed30"] != float64(1) || as["users30"] != float64(2) {
		t.Fatalf("助理调用: %v", as)
	}
	errs := full["errors"].(map[string]any)
	if errs["count7"] != float64(3) {
		t.Fatalf("最近错误: %v", errs)
	}
	first := errs["items"].([]any)[0].(map[string]any)
	if first["code"] != "validation_failed" || first["count"] != float64(2) || first["kind"] != "user" {
		t.Fatalf("错误按次数排序并分类: %v", first)
	}
	second := errs["items"].([]any)[1].(map[string]any)
	if second["code"] != "internal" || second["kind"] != "system" {
		t.Fatalf("系统问题: %v", second)
	}

	bizOut, err := get(principal(biz))
	if err != nil {
		t.Fatal(err)
	}
	if !sameSections(bizOut, "activity", "roles", "approvals", "data") || bizOut["assistant"] != nil || bizOut["errors"] != nil {
		t.Fatalf("业务管理员只看业务分区: %v", bizOut["sections"])
	}
	devOut, err := get(principal(dev))
	if err != nil {
		t.Fatal(err)
	}
	if !sameSections(devOut, "activity", "assistant", "errors") || devOut["data"] != nil {
		t.Fatalf("开发者只看技术分区: %v", devOut["sections"])
	}
	if _, err := get(e.admin); err != nil {
		t.Fatalf("平台管理员: %v", err)
	}
	_, err = get(principal(outsider))
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, principal(owner), "platform.app.usage", map[string]any{"app": "no_such_app"})
	wantCode(t, err, contract.CodeNotFound)

	e.ensureNamedApp(t, "crm")
	sp, _ := e.svc.Spec("platform.app.usage")
	checkExamples(t, sp, e.admin)
}

func sameSections(m map[string]any, want ...string) bool {
	got := m["sections"].([]any)
	if len(got) != len(want) {
		return false
	}
	for i, w := range want {
		if got[i] != w {
			return false
		}
	}
	return true
}
