package platform

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// platformRoleTitles 是内置平台角色（第 8.3 节；分级管理员见 ADR-096）。
var platformRoleTitles = []struct{ Role, Title string }{
	{RolePlatformAdmin, "平台管理员"},
	{RoleAuditor, "审计员"},
	{RoleAppCreator, "应用构建者"},
	{RoleOrgAdmin, "分级管理员"},
}

type roleMember struct {
	SubjectType string    `json:"subjectType"`
	SubjectID   uuid.UUID `json:"subjectId"`
	DisplayName string    `json:"displayName"`
	// 分级管理员绑定的管理范围（ADR-096）
	ScopeDepartmentID   *uuid.UUID `json:"scopeDepartmentId,omitempty"`
	ScopeDepartmentName string     `json:"scopeDepartmentName,omitempty"`
}

func (s *Service) roleSpecs() []contract.CapabilitySpec {
	bindingIn := prop("role", `{"type":"string","enum":["platform_admin","auditor","app_creator","org_admin"]}`) + "," +
		prop("subjectType", `{"type":"string","enum":["user","group"]}`) + "," + prop("subjectId", uuidType) + "," +
		prop("scopeDepartmentId", `{"type":"string","format":"uuid","description":"分级管理员（org_admin）的管理范围：该部门及其全部下级部门；其他角色不能给出"}`)
	bindingOut := `"role":{"type":"string"},"subjectType":{"type":"string"},"subjectId":{"type":"string","format":"uuid"},"scopeDepartmentId":{"type":"string","format":"uuid"}`
	list := querySpec("platform.role.list", "平台角色", "列出平台角色（平台管理员、审计员、应用构建者、分级管理员）及其成员（用户或用户组）；分级管理员的成员带管理范围。分级管理员调用时只返回其范围内的分级管理员。",
		"", outSchema(`"roles":{"type":"array","items":{"type":"object","properties":{"role":{"type":"string"},"title":{"type":"string"},`+
			`"members":{"type":"array","items":{"type":"object","properties":{"subjectType":{"type":"string"},"subjectId":{"type":"string","format":"uuid"},"displayName":{"type":"string"},`+
			`"scopeDepartmentId":{"type":"string","format":"uuid"},"scopeDepartmentName":{"type":"string"}},"required":["subjectType","subjectId"]}}},"required":["role","title","members"]}}`, "roles"),
		s.roleList, ex("查看平台角色成员", `{}`, ""))
	bind := mutationSpec("platform.role.bind", "绑定平台角色", "把平台角色授予用户或用户组；已绑定时不变。平台管理员不自动获得任何应用的数据权限。"+
		"分级管理员（org_admin）必须给出管理范围 scopeDepartmentId；分级管理员只能把 org_admin 授予范围内的人员，且范围必须是自己范围的下级部门（逐级授权）。",
		contract.RiskHigh, true, bindingIn, outSchema(bindingOut, "role", "subjectType", "subjectId"),
		[]string{"role", "subjectType", "subjectId"}, s.roleBind,
		ex("任命审计员", `{"role":"auditor","subjectType":"user","subjectId":"`+exUserZhang+`"}`,
			`{"role":"auditor","subjectType":"user","subjectId":"`+exUserZhang+`"}`),
		ex("任命华东分公司的分级管理员", `{"role":"org_admin","subjectType":"user","subjectId":"`+exUserWang+`","scopeDepartmentId":"`+exDeptEast+`"}`, ""))
	unbind := mutationSpec("platform.role.unbind", "解除平台角色", "解除用户或用户组的平台角色；分级管理员需给出要解除的管理范围。",
		contract.RiskHigh, true, bindingIn, outSchema(bindingOut+`,"removed":{"type":"boolean"}`, "role", "subjectType", "subjectId", "removed"),
		[]string{"role", "subjectType", "subjectId"}, s.roleUnbind,
		ex("撤销审计员", `{"role":"auditor","subjectType":"user","subjectId":"`+exUserWang+`"}`, ""))
	return []contract.CapabilitySpec{list, bind, unbind}
}

func (s *Service) roleList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	byRole := map[string][]roleMember{}
	var sc *orgScope
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if sc, err = adminScope(ctx, tx, c); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT rb.role, rb.subject_type, rb.subject_id,
       coalesce(CASE rb.subject_type WHEN 'user' THEN (SELECT display_name FROM platform.users WHERE id = rb.subject_id)
                                    ELSE (SELECT name FROM platform.groups WHERE id = rb.subject_id) END, ''),
       rb.scope_dept_id, coalesce((SELECT name FROM platform.department WHERE id = rb.scope_dept_id), '')
