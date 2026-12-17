package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// orgDirectory 是 workflow.Directory 中组织审批人与委托的部分（ADR-072、075）：读取 platform 的汇报线、部门、
// 岗位与委托表（zeokeel_platform_rw），按部门授予的角色读取应用 sys.role_binding（应用 rw）。
type orgDirectory struct{ db store.Beginner }

func (d orgDirectory) platform(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, d.db, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true}, fn)
}

// orgUserCols 是 OrgUser 的列：用户 ID、职级、岗位代码（有效岗位，按代码排序）。
const orgUserCols = `u.id, u.level, coalesce((SELECT array_agg(p.code ORDER BY p.code) FROM platform.user_position up
  JOIN platform.position p ON p.id = up.position_id AND p.status = 'active' WHERE up.user_id = u.id), '{}')`

func collectOrgUsers(rows pgx.Rows) ([]workflow.OrgUser, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (workflow.OrgUser, error) {
		var u workflow.OrgUser
		err := r.Scan(&u.ID, &u.Level, &u.Positions)
		return u, err
	})
}

// ManagerChain 沿 users.manager_id 逐级向上（最多 50 跳，成环时停止），跳过已禁用的人，返回前 max 个有效上级。
func (d orgDirectory) ManagerChain(ctx context.Context, user uuid.UUID, max int) ([]workflow.OrgUser, error) {
	var out []workflow.OrgUser
	err := d.platform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH RECURSIVE chain(id, depth, path) AS (
  SELECT manager_id, 1, ARRAY[id] FROM platform.users WHERE id = $1 AND manager_id IS NOT NULL
  UNION ALL
  SELECT u.manager_id, c.depth + 1, c.path || u.id FROM chain c JOIN platform.users u ON u.id = c.id
   WHERE u.manager_id IS NOT NULL AND NOT u.manager_id = ANY(c.path || u.id) AND c.depth < 50)
SELECT `+orgUserCols+` FROM chain c JOIN platform.users u ON u.id = c.id
 WHERE u.status = 'active' ORDER BY c.depth LIMIT $2`, user, max)
		if err != nil {
			return err
		}
		out, err = collectOrgUsers(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取汇报线: %w", err)
	}
	return out, nil
}

// DepartmentLeaders 从部门起逐级向上取负责人（本部门在前）；没有负责人或负责人已禁用的部门跳过，同一人只出现一次。
func (d orgDirectory) DepartmentLeaders(ctx context.Context, dept string, max int) ([]workflow.OrgUser, error) {
	id, err := uuid.Parse(dept)
	if err != nil {
		return nil, nil
	}
	var out []workflow.OrgUser
	err = d.platform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+orgUserCols+` FROM (
  SELECT DISTINCT ON (d.leader_id) d.leader_id, dc.depth FROM platform.department_closure dc
    JOIN platform.department d ON d.id = dc.ancestor_id
   WHERE dc.descendant_id = $1 AND d.leader_id IS NOT NULL ORDER BY d.leader_id, dc.depth) l
  JOIN platform.users u ON u.id = l.leader_id
 WHERE u.status = 'active' ORDER BY l.depth LIMIT $2`, id, max)
		if err != nil {
			return err
		}
		out, err = collectOrgUsers(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取部门负责人: %w", err)
	}
	return out, nil
}

// DepartmentSupervisor 返回部门的分管领导（已禁用时视为没有）。
func (d orgDirectory) DepartmentSupervisor(ctx context.Context, dept string) (uuid.UUID, bool, error) {
	id, err := uuid.Parse(dept)
	if err != nil {
		return uuid.Nil, false, nil
	}
	var out *uuid.UUID
	err = d.platform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT u.id FROM platform.department d JOIN platform.users u ON u.id = d.supervisor_id
 WHERE d.id = $1 AND u.status = 'active'`, id).Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || out == nil {
		return uuid.Nil, false, err
	}
	return *out, true, nil
}

