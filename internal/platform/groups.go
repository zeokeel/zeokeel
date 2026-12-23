package platform

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type groupOut struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	MemberCount int       `json:"memberCount"`
	// OwnerDeptID 是归属部门（ADR-096）：分级管理员只能管理归属在其范围内的用户组；为空表示由平台管理员管理。
	OwnerDeptID *uuid.UUID    `json:"ownerDeptId"`
	Members     []groupMember `json:"members,omitempty"`
}

type groupMember struct {
	ID          uuid.UUID `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Status      string    `json:"status"`
}

const groupProps = `"id":{"type":"string","format":"uuid"},"name":{"type":"string"},"description":{"type":["string","null"]},"memberCount":{"type":"integer","minimum":0},` +
	`"ownerDeptId":{"type":["string","null"],"format":"uuid","description":"归属部门；分级管理员只能管理归属在其范围内的用户组"}`

var groupOutSchema = outSchema(groupProps, "id", "name", "memberCount")

func (s *Service) groupSpecs() []contract.CapabilitySpec {
	memberSchema := `{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"username":{"type":"string"},"displayName":{"type":"string"},"status":{"type":"string"}},"required":["id","displayName"]}`
	list := querySpec("platform.group.list", "用户组列表", "列出用户组及成员数，可按名称搜索。平台管理员、分级管理员（范围内的组）与任一应用的负责人 / 业务管理员（绑定应用角色成员时选择用户组）可用。",
		prop("query", `{"type":"string","maxLength":100}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":100}`),
		outSchema(`"items":{"type":"array","items":`+groupOutSchema+`}`, "items"), s.groupList, ex("全部用户组", `{}`, ""))
	get := querySpec("platform.group.get", "用户组详情", "读取用户组及其成员。应用负责人 / 业务管理员只得到组名与人数（members 为空、membersHidden 为 true）。",
		prop("id", uuidType), outSchema(groupProps+`,"members":{"type":"array","items":`+memberSchema+`},"membersHidden":{"type":"boolean","description":"为 true 时调用者无权查看成员明细"}`, "id", "name", "members"),
		s.groupGet, ex("读取项目组", `{"id":"`+exGroupProj+`"}`, ""))
	get.Input = json.RawMessage(objSchema(prop("id", uuidType), "id"))

	nameS := `{"type":"string","minLength":1,"maxLength":100}`
	descS := `{"type":["string","null"],"maxLength":500}`
	ownerS := `{"type":["string","null"],"format":"uuid","description":"归属部门（分级管理员新建时必填，且须在其管理范围内）"}`
	create := mutationSpec("platform.group.create", "新建用户组", "新建跨部门的用户组。", contract.RiskHigh, false,
		prop("name", nameS)+","+prop("description", descS)+","+prop("ownerDeptId", ownerS), groupOutSchema, []string{"name"}, s.groupCreate,
		ex("新建项目组", `{"name":"数字化项目组","description":"跨部门项目成员"}`, ""))
	create.Annotations = contract.Annotations{}
	update := mutationSpec("platform.group.update", "修改用户组", "修改用户组名称、说明与归属部门；description、ownerDeptId 传 null 表示清空。", contract.RiskHigh, true,
		prop("id", uuidType)+","+prop("name", nameS)+","+prop("description", descS)+","+prop("ownerDeptId", ownerS), groupOutSchema, []string{"id"}, s.groupUpdate,
		ex("改名", `{"id":"`+exGroupProj+`","name":"数字化转型项目组"}`, ""))
	del := mutationSpec("platform.group.delete", "删除用户组", "删除用户组及其成员关系与平台角色绑定。各应用中该用户组的角色绑定不再生效，由应用管理员解除。", contract.RiskHigh, true,
		prop("id", uuidType), outSchema(`"id":{"type":"string","format":"uuid"}`, "id"), []string{"id"}, s.groupDelete,
		ex("删除临时组", `{"id":"`+exGroupTemp+`"}`, `{"id":"`+exGroupTemp+`"}`))
	usersS := `{"type":"array","minItems":1,"maxItems":500,"items":{"type":"string","format":"uuid"}}`
	add := mutationSpec("platform.group.add_member", "添加组成员", "把用户加入用户组；已是成员的忽略。", contract.RiskHigh, true,
		prop("id", uuidType)+","+prop("userIds", usersS),
		outSchema(`"id":{"type":"string","format":"uuid"},"added":{"type":"integer","minimum":0}`, "id", "added"), []string{"id", "userIds"}, s.groupAddMember,
		ex("加入成员", `{"id":"`+exGroupProj+`","userIds":["`+exUserZhao+`"]}`, ""))
	remove := mutationSpec("platform.group.remove_member", "移除组成员", "把用户移出用户组。", contract.RiskHigh, true,
		prop("id", uuidType)+","+prop("userIds", usersS),
		outSchema(`"id":{"type":"string","format":"uuid"},"removed":{"type":"integer","minimum":0}`, "id", "removed"), []string{"id", "userIds"}, s.groupRemoveMember,
		ex("移出成员", `{"id":"`+exGroupProj+`","userIds":["`+exUserZhang+`"]}`, ""))
	return []contract.CapabilitySpec{list, get, create, update, del, add, remove}
}