FROM platform.role_binding rb ORDER BY rb.role, rb.subject_type, 4, 6`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var role string
			var m roleMember
			if err := rows.Scan(&role, &m.SubjectType, &m.SubjectID, &m.DisplayName, &m.ScopeDepartmentID, &m.ScopeDepartmentName); err != nil {
				return err
			}
			if sc != nil && (role != RoleOrgAdmin || m.ScopeDepartmentID == nil || !sc.has(*m.ScopeDepartmentID)) {
				continue
			}
			byRole[role] = append(byRole[role], m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	roles := make([]map[string]any, 0, len(platformRoleTitles))
	for _, r := range platformRoleTitles {
		if sc != nil && r.Role != RoleOrgAdmin { // 分级管理员只看到分级管理员（ADR-096）
			continue
		}
		ms := byRole[r.Role]
		if ms == nil {
			ms = []roleMember{}
		}
		roles = append(roles, map[string]any{"role": r.Role, "title": r.Title, "members": ms})
	}
	return result(map[string]any{"roles": roles}), nil
}

type bindingArgs struct {
	Role              string     `json:"role"`
	SubjectType       string     `json:"subjectType"`
	SubjectID         uuid.UUID  `json:"subjectId"`
	ScopeDepartmentID *uuid.UUID `json:"scopeDepartmentId,omitempty"`
}

// checkBinding 校验绑定参数与调用者的授权范围（ADR-096）：org_admin 必须带范围，其他角色不能带；
// 分级管理员只能处理 org_admin、主体为范围内的人员、范围为自己范围的严格下级。
func (s *Service) checkBinding(ctx context.Context, tx pgx.Tx, c *contract.Call, in bindingArgs) error {
	if (in.Role == RoleOrgAdmin) != (in.ScopeDepartmentID != nil) {
		if in.Role == RoleOrgAdmin {
			return validation("scopeDepartmentId", reasonRequired, "分级管理员必须指定管理范围")
		}
		return validation("scopeDepartmentId", reasonInvalid, "只有分级管理员可以指定管理范围")
	}
	sc, err := adminScope(ctx, tx, c)
	if err != nil || sc == nil {
		return err
	}
	if in.Role != RoleOrgAdmin || in.SubjectType != "user" || !sc.below(*in.ScopeDepartmentID) {
		return errOutOfScope()
	}
	return sc.checkUserVisible(ctx, tx, in.SubjectID)
}

func (s *Service) roleBind(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in bindingArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.checkBinding(ctx, tx, c, in); err != nil {
			return nil, err
		}
		table := "platform.users"
		if in.SubjectType == "group" {
			table = "platform.groups"
		}
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, in.SubjectID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, validation("subjectId", reasonNotFound, "用户或用户组不存在")
		}
		if in.ScopeDepartmentID != nil {
			if _, err := loadDept(ctx, tx, *in.ScopeDepartmentID, false); err != nil {
				return nil, validation("scopeDepartmentId", reasonNotFound, "管理范围部门不存在")
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
			in.Role, in.SubjectType, in.SubjectID, in.ScopeDepartmentID); err != nil {
			return nil, err
		}
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		return &outcome{Value: in}, nil
	})
}

func (s *Service) roleUnbind(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in bindingArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.checkBinding(ctx, tx, c, in); err != nil {
			return nil, err
		}
		guard := in.Role == RolePlatformAdmin
		if guard {
			if err := lockAdminSet(ctx, tx); err != nil {
				return nil, err
			}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM platform.role_binding WHERE role = $1 AND subject_type = $2 AND subject_id = $3
  AND scope_dept_id IS NOT DISTINCT FROM $4`, in.Role, in.SubjectType, in.SubjectID, in.ScopeDepartmentID)
		if err != nil {
			return nil, err
		}
		if guard {
			if err := ensureAdminRemains(ctx, tx); err != nil {
				return nil, err
			}
		}
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		out := map[string]any{"role": in.Role, "subjectType": in.SubjectType, "subjectId": in.SubjectID, "removed": tag.RowsAffected() > 0}
		if in.ScopeDepartmentID != nil {
			out["scopeDepartmentId"] = *in.ScopeDepartmentID
		}
		return &outcome{Value: out}, nil
	})
}
