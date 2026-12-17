package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 审批人解析的平台 SQL（ADR-072、075）：汇报线、部门负责人、分管领导、岗位、按部门的角色、委托。
func TestOrgDirectorySQL(t *testing.T) {
	dep := sharedDeploy(t) // 复用包内共用部署（同一集群只能初始化一次）
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, dep.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	mig, err := pgxpool.New(ctx, dep.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()
	posCode := "CFO" + runSuffix()
	now := time.Now()
	u := func() uuid.UUID { return uuid.New() }
	emp, m1, m2, m3, gone, sup, cfo, bp1, bp2, dl := u(), u(), u(), u(), u(), u(), u(), u(), u(), u()
	root, east, shanghai := u(), u(), u()
	posCFO := u()
	exec := func(tx pgx.Tx, sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	err = store.InTx(ctx, rt, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		for i, id := range []uuid.UUID{m3, m2, gone, m1, emp, sup, cfo, bp1, bp2, dl} {
			status := "active"
			if id == gone {
				status = "disabled"
			}
			exec(tx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at) VALUES ($1, $2, $2, $3, $4, $4)`,
				id, "org"+id.String()[:8]+string(rune('a'+i)), status, now)
		}
		// 汇报线 emp → m1 → gone（已禁用）→ m2 → m3；职级 m1=3、m2=5、m3=7
		exec(tx, `UPDATE platform.users SET manager_id = $2 WHERE id = $1`, emp, m1)
		exec(tx, `UPDATE platform.users SET manager_id = $2 WHERE id = $1`, m1, gone)
		exec(tx, `UPDATE platform.users SET manager_id = $2 WHERE id = $1`, gone, m2)
		exec(tx, `UPDATE platform.users SET manager_id = $2 WHERE id = $1`, m2, m3)
		exec(tx, `UPDATE platform.users SET level = 3 WHERE id = $1`, m1)
		exec(tx, `UPDATE platform.users SET level = 5 WHERE id = $1`, m2)
		exec(tx, `UPDATE platform.users SET level = 7 WHERE id = $1`, m3)
		// 部门 root ← east ← shanghai；负责人 root=m3、shanghai=m1（east 没有负责人）；east 分管领导 sup
		exec(tx, `INSERT INTO platform.department (id, parent_id, name, leader_id, status) VALUES ($1, NULL, 'root', $2, 'active')`, root, m3)
		exec(tx, `INSERT INTO platform.department (id, parent_id, name, supervisor_id, status) VALUES ($1, $2, 'east', $3, 'active')`, east, root, sup)
		exec(tx, `INSERT INTO platform.department (id, parent_id, name, leader_id, status) VALUES ($1, $2, 'sh', $3, 'active')`, shanghai, east, m1)
		exec(tx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES
($1,$1,0),($2,$2,0),($3,$3,0),($1,$2,1),($2,$3,1),($1,$3,2)`, root, east, shanghai)
		exec(tx, `INSERT INTO platform.position (id, code, name, level, created_at, updated_at) VALUES ($1, $3, '财务总监', 8, $2, $2)`, posCFO, now, posCode)
		exec(tx, `INSERT INTO platform.user_position (user_id, position_id, department_id, is_primary) VALUES ($1, $2, $3, true)`, cfo, posCFO, east)
		exec(tx, `INSERT INTO platform.approval_delegate (id, user_id, delegate_id, starts_at, ends_at, apps, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, ARRAY['crm'], $2, $4)`, u(), m1, dl, now.Add(-time.Hour), now.Add(time.Hour))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d := orgDirectory{db: rt}

	chain, err := d.ManagerChain(ctx, emp, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 3 || chain[0].ID != m1 || chain[0].Level != 3 || chain[1].ID != m2 || chain[2].ID != m3 {
		t.Fatalf("逐级上级（跳过已禁用的人）：%+v", chain)
	}
	if c, _ := d.ManagerChain(ctx, emp, 1); len(c) != 1 {
		t.Fatalf("max：%+v", c)
	}
	ls, err := d.DepartmentLeaders(ctx, shanghai.String(), 5)
	if err != nil || len(ls) != 2 || ls[0].ID != m1 || ls[1].ID != m3 {
		t.Fatalf("逐级部门负责人：%+v %v", ls, err)
	}
	if s, ok, err := d.DepartmentSupervisor(ctx, east.String()); err != nil || !ok || s != sup {
		t.Fatalf("分管领导：%v %v %v", s, ok, err)
	}
	if hs, err := d.PositionHolders(ctx, posCode, "", false); err != nil || len(hs) != 1 || hs[0] != cfo {
		t.Fatalf("岗位：%v %v", hs, err)
	}
	if hs, _ := d.PositionHolders(ctx, posCode, shanghai.String(), false); len(hs) != 0 {
		t.Fatalf("岗位按部门：%v", hs)
	}
	if hs, _ := d.PositionHolders(ctx, posCode, root.String(), true); len(hs) != 1 {
		t.Fatalf("岗位含下级部门：%v", hs)
	}
	if x, ok, err := d.ActiveDelegate(ctx, m1, "crm", now); err != nil || !ok || x != dl {
		t.Fatalf("委托：%v %v %v", x, ok, err)
	}
	if _, ok, _ := d.ActiveDelegate(ctx, m1, "hr", now); ok {
		t.Fatal("委托只对指定应用")
	}
	if _, ok, _ := d.ActiveDelegate(ctx, m1, "crm", now.Add(2*time.Hour)); ok {
		t.Fatal("委托过期")
	}

	// 按部门授予的角色：bp1 授权 east（含下级），bp2 授权 shanghai；查 shanghai 取最近一层 bp2，查 east 取 bp1
	key := uniqueKey("org")
	require.NoError(t, store.CreateAppRoles(ctx, mig, key))
	require.NoError(t, store.CreateAppSchemas(ctx, mig, key))
	require.NoError(t, store.GrantAppPrivileges(ctx, mig, key))
	n, _ := store.AppNamesFor(key)
	if err := store.MigratorTx(ctx, mig, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, key, now)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.InTx(ctx, rt, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		exec(tx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at, scope_dept_id, scope_include_children)
VALUES ('rol_bp', 'user', $1, $1, $3, $4, true), ('rol_bp', 'user', $2, $2, $3, $5, false)`, bp1, bp2, now, east, shanghai)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if ids, err := d.roleInDepartment(ctx, key, "rol_bp", shanghai.String()); err != nil || len(ids) != 1 || ids[0] != bp2 {
		t.Fatalf("最近一层：%v %v", ids, err)
	}
	if ids, _ := d.roleInDepartment(ctx, key, "rol_bp", east.String()); len(ids) != 1 || ids[0] != bp1 {
		t.Fatalf("east：%v", ids)
	}
	if ids, _ := d.roleInDepartment(ctx, key, "rol_bp", root.String()); len(ids) != 0 {
		t.Fatalf("上级部门不被下级的授权覆盖：%v", ids)
	}
}