func loadGroup(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*groupOut, error) {
	q := `SELECT g.id, g.name, g.description, (SELECT count(*) FROM platform.group_member m WHERE m.group_id = g.id), g.owner_dept_id FROM platform.groups g WHERE g.id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var g groupOut
	err := tx.QueryRow(ctx, q, id).Scan(&g.ID, &g.Name, &g.Description, &g.MemberCount, &g.OwnerDeptID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("用户组")
	}
	return &g, err
}

func (s *Service) groupList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 100
	}
	items := []groupOut{}
	acc, err := s.groupReadAccess(ctx, c)
	if err != nil {
		return nil, err
	}
	if !acc.all && !acc.manager && acc.sc == nil {
		return nil, errOutOfScope()
	}
	var scopeIDs []uuid.UUID
	if !acc.all && !acc.manager {
		scopeIDs = acc.sc.ids()
	}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT g.id, g.name, g.description, (SELECT count(*) FROM platform.group_member m WHERE m.group_id = g.id), g.owner_dept_id
FROM platform.groups g WHERE ($1 = '' OR g.name ILIKE $2) AND ($4::uuid[] IS NULL OR g.owner_dept_id = ANY($4))
ORDER BY g.name, g.id LIMIT $3`, in.Query, likePattern(in.Query), in.Limit, scopeIDs)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (groupOut, error) {
			var g groupOut
			err := r.Scan(&g.ID, &g.Name, &g.Description, &g.MemberCount, &g.OwnerDeptID)
			return g, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []groupOut{}
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) groupGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	var g *groupOut
	acc, err := s.groupReadAccess(ctx, c)
	if err != nil {
		return nil, err
	}
	hidden := false
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if g, err = loadGroup(ctx, tx, id, false); err != nil {
			return err
		}
		inScope := acc.all || (acc.sc != nil && g.OwnerDeptID != nil && acc.sc.has(*g.OwnerDeptID))
		if !inScope {
			if !acc.manager {
				return errOutOfScope()
			}
			hidden = true // 应用负责人 / 业务管理员：只给组名与人数（ADR-229）
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT u.id, u.username, u.display_name, u.status FROM platform.group_member m
JOIN platform.users u ON u.id = m.user_id WHERE m.group_id = $1 ORDER BY u.display_name, u.id`, id)
		if err != nil {
			return err
		}
		g.Members, err = pgx.CollectRows(rows, pgx.RowToStructByPos[groupMember])
		return err
	})
	if err != nil {
		return nil, err
	}
	if hidden {
		return result(map[string]any{"id": g.ID, "name": g.Name, "memberCount": g.MemberCount,
			"members": []groupMember{}, "membersHidden": true}), nil
	}
	if g.Members == nil {
		g.Members = []groupMember{}
	}
	// members 为空时也输出
	b, _ := json.Marshal(g)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["members"] = g.Members
	m["membersHidden"] = false
	return result(m), nil
}

func (s *Service) groupCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name        string     `json:"name"`
		Description *string    `json:"description"`
		OwnerDeptID *uuid.UUID `json:"ownerDeptId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := s.checkGroupOwner(ctx, tx, c, in.OwnerDeptID); err != nil {
			return nil, err
		}
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.groups (id, name, description, owner_dept_id) VALUES ($1, $2, $3, $4)`,
			id, in.Name, in.Description, in.OwnerDeptID); err != nil {
			return nil, err
		}
		g, err := loadGroup(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: g, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) groupUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var raw map[string]json.RawMessage
	if err := decodeArgs(c, &raw); err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "id 无效")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadGroup(ctx, tx, id, true); err != nil {
			return nil, err
		}
		if err := s.checkManagedGroup(ctx, tx, c, id); err != nil {
			return nil, err
		}
		if v, ok := raw["ownerDeptId"]; ok {
			var owner *uuid.UUID
			if err := json.Unmarshal(v, &owner); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "ownerDeptId 无效")
			}
			if err := s.checkGroupOwner(ctx, tx, c, owner); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.groups SET owner_dept_id = $2 WHERE id = $1`, id, owner); err != nil {
				return nil, err
			}
		}
		for k, col := range map[string]string{"name": "name", "description": "description"} {
			v, ok := raw[k]
			if !ok {
				continue
			}
			var val *string
			if err := json.Unmarshal(v, &val); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s 无效", k)
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.groups SET `+col+` = $2 WHERE id = $1`, id, val); err != nil {
				return nil, err
			}
		}
		g, err := loadGroup(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: g, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) groupDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := lockAdminSet(ctx, tx); err != nil {
			return nil, err
		}
		if _, err := loadGroup(ctx, tx, id, true); err != nil {
			return nil, err
		}
		if err := s.checkManagedGroup(ctx, tx, c, id); err != nil {
			return nil, err
		}
		for _, q := range []string{
			`DELETE FROM platform.group_member WHERE group_id = $1`,
			`DELETE FROM platform.role_binding WHERE subject_type = 'group' AND subject_id = $1`,
			`DELETE FROM platform.groups WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return nil, err
			}
		}
		if err := ensureAdminRemains(ctx, tx); err != nil {
			return nil, err
		}
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id}}, nil
	})
	// 第 8.3 节：各应用中该用户组的 role_binding 残留行保留（不再授予任何权限），由应用管理员 role.unbind 清理。
	return res, err
}

