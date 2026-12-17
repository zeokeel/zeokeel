package platform

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 分发匹配 SQL ----

// skillGrantPredicateSQL 是「授权 g 匹配用户 userExpr」的 SQL 条件（第 20.4.4 节，多主体取并集）：
// 直接授予用户、用户所在用户组、用户所在部门（含 include_sub_departments 时的祖先部门）。
func skillGrantPredicateSQL(userExpr string) string {
	return fmt.Sprintf(`((g.subject_type = 'user' AND g.subject_id = %[1]s)
  OR (g.subject_type = 'group' AND g.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = %[1]s))
  OR (g.subject_type = 'department' AND (
    g.subject_id IN (SELECT ud.dept_id FROM platform.user_department ud WHERE ud.user_id = %[1]s)
    OR (g.include_sub_departments AND g.subject_id IN (
      SELECT dc.ancestor_id FROM platform.department_closure dc
      JOIN platform.user_department ud ON ud.dept_id = dc.descendant_id
      WHERE ud.user_id = %[1]s)))))`, userExpr)
}

// skillGrantMatchSQL 是「skillExpr 已分发给 userExpr（存在有效 grant）」的 SQL 条件。
func skillGrantMatchSQL(skillExpr, userExpr string) string {
	return `EXISTS (SELECT 1 FROM platform.skill_grant g WHERE g.skill_id = ` + skillExpr + ` AND g.revoked_at IS NULL AND ` + skillGrantPredicateSQL(userExpr) + `)`
}

// skillUsableSQL 是「技能 s 对 userExpr 可用」的 SQL 条件（ADR-336，调用方另加 s.enabled 与 s.deleted_at IS NULL）：
// 本人的个人技能，或已分发给本人且本人没有在 skill_user_pref 中关闭的组织 / 部门 / 内置技能。
func skillUsableSQL(userExpr string) string {
	return `((s.scope_level = 'personal' AND s.owner_user_id = ` + userExpr + `)
  OR (s.scope_level <> 'personal' AND ` + skillGrantMatchSQL("s.id", userExpr) + `
      AND NOT EXISTS (SELECT 1 FROM platform.skill_user_pref up WHERE up.user_id = ` + userExpr + ` AND up.skill_name = s.name AND up.disabled)))`
}

func skillGrantedToUser(ctx context.Context, tx pgx.Tx, skillID, userID uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT `+skillGrantMatchSQL("$1", "$2"), skillID, userID).Scan(&ok)
	return ok, err
}

// ---- 作用域辅助 ----

// canManageSkill 报告分级管理员能否管理（更新 / 启停 / 删除 / 分发）该 Skill：
// 仅限归属在其范围内的 department 级 Skill；平台管理员另行判断（admin = true）。
func (sc *orgScope) canManageSkill(level string, owner *uuid.UUID) bool {
	if sc == nil {
		return false
	}
	return level == skillScopeDepartment && owner != nil && sc.has(*owner)
}

func errSkillForbidden(msg string) *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "%s", msg)
	e.Hint = "分级管理员只能管理所辖部门（及其下级部门）范围内的 Skill 与分发对象"
	return e
}

type skillScopeIn struct {
	Level       string     `json:"level"`
	OwnerDeptID *uuid.UUID `json:"ownerDeptId"`
}

// resolveSkillScope 解析并校验 Skill 的归属范围（scope_level / owner_dept_id）。
//   - in 为 nil（create / update 省略 scope）：沿用 existing（update）或默认值（create：平台管理员为 org，
//     分级管理员为范围根部门）；in 非 nil 时 level 省略按 ownerDeptId 推导。
//   - department 级必须有 ownerDeptId；builtin / org 级不得有 ownerDeptId（与 ck_skill_scope 一致）。
//   - 分级管理员只能得到「department 级且 ownerDeptId 在管理范围内」的结果。
func (s *Service) resolveSkillScope(ctx context.Context, tx pgx.Tx, in *skillScopeIn, admin bool, sc *orgScope, existingLevel string, existingOwner *uuid.UUID) (string, *uuid.UUID, error) {
	level := existingLevel
	owner := existingOwner
	explicit := in != nil
	if explicit {
		level = strings.TrimSpace(in.Level)
		owner = in.OwnerDeptID
		if level == "" {
			if owner != nil {
				level = skillScopeDepartment
			} else {
				level = skillScopeOrg
			}
		}
	} else if level == "" {
		if admin {
			level = skillScopeOrg
		} else if sc != nil && len(sc.roots) > 0 {
			// 默认归属范围根部门；多个范围根时取 UUID 最小者，保证结果确定（正常绑定只有一个范围根）。
			roots := slices.Clone(sc.roots)
			slices.SortFunc(roots, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
			level = skillScopeDepartment
			o := roots[0]
			owner = &o
		} else {
			level = skillScopeOrg
		}
	}
	switch level {
	case skillScopeBuiltin, skillScopeOrg, skillScopeDepartment:
	default:
		return "", nil, validation("scope", reasonInvalid, "scope.level 必须是 builtin、org 或 department")
	}
	if level == skillScopeDepartment {
		if owner == nil {
			return "", nil, validation("scope", reasonRequired, "department 级 Skill 必须提供 scope.ownerDeptId")
		}
	} else if owner != nil {
		if explicit {
			return "", nil, validation("scope", reasonInvalid, fmt.Sprintf("%s 级 Skill 不能提供 scope.ownerDeptId", level))
		}
		owner = nil
	}
	if !admin {
		if sc == nil {
			return "", nil, errSkillForbidden("只有平台管理员或分级管理员可以管理 Skill")
		}
		if level != skillScopeDepartment || owner == nil || !sc.has(*owner) {
			return "", nil, errSkillForbidden("分级管理员只能创建 / 修改所辖部门范围内的 Skill（scope.level 必须为 department 且 ownerDeptId 在管理范围内）")
		}
	}
	if owner != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1)`, *owner).Scan(&exists); err != nil {
			return "", nil, err
		}
		if !exists {
			return "", nil, validation("scope", reasonNotFound, "scope.ownerDeptId 指向的部门不存在")
		}
	}
	return level, owner, nil
}

