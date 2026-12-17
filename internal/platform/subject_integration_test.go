package platform

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// seedDept 直接插入部门及其闭包行（测试准备，不经能力）。
func (e *testEnv) seedDept(t *testing.T, name string, parent *uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, $2, $3, 'active')`, id, parent, name); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth)
SELECT ancestor_id, $1::uuid, depth + 1 FROM platform.department_closure WHERE descendant_id = $2::uuid
UNION ALL SELECT $1::uuid, $1::uuid, 0`, id, parent)
		return err
	})
	return id
}

func (e *testEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
}

func (e *testEnv) seedGroup(t *testing.T, name string, members ...uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.groups (id, name) VALUES ($1, $2)`, id, name)
	for _, m := range members {
		e.exec(t, `INSERT INTO platform.group_member (group_id, user_id) VALUES ($1, $2)`, id, m)
	}
	return id
}

func TestSubjectFromDB(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	admin, err := e.svc.Subject(ctx, e.admin.UserID)
	if err != nil || !admin.Active || !slices.Contains(admin.PlatformRoles, RolePlatformAdmin) || admin.System {
		t.Fatalf("admin: %+v %v", admin, err)
	}
	// 经用户组获得 auditor
	u := e.seedUser(t, uniq("aud"))
	g := e.seedGroup(t, uniq("审计组"), u)
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'group', $1)`, g)
	sub, err := e.svc.Subject(ctx, u)
	if err != nil || !sub.Active || !slices.Equal(sub.PlatformRoles, []string{RoleAuditor}) {
		t.Fatalf("group auditor: %+v %v", sub, err)
	}
	// 停用用户
	e.exec(t, `UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u)
	if sub, _ := e.svc.Subject(ctx, u); sub.Active {
		t.Fatal("停用用户不应 Active")
	}
	if sub, err := e.svc.Subject(ctx, uuid.Must(uuid.NewV7())); err != nil || sub.Active {
		t.Fatalf("不存在的用户: %+v %v", sub, err)
	}
	if sub, _ := e.svc.Subject(ctx, contract.SystemUserID); !sub.System || !sub.Active {
		t.Fatalf("system: %+v", sub)
	}
}

func TestPlatformAuthorizationIntegration(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	a := NewAuthorizer(e.svc)
	user := e.seedUser(t, uniq("u"))
	appAdmin := e.seedUser(t, uniq("aa"))
	app := e.newAppWithSysTables(t)
	e.bindAppRole(t, app, "rol_admin", "user", appAdmin, false)

	check := func(p uuid.UUID, id string, want bool) {
		t.Helper()
		got, err := a.CanInvoke(ctx, principal(p), id)
		if err != nil || got != want {
			t.Errorf("CanInvoke(%s) = %v (%v), want %v", id, got, err, want)
		}
	}
	check(e.admin.UserID, "platform.user.create", true)
	check(user, "platform.user.create", false)
	check(user, "platform.user.me", true)
	check(user, "platform.group.list", false)
	check(appAdmin, "platform.group.list", true)
	check(appAdmin, "platform.group.create", false)
	// 开发者：岗位列表与升级导入可以，用户组不行；业务管理员相反（ADR-229）
	dev := e.seedUser(t, uniq("dev"))
	biz := e.seedUser(t, uniq("biz"))
	e.bindAppRole(t, app, "rol_developer", "user", dev, false)
	e.bindAppRole(t, app, "rol_biz_admin", "user", biz, false)
	check(dev, "platform.position.list", true)
	check(dev, "platform.app.import", true)
	check(dev, "platform.group.list", false)
	check(biz, "platform.group.get", true)
	check(biz, "platform.position.list", false)
	check(biz, "platform.app.import", false)
	check(appAdmin, "platform.template.list", false)
	check(user, "platform.audit.query", false)
	check(contract.SystemUserID, "platform.notification.send", true)
}

// mapAppRoles 是测试用的 AppRoles：按 (应用, 用户) 给出有效角色；missing 中的应用模拟未就绪（系统表不存在）。
type mapAppRoles struct {
	roles   map[string]map[uuid.UUID][]string
	missing map[string]bool
	calls   int
}

func (m *mapAppRoles) AppRoleIDs(_ context.Context, app string, user uuid.UUID) ([]string, error) {
	m.calls++
	if m.missing[app] {
		return nil, fmt.Errorf("读取角色: %w", &pgconn.PgError{Code: pgerrcode.UndefinedTable})
	}
	return m.roles[app][user], nil
}

func TestAnyAppBuiltinRolesUsesInjectedAppRoles(t *testing.T) {
	roles := &mapAppRoles{roles: map[string]map[uuid.UUID][]string{}, missing: map[string]bool{}}
	e := newTestEnv(t, func(d *Deps) { d.Roles = roles })
	ctx := context.Background()
	app := e.newAppWithSysTables(t)
	app2 := e.newAppWithSysTables(t)
	notReady := e.newAppWithSysTables(t)
	roles.missing[notReady] = true
	u := e.seedUser(t, uniq("eu"))
	roles.roles[app] = map[uuid.UUID][]string{u: {"rol_sales"}}
	roles.roles[app2] = map[uuid.UUID][]string{}
	if b, err := e.svc.AnyAppBuiltinRoles(ctx, u); err != nil || b != (AppBuiltinRoles{}) {
		t.Fatalf("只有业务角色: %+v %v", b, err)
	}
	if roles.calls == 0 {
		t.Fatal("应通过注入的 AppRoles 读取有效角色")
	}
	roles.roles[app][u] = []string{"rol_admin", "rol_sales"}
	roles.roles[app2][u] = []string{"rol_biz_admin"}
	if b, err := e.svc.AnyAppBuiltinRoles(ctx, u); err != nil || b != (AppBuiltinRoles{Owner: true, BizAdmin: true}) {
		t.Fatalf("负责人 + 业务管理员: %+v %v", b, err)
	}
	roles.roles[app][u] = []string{"rol_developer"}
	roles.roles[app2][u] = nil
	if b, err := e.svc.AnyAppBuiltinRoles(ctx, u); err != nil || b != (AppBuiltinRoles{Developer: true}) {
		t.Fatalf("开发者: %+v %v", b, err)
	}
}

func TestAppRolesRequired(t *testing.T) {
	e := newTestEnv(t, func(d *Deps) { d.Roles = nil })
	_, err := e.svc.AnyAppBuiltinRoles(context.Background(), e.admin.UserID)
	wantCode(t, err, contract.CodeUnavailable)
}
