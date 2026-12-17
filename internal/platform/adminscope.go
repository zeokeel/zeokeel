package platform

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 分级管理员 org_admin（第 9.7 节，ADR-096）：管理范围 = 绑定的部门及其全部下级部门（多个绑定取并集）。
// handler 在入口调用 adminScope：platform_admin 得到 nil（全局），org_admin 得到范围；越界返回 forbidden。

// orgScope 是分级管理员的管理范围；nil 表示全局（platform_admin）。
type orgScope struct {
	roots []uuid.UUID        // 绑定的范围部门（范围根）
	depts map[uuid.UUID]bool // 范围内的全部部门（含根）
}

// errOutOfScope 是越界操作的错误。
func errOutOfScope() *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "超出你的管理范围")
	e.Hint = "分级管理员只能管理所辖部门及其下级部门中的人员、部门与用户组"
	return e
}

// has 报告部门在范围内。
func (sc *orgScope) has(d uuid.UUID) bool { return sc == nil || sc.depts[d] }

// below 报告部门是范围的严格下级（在范围内且不是范围根）：分级管理员不能修改范围根，只能向下逐级授权。
func (sc *orgScope) below(d uuid.UUID) bool {
	return sc == nil || (sc.depts[d] && !slices.Contains(sc.roots, d))
}

// ids 返回范围内的全部部门 ID。
func (sc *orgScope) ids() []uuid.UUID {
	out := make([]uuid.UUID, 0, len(sc.depts))
	for d := range sc.depts {
		out = append(out, d)
	}
	return out
}

// checkDepts 校验部门全部在范围内且至少一个（分级管理员管理的人员必须落在范围内的部门中）。
func (sc *orgScope) checkDepts(ds []uuid.UUID) error {
	if sc == nil {
		return nil
	}
	if len(ds) == 0 {
		return errOutOfScope()
	}
	for _, d := range ds {
		if !sc.depts[d] {
			return errOutOfScope()
		}
	}
	return nil
}

// adminScope 返回调用者的管理范围：只是分级管理员（不是 platform_admin）时返回其范围，否则返回 nil（不限）。
// 能力级授权已由 Authorizer 完成（第 8.11 节），这里只收窄分级管理员的范围。
func adminScope(ctx context.Context, tx pgx.Tx, c *contract.Call) (*orgScope, error) {
	if c.Principal == nil {
		return nil, nil
	}
	sc, _, err := loadAdminScope(ctx, tx, c.Principal.UserID)
	return sc, err
}

// loadAdminScope 读取用户的管理范围：admin 为 true 表示 platform_admin；不是 org_admin 时 sc 为 nil。
func loadAdminScope(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (sc *orgScope, admin bool, err error) {
	roles, err := platformRoles(ctx, tx, userID)
	if err != nil {
		return nil, false, err
	}
	if slices.Contains(roles, RolePlatformAdmin) {
		return nil, true, nil
	}
	if !slices.Contains(roles, RoleOrgAdmin) {
		return nil, false, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT rb.scope_dept_id FROM platform.role_binding rb
WHERE rb.role = 'org_admin' AND rb.scope_dept_id IS NOT NULL
  AND ((rb.subject_type = 'user' AND rb.subject_id = $1)
    OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1)))`, userID)
	if err != nil {
		return nil, false, fmt.Errorf("读取管理范围: %w", err)
	}
	roots, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(roots) == 0 {
		return nil, false, err
	}
	rows, err = tx.Query(ctx, `SELECT DISTINCT descendant_id FROM platform.department_closure WHERE ancestor_id = ANY($1)`, roots)
	if err != nil {
		return nil, false, fmt.Errorf("展开管理范围: %w", err)
	}
	ds, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, false, err
	}
	sc = &orgScope{roots: roots, depts: map[uuid.UUID]bool{}}
	for _, d := range append(ds, roots...) {
		sc.depts[d] = true
	}
	return sc, false, nil
}

// userDeptIDs 返回用户所属部门（含兼职）。
func userDeptIDs(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT dept_id FROM platform.user_department WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// checkUserVisible 校验用户在范围内（全部部门都在范围内，且至少一个）：用于读取。
func (sc *orgScope) checkUserVisible(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if sc == nil {
		return nil
	}
	ds, err := userDeptIDs(ctx, tx, userID)
	if err != nil {
		return err
	}
	return sc.checkDepts(ds)
}

// checkUserManaged 校验用户可由分级管理员修改：在范围内，且不持有 org_admin 以外的平台角色、
// 其 org_admin 范围都是调用者范围的严格下级（不能修改平台管理员、审计员或同级、上级的分级管理员，也不能修改自己）。
func (sc *orgScope) checkUserManaged(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if sc == nil {
		return nil
	}
	if err := sc.checkUserVisible(ctx, tx, userID); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT rb.role, rb.scope_dept_id FROM platform.role_binding rb
WHERE (rb.subject_type = 'user' AND rb.subject_id = $1)
   OR (rb.subject_type = 'group' AND rb.subject_id IN (SELECT group_id FROM platform.group_member WHERE user_id = $1))`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var scope *uuid.UUID
		if err := rows.Scan(&role, &scope); err != nil {
			return err
		}
		if role != RoleOrgAdmin || scope == nil || !sc.below(*scope) {
			return errOutOfScope()
		}
	}
	return rows.Err()
}

// checkDeptManaged 校验部门可由分级管理员修改：严格下级（范围根本身由上级管理员维护）。
func (sc *orgScope) checkDeptManaged(id uuid.UUID) error {
	if !sc.below(id) {
		return errOutOfScope()
	}
	return nil
}

// checkGroupManaged 校验用户组可由分级管理员管理：归属部门在范围内，且该组没有任何平台角色绑定
// （否则向组内加人等于授予平台角色）。用户组不存在时返回 not_found。
func (sc *orgScope) checkGroupManaged(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if sc == nil {
		return nil
	}
	var owner *uuid.UUID
	var bound bool
	err := tx.QueryRow(ctx, `SELECT g.owner_dept_id, EXISTS (SELECT 1 FROM platform.role_binding rb WHERE rb.subject_type = 'group' AND rb.subject_id = g.id)
FROM platform.groups g WHERE g.id = $1`, id).Scan(&owner, &bound)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("用户组")
	}
	if err != nil {
		return err
	}
	if owner == nil || !sc.has(*owner) || bound {
		return errOutOfScope()
	}
	return nil
}

// scopeUserFilter 返回 "用户 u 在范围内" 的 SQL 条件（参数为范围部门数组 $n）：至少一个部门且全部部门在范围内。
func scopeUserFilter(col string, n int) string {
	return fmt.Sprintf(`(EXISTS (SELECT 1 FROM platform.user_department ud WHERE ud.user_id = %[1]s)
 AND NOT EXISTS (SELECT 1 FROM platform.user_department ud WHERE ud.user_id = %[1]s AND NOT (ud.dept_id = ANY($%[2]d::uuid[]))))`, col, n)
}