// checkSkillSubject 校验分发对象是否存在，并在分级管理员场景下校验其是否在管理范围内。
// mustExist 为 true（grant）时对象不存在返回 validation_failed；为 false（revoke）时对象已不存在按空操作放行
// （仍会拒绝「存在但不在范围内」的主体，防止越权撤回）。
func checkSkillSubject(ctx context.Context, tx pgx.Tx, sc *orgScope, subjectType string, subjectID uuid.UUID, mustExist bool) error {
	switch subjectType {
	case "user":
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`, subjectID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if mustExist {
				return validation("subjectId", reasonNotFound, "用户不存在")
			}
			return nil
		}
		if sc != nil {
			if err := sc.checkUserVisible(ctx, tx, subjectID); err != nil {
				var ce *contract.Error
				if errors.As(err, &ce) {
					return errSkillForbidden("只能把 Skill 授予管理范围内的用户")
				}
				return err
			}
		}
		return nil
	case "department":
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1)`, subjectID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if mustExist {
				return validation("subjectId", reasonNotFound, "部门不存在")
			}
			return nil
		}
		if sc != nil && !sc.has(subjectID) {
			return errSkillForbidden("只能把 Skill 授予管理范围内的部门")
		}
		return nil
	case "group":
		var owner *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT owner_dept_id FROM platform.groups WHERE id = $1`, subjectID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			if mustExist {
				return validation("subjectId", reasonNotFound, "用户组不存在")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if sc != nil {
			if owner == nil || !sc.has(*owner) {
				return errSkillForbidden("只能把 Skill 授予归属在管理范围内的用户组")
			}
			rows, err := tx.Query(ctx, `SELECT user_id FROM platform.group_member WHERE group_id = $1`, subjectID)
			if err != nil {
				return err
			}
			members, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			for _, m := range members {
				ds, err := userDeptIDs(ctx, tx, m)
				if err != nil {
					return err
				}
				if len(ds) == 0 {
					return errSkillForbidden("用户组包含不在管理范围内的用户")
				}
				for _, d := range ds {
					if !sc.depts[d] {
						return errSkillForbidden("用户组包含不在管理范围内的用户")
					}
				}
			}
		}
		return nil
	}
	return validation("subjectType", reasonInvalid, "subjectType 必须是 user、group 或 department")
}

// checkSkillCapabilities 校验 Skill 的 capabilities 是操作者当前可调能力的子集（第 8.11.1 节）。
// Catalog 未实现 SkillCapabilityCatalog 时跳过（降级）；读取能力目录失败按内部错误返回。
func (s *Service) checkSkillCapabilities(ctx context.Context, p *contract.Principal, caps []string) error {
	cat, ok := s.d.Catalog.(SkillCapabilityCatalog)
	if !ok {
		return nil
	}
	callable, err := cat.CallableCapabilities(ctx, p)
	if err != nil {
		return fmt.Errorf("读取调用者可调能力: %w", err)
	}
	allowed := make(map[string]bool, len(callable))
	for _, c := range callable {
		allowed[c] = true
	}
	var missing []string
	for _, c := range caps {
		if !allowed[c] && !slices.Contains(missing, c) {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		e := contract.Errorf(contract.CodeForbidden, "Skill 的 capabilities 必须是创建者可调能力的子集（无权调用：%s）", strings.Join(missing, ", "))
		e.Hint = "移除无权能力，或先由平台管理员授予对应权限后重试"
		return e
	}
	return nil
}

func isSkillUniqueViolation(err error, constraints ...string) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != pgerrcode.UniqueViolation {
		return false
	}
	if len(constraints) == 0 {
		return true
	}
	return slices.Contains(constraints, pe.ConstraintName)
}

func chooseSkillVersion(rows []*skillRow) *skillRow {
	var enabled, latest *skillRow
	for _, r := range rows {
		if r.Enabled && (enabled == nil || r.Version > enabled.Version) {
			enabled = r
		}
		if latest == nil || r.Version > latest.Version || (r.Version == latest.Version && r.ID.String() > latest.ID.String()) {
			latest = r
		}
	}
	if enabled != nil {
		return enabled
	}
	return latest
}