type memberArgs struct {
	ID      uuid.UUID   `json:"id"`
	UserIDs []uuid.UUID `json:"userIds"`
}

func (s *Service) groupAddMember(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in memberArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadGroup(ctx, tx, in.ID, true); err != nil {
			return nil, err
		}
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if err := sc.checkGroupManaged(ctx, tx, in.ID); err != nil {
			return nil, err
		}
		// 分级管理员只能把可管理的人员加入用户组：不能加自己、平台管理员或同级、上级分级管理员，
		// 否则经应用中绑定该组的角色给自己或他人提权（ADR-523）
		for _, u := range in.UserIDs {
			if err := sc.checkUserManaged(ctx, tx, u); err != nil {
				return nil, err
			}
		}
		var missing int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM unnest($1::uuid[]) AS x(id) WHERE NOT EXISTS (SELECT 1 FROM platform.users u WHERE u.id = x.id)`,
			in.UserIDs).Scan(&missing); err != nil {
			return nil, err
		}
		if missing > 0 {
			return nil, validation("userIds", reasonNotFound, "部分用户不存在")
		}
		tag, err := tx.Exec(ctx, `INSERT INTO platform.group_member (group_id, user_id) SELECT DISTINCT $1::uuid, x FROM unnest($2::uuid[]) AS x
ON CONFLICT DO NOTHING`, in.ID, in.UserIDs)
		if err != nil {
			return nil, err
		}
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID, "added": tag.RowsAffected()}}, nil
	})
}

func (s *Service) groupRemoveMember(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in memberArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := lockAdminSet(ctx, tx); err != nil {
			return nil, err
		}
		if _, err := loadGroup(ctx, tx, in.ID, true); err != nil {
			return nil, err
		}
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if err := sc.checkGroupManaged(ctx, tx, in.ID); err != nil {
			return nil, err
		}
		for _, u := range in.UserIDs { // 分级管理员只能移除范围内的成员（ADR-523）
			if err := sc.checkUserVisible(ctx, tx, u); err != nil {
				return nil, err
			}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM platform.group_member WHERE group_id = $1 AND user_id = ANY($2)`, in.ID, in.UserIDs)
		if err != nil {
			return nil, err
		}
		if err := ensureAdminRemains(ctx, tx); err != nil {
			return nil, err
		}
		if err := notifyRolesChanged(ctx, tx); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID, "removed": tag.RowsAffected()}}, nil
	})
}

// groupReadAccess 是读取用户组的范围（ADR-096、ADR-229）。
type groupReadAccess struct {
	all     bool      // 平台管理员：全部，含成员
	sc      *orgScope // 分级管理员：归属在范围内的组，含成员
	manager bool      // 任一应用负责人 / 业务管理员：全部组的组名与人数（选角色成员用），不含成员
}

func (s *Service) groupReadAccess(ctx context.Context, c *contract.Call) (groupReadAccess, error) {
	var acc groupReadAccess
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		acc.sc, acc.all, err = loadAdminScope(ctx, tx, c.Principal.UserID)
		return err
	})
	if err != nil || acc.all || s.d.Roles == nil {
		return acc, err
	}
	b, err := s.AnyAppBuiltinRoles(ctx, c.Principal.UserID)
	if err != nil {
		return acc, err
	}
	acc.manager = b.Owner || b.BizAdmin
	return acc, nil
}

// checkManagedGroup 是修改、删除用户组与增删成员的范围检查（ADR-096）。
func (s *Service) checkManagedGroup(ctx context.Context, tx pgx.Tx, c *contract.Call, id uuid.UUID) error {
	sc, err := adminScope(ctx, tx, c)
	if err != nil {
		return err
	}
	return sc.checkGroupManaged(ctx, tx, id)
}

// checkGroupOwner 校验用户组的归属部门：存在；分级管理员必须给出且在其范围内。
func (s *Service) checkGroupOwner(ctx context.Context, tx pgx.Tx, c *contract.Call, owner *uuid.UUID) error {
	sc, err := adminScope(ctx, tx, c)
	if err != nil {
		return err
	}
	if sc != nil && (owner == nil || !sc.has(*owner)) {
		return errOutOfScope()
	}
	if owner != nil {
		if _, err := loadDept(ctx, tx, *owner, false); err != nil {
			return validation("ownerDeptId", reasonNotFound, "归属部门不存在")
		}
	}
	return nil
}
