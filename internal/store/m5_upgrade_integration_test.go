package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// M4 结构（迁移至 0010_im_identity）升级到 M5（0011_calendar、0012_todo_notify、0013_company_scope）：
// 已有的部门、用户组、应用与平台角色绑定保留并取新列默认值；内置日历 default / always 就绪；新表可由运行角色读写；
// 升级后再次执行无新迁移，启动检查通过。应用系统表 sla_clock 的补齐见 cmd/zeokeel TestUpgrade。
func TestUpgradeFromM4ToM5(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	m4 := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "im_identity" })
	if m4 < 0 || all[m4].Version != 10 {
		t.Fatalf("迁移列表 %v", all)
	}
	opts := testBootstrapOptions()
	opts.Migrations = all[:m4+1]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)

	// M4 时期已有的数据：部门、用户组、应用；引导时已有平台管理员的角色绑定
	dept, group, app := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO platform.department (id, name, status) VALUES ($1, '华东区', 'active')`, []any{dept}},
		{`INSERT INTO platform.groups (id, name) VALUES ($1, '值班组')`, []any{group}},
		{`INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, 'm4old', '旧应用', 'active', $2, now())`, []any{app, res.AdminUserID}},
	} {
		if _, err := sdb.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(q.sql, err)
		}
	}
	var bindings int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.role_binding`).Scan(&bindings); err != nil || bindings == 0 {
		t.Fatalf("引导后应有平台管理员绑定：%d %v", bindings, err)
	}

	done, err := UpgradePlatform(ctx, admin, all)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range done {
		names = append(names, m.Name)
	}
	// 0011–0016 固定；0017 起（MV3 第二轮：会话执行串行、计费计量、浏览器设备、任务来源标记等）按迁移清单依次执行。
	want := []string{"calendar", "todo_notify", "company_scope", "billing", "agent_platform", "pending_confirmation_agent_result"}
	for _, m := range all {
		if m.Version >= 17 {
			want = append(want, m.Name)
		}
	}
	if !slices.Equal(names, want) || !slices.Contains(names, "agent_session_executing") || !slices.Contains(names, "agent_source_taint") {
		t.Fatalf("升级应依次执行 0011 起的全部迁移：%v，want %v", names, want)
	}

	var isCompany bool
	var info *string
	if err := sdb.QueryRow(ctx, `SELECT is_company, company_info::text FROM platform.department WHERE id = $1`, dept).Scan(&isCompany, &info); err != nil ||
		isCompany || info != nil {
		t.Fatalf("已有部门保留且不是公司：%v %v %v", isCompany, info, err)
	}
	var owner, company *uuid.UUID
	if err := sdb.QueryRow(ctx, `SELECT owner_dept_id FROM platform.groups WHERE id = $1`, group).Scan(&owner); err != nil || owner != nil {
		t.Fatalf("已有用户组保留，归属部门为空：%v %v", owner, err)
	}
	if err := sdb.QueryRow(ctx, `SELECT company_id FROM platform.app WHERE id = $1`, app).Scan(&company); err != nil || company != nil {
		t.Fatalf("已有应用保留，所属公司为空：%v %v", company, err)
	}
	var after, scoped int
	if err := sdb.QueryRow(ctx, `SELECT count(*), count(scope_dept_id) FROM platform.role_binding`).Scan(&after, &scoped); err != nil ||
		after != bindings || scoped != 0 {
		t.Fatalf("已有平台角色绑定保留且没有管理范围：%d/%d %d %v", after, bindings, scoped, err)
	}
	if got := queryStrings(t, sdb, `SELECT name FROM platform.calendar WHERE builtin ORDER BY name`); !slices.Equal(got, []string{"always", "default"}) {
		t.Fatalf("内置日历：%v", got)
	}
	var ok bool
	if err := sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', 'platform.calendar', 'SELECT,INSERT,UPDATE,DELETE')
  AND has_table_privilege('zeokeel_platform_rw', 'platform.calendar_day', 'SELECT,INSERT,UPDATE,DELETE')
  AND has_table_privilege('zeokeel_platform_rw', 'platform.todo', 'SELECT,INSERT,UPDATE,DELETE')
  AND has_table_privilege('zeokeel_platform_rw', 'platform.notify_pref', 'SELECT,INSERT,UPDATE,DELETE')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("运行角色对新表的权限：%v %v", ok, err)
	}

	if again, err := UpgradePlatform(ctx, admin, all); err != nil || len(again) != 0 {
		t.Fatalf("重复升级：%v %v", again, err)
	}
	if err := VerifyStartup(ctx, newPool(t, withUser(t, c.superDSN, RoleRuntime, res.RuntimePassword, c.db)), all); err != nil {
		t.Fatalf("升级后启动检查：%v", err)
	}
}