// PositionHolders 返回担任有效岗位 code 的有效用户；dept 非空时只取在该部门（includeChildren 含下级部门）任职的。
func (d orgDirectory) PositionHolders(ctx context.Context, code, dept string, includeChildren bool) ([]uuid.UUID, error) {
	var deptID *uuid.UUID
	if dept != "" {
		id, err := uuid.Parse(dept)
		if err != nil {
			return nil, nil
		}
		deptID = &id
	}
	var out []uuid.UUID
	err := d.platform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM platform.user_position up
  JOIN platform.position p ON p.id = up.position_id AND p.status = 'active'
  JOIN platform.users u ON u.id = up.user_id AND u.status = 'active'
 WHERE p.code = $1 AND ($2::uuid IS NULL OR up.department_id = $2 OR ($3 AND up.department_id IN
   (SELECT descendant_id FROM platform.department_closure WHERE ancestor_id = $2)))
 ORDER BY u.id`, code, deptID, includeChildren)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取岗位 %s: %w", code, err)
	}
	return out, nil
}

// roleInDepartment 返回按部门授予的角色 roleID 中、授权范围覆盖 dept 的成员：从 dept 向上找，取最近的一层（ADR-071、072）。
// 绑定的主体为用户、用户组或部门时展开为用户（与 RoleMembers 一致）。
func (d orgDirectory) roleInDepartment(ctx context.Context, app, roleID, dept string) ([]uuid.UUID, error) {
	id, err := uuid.Parse(dept)
	if err != nil {
		return nil, nil
	}
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	err = store.InTx(ctx, d.db, store.TxOptions{Role: n.RWRole, Session: store.SystemSession(""), ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		sys := pgx.Identifier{n.SysSchema}.Sanitize()
		rows, err := tx.Query(ctx, `WITH b AS (
  SELECT rb.subject_type, rb.subject_id, rb.include_sub_departments, dc.depth FROM `+sys+`.role_binding rb
    JOIN platform.department_closure dc ON dc.ancestor_id = rb.scope_dept_id AND dc.descendant_id = $2
   WHERE rb.role_id = $1 AND rb.scope_dept_id IS NOT NULL AND (dc.depth = 0 OR rb.scope_include_children)),
near AS (SELECT * FROM b WHERE depth = (SELECT min(depth) FROM b))
SELECT DISTINCT x.id FROM (
  SELECT subject_id AS id FROM near WHERE subject_type = 'user'
  UNION SELECT gm.user_id FROM near JOIN platform.group_member gm ON gm.group_id = near.subject_id WHERE near.subject_type = 'group'
  UNION SELECT ud.user_id FROM near JOIN platform.user_department ud ON ud.dept_id = near.subject_id
   WHERE near.subject_type = 'department' AND NOT near.include_sub_departments
  UNION SELECT ud.user_id FROM near JOIN platform.department_closure c ON c.ancestor_id = near.subject_id
    JOIN platform.user_department ud ON ud.dept_id = c.descendant_id
   WHERE near.subject_type = 'department' AND near.include_sub_departments) x
 ORDER BY x.id`, roleID, id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取按部门授予的角色: %w", err)
	}
	return out, nil
}

// ActiveDelegate 返回用户在 at 时对应用 app 有效的委托（多条时取最近设置的一条）；受托人已禁用时视为没有委托。
func (d orgDirectory) ActiveDelegate(ctx context.Context, user uuid.UUID, app string, at time.Time) (uuid.UUID, bool, error) {
	var out *uuid.UUID
	err := d.platform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT a.delegate_id FROM platform.approval_delegate a JOIN platform.users u ON u.id = a.delegate_id AND u.status = 'active'
 WHERE a.user_id = $1 AND a.starts_at <= $3 AND a.ends_at > $3 AND (a.apps IS NULL OR $2 = ANY(a.apps))
 ORDER BY a.created_at DESC LIMIT 1`, user, app, at).Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || out == nil {
		return uuid.Nil, false, err
	}
	return *out, true, nil
}

// ---- wfDirectory 的组织方法 ----

func (d wfDirectory) org() orgDirectory { return orgDirectory{db: d.w.pools.Runtime} }

func (d wfDirectory) ManagerChain(ctx context.Context, user uuid.UUID, max int) ([]workflow.OrgUser, error) {
	return d.org().ManagerChain(ctx, user, max)
}

func (d wfDirectory) DepartmentLeaders(ctx context.Context, dept string, max int) ([]workflow.OrgUser, error) {
	return d.org().DepartmentLeaders(ctx, dept, max)
}

func (d wfDirectory) DepartmentSupervisor(ctx context.Context, dept string) (uuid.UUID, bool, error) {
	return d.org().DepartmentSupervisor(ctx, dept)
}

func (d wfDirectory) PositionHolders(ctx context.Context, code, dept string, includeChildren bool) ([]uuid.UUID, error) {
	return d.org().PositionHolders(ctx, code, dept, includeChildren)
}

// RoleInDepartment 按角色名取稳定 ID 后查询；角色不存在时为空。
func (d wfDirectory) RoleInDepartment(ctx context.Context, app, role, dept string) ([]uuid.UUID, error) {
	p, ok := d.w.policy(app)
	if !ok {
		return nil, nil
	}
	rid, ok := p.RoleIDByName(role)
	if !ok {
		return nil, nil
	}
	return d.org().roleInDepartment(ctx, app, rid, dept)
}

func (d wfDirectory) ActiveDelegate(ctx context.Context, user uuid.UUID, app string, at time.Time) (uuid.UUID, bool, error) {
	return d.org().ActiveDelegate(ctx, user, app, at)
}
