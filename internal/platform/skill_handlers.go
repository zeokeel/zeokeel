package platform

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 能力 handler ----

func (s *Service) skillList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name        string     `json:"name"`
		ScopeLevel  string     `json:"scopeLevel"`
		OwnerDeptID *uuid.UUID `json:"ownerDeptId"`
		Enabled     *bool      `json:"enabled"`
		Limit       int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	if in.ScopeLevel != "" && in.ScopeLevel != skillScopeBuiltin && in.ScopeLevel != skillScopeOrg && in.ScopeLevel != skillScopeDepartment {
		return nil, validation("scopeLevel", reasonInvalid, "scopeLevel 必须是 builtin、org 或 department")
	}
	if in.Limit <= 0 {
		in.Limit = 200
	}
	if in.Limit > 500 {
		in.Limit = 500
	}
	items := []skillItemOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		conds := []string{"s.deleted_at IS NULL", "s.scope_level <> 'personal'"}
		args := []any{}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		if n := strings.TrimSpace(in.Name); n != "" {
			conds = append(conds, "s.name = "+add(n))
		}
		if in.ScopeLevel != "" {
			conds = append(conds, "s.scope_level = "+add(in.ScopeLevel))
		}
		if in.OwnerDeptID != nil {
			conds = append(conds, "s.owner_dept_id = "+add(*in.OwnerDeptID))
		}
		if in.Enabled != nil {
			conds = append(conds, "s.enabled = "+add(*in.Enabled))
		}
		if !admin {
			if sc != nil {
				owned := fmt.Sprintf("(s.scope_level = 'department' AND s.owner_dept_id = ANY(%s::uuid[]))", add(sc.ids()))
				granted := fmt.Sprintf("(s.enabled AND %s)", skillGrantMatchSQL("s.id", add(c.Principal.UserID)))
				conds = append(conds, "("+owned+" OR "+granted+")")
			} else {
				conds = append(conds, "s.enabled", skillGrantMatchSQL("s.id", add(c.Principal.UserID)))
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+skillCols+` FROM platform.skill s WHERE `+strings.Join(conds, " AND ")+
			` ORDER BY s.name, s.version DESC, s.id LIMIT `+add(in.Limit), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanSkillRow(rows)
			if err != nil {
				return err
			}
			items = append(items, r.item())
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: map[string]any{"items": items}, Text: "Skill 列表"}, nil
}

func (s *Service) skillGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeSkillID(c)
	if err != nil {
		return nil, err
	}
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	var out skillOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		r, err := loadSkillRow(ctx, tx, id, false, false)
		if err != nil {
			return err
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		if r.ScopeLevel == skillScopePersonal {
			// 个人技能：只有平台管理员能预览已申请分享的（ADR-338）；本人用 platform.skill.mine.get。
			var requested bool
			if err := tx.QueryRow(ctx, `SELECT share_requested_at IS NOT NULL FROM platform.skill WHERE id = $1`, r.ID).Scan(&requested); err != nil {
				return err
			}
			if !admin || !requested {
				return notFound("Skill")
			}
		} else if !admin {
			ok := sc != nil && sc.canManageSkill(r.ScopeLevel, r.OwnerDeptID)
			if !ok && r.Enabled {
				granted, err := skillGrantedToUser(ctx, tx, r.ID, c.Principal.UserID)
				if err != nil {
					return err
				}
				ok = granted
			}
			if !ok {
				return contract.Errorf(contract.CodeForbidden, "无权查看该 Skill")
			}
		}
		grants, err := loadSkillGrants(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		out = r.out(grants)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out, Text: "Skill 详情"}, nil
}

func (s *Service) skillCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name  string        `json:"name"`
		Spec  string        `json:"spec"`
		Scope *skillScopeIn `json:"scope"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if cerr := validateAdminSkillName(name); cerr != nil {
		return nil, cerr
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if c.Principal == nil {
			return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin && sc == nil {
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以创建 Skill")
		}
		apiGroup, err := store.GetSettingString(ctx, tx, store.SettingAPIGroup)
		if err != nil {
			return nil, fmt.Errorf("读取 dsl.api_group: %w", err)
		}
		def, cerr := parseAndValidateSkill(apiGroup, name, in.Spec)
		if cerr != nil {
			return nil, cerr
		}
		level, owner, scErr := s.resolveSkillScope(ctx, tx, in.Scope, admin, sc, "", nil)
		if scErr != nil {
			return nil, scErr
		}
		if err := s.checkSkillCapabilities(ctx, c.Principal, def.Capabilities); err != nil {
			return nil, err
		}
		// 锁定同名全部历史版本（含已删除），串行化版本号分配与启用唯一性检查。
		rows, err := lockSkillFamily(ctx, tx, name, true)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.DeletedAt == nil && r.Enabled {
				return nil, validation("name", reasonDuplicate, "同名 Skill 已启用，请用 platform.skill.update 创建新版本，或先停用 / 删除现有版本")
			}
		}
		var next int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM platform.skill WHERE name = $1`, name).Scan(&next); err != nil {
			return nil, err
		}
		id := s.d.NewID()
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.skill (id, name, version, scope_level, owner_dept_id, spec, enabled, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, to_jsonb($6::text), true, $7, $8, $8)`,
			id, name, next, level, owner, in.Spec, c.Principal.UserID, now); err != nil {
			if isSkillUniqueViolation(err) {
				return nil, validation("name", reasonDuplicate, "同名 Skill 已存在（并发创建），请重试或使用 update")
			}
			return nil, err
		}
		r, err := loadSkillRow(ctx, tx, id, false, false)
		if err != nil {
			return nil, err
		}
		out := r.out([]skillGrantOut{})
		return &outcome{Value: out, Ident: map[string]any{"id": id, "name": name, "version": next}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) skillUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name  string        `json:"name"`
		Spec  string        `json:"spec"`
		Scope *skillScopeIn `json:"scope"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if cerr := validateAdminSkillName(name); cerr != nil {
		return nil, cerr
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if c.Principal == nil {
			return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin && sc == nil {
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以修改 Skill")
		}
		rows, err := lockSkillFamily(ctx, tx, name, false)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, notFound("Skill")
		}
		target := chooseSkillVersion(rows)
		if !admin && !sc.canManageSkill(target.ScopeLevel, target.OwnerDeptID) {
			return nil, errSkillForbidden("无权修改该 Skill（不在你的管理范围）")
		}
		apiGroup, err := store.GetSettingString(ctx, tx, store.SettingAPIGroup)
		if err != nil {
			return nil, fmt.Errorf("读取 dsl.api_group: %w", err)
		}
		def, cerr := parseAndValidateSkill(apiGroup, name, in.Spec)
		if cerr != nil {
			return nil, cerr
		}
		level, owner, scErr := s.resolveSkillScope(ctx, tx, in.Scope, admin, sc, target.ScopeLevel, target.OwnerDeptID)
		if scErr != nil {
			return nil, scErr
		}
		if err := s.checkSkillCapabilities(ctx, c.Principal, def.Capabilities); err != nil {
			return nil, err
		}
		var next int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM platform.skill WHERE name = $1`, name).Scan(&next); err != nil {
			return nil, err
		}
		now := s.d.Now()
		// update 保留目标版本的启用状态：编辑已停用的 Skill 不会意外重新上线（需显式 enable）；
		// 编辑启用中的 Skill 则新版本启用、旧启用版本停用，并复制有效分发。
		nextEnabled := target.Enabled
		if _, err := tx.Exec(ctx, `UPDATE platform.skill SET enabled = false, updated_at = $2 WHERE name = $1 AND enabled AND deleted_at IS NULL`, name, now); err != nil {
			return nil, err
		}
		id := s.d.NewID()
		// 附件与经验笔记跟随新版本（ADR-335/338：提升来的组织技能更新后不丢附件与笔记）
		if _, err := tx.Exec(ctx, `INSERT INTO platform.skill (id, name, version, scope_level, owner_dept_id, spec, enabled, created_by, created_at, updated_at, files, notes, trial)
SELECT $1, $2, $3, $4, $5, to_jsonb($6::text), $7, $8, $9, $9, files, notes, trial FROM platform.skill WHERE id = $10`,
			id, name, next, level, owner, in.Spec, nextEnabled, c.Principal.UserID, now, target.ID); err != nil {
			if isSkillUniqueViolation(err) {
				return nil, contract.Errorf(contract.CodeConflict, "同名 Skill 的版本并发更新，请重试")
			}
			return nil, err
		}
		// 把原启用版本的有效分发复制到新版本（授权按 skill_id 关联；撤回的行不复制）。
		if _, err := tx.Exec(ctx, `INSERT INTO platform.skill_grant (skill_id, subject_type, subject_id, include_sub_departments, granted_by, created_at)
SELECT $1, subject_type, subject_id, include_sub_departments, granted_by, created_at
FROM platform.skill_grant WHERE skill_id = $2 AND revoked_at IS NULL`, id, target.ID); err != nil {
			return nil, err
		}
		grants, err := loadSkillGrants(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		r, err := loadSkillRow(ctx, tx, id, false, false)
		if err != nil {
			return nil, err
		}
		out := r.out(grants)
		return &outcome{Value: out, Ident: map[string]any{"id": id, "name": name, "version": next}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) skillEnable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.skillSetEnabled(ctx, c, true)
}

func (s *Service) skillDisable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.skillSetEnabled(ctx, c, false)
}

func (s *Service) skillSetEnabled(ctx context.Context, c *contract.Call, enable bool) (*contract.Result, error) {
	id, err := decodeSkillID(c)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if c.Principal == nil {
			return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin && sc == nil {
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以启停 Skill")
		}
		rows, err := lockSkillFamilyByID(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		var target *skillRow
		for _, r := range rows {
			if r.ID == id {
				target = r
			}
		}
		if target == nil || target.ScopeLevel == skillScopePersonal {
			return nil, notFound("Skill") // 个人技能由本人用 platform.skill.mine.* 管理（ADR-335）
		}
		if !admin && !sc.canManageSkill(target.ScopeLevel, target.OwnerDeptID) {
			return nil, errSkillForbidden("无权操作该 Skill（不在你的管理范围）")
		}
		now := s.d.Now()
		if enable && !target.Enabled {
			for _, r := range rows {
				if r.ID != id && r.Enabled {
					e := contract.Errorf(contract.CodeConflict, "同名 Skill 已有启用版本（v%d），请先停用后再启用", r.Version)
					e.Hint = "同名只允许一个版本处于启用状态（第 20.4.4 节）"
					return nil, e
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.skill SET enabled = true, updated_at = $2 WHERE id = $1`, id, now); err != nil {
				if isSkillUniqueViolation(err, "ux_skill_enabled") {
					return nil, contract.Errorf(contract.CodeConflict, "同名 Skill 已有启用版本，请先停用后再启用")
				}
				return nil, err
			}
		} else if !enable && target.Enabled {
			if _, err := tx.Exec(ctx, `UPDATE platform.skill SET enabled = false, updated_at = $2 WHERE id = $1`, id, now); err != nil {
				return nil, err
			}
		}
		out, err := loadSkillOut(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"id": id}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) skillDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeSkillID(c)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if c.Principal == nil {
			return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !admin && sc == nil {
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以删除 Skill")
		}
		target, err := loadSkillRow(ctx, tx, id, true, false)
		if err != nil {
			return nil, err
		}
		if target.ScopeLevel == skillScopePersonal {
			return nil, notFound("Skill")
		}
		if !admin && !sc.canManageSkill(target.ScopeLevel, target.OwnerDeptID) {
			return nil, errSkillForbidden("无权操作该 Skill（不在你的管理范围）")
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.skill SET deleted_at = $2, enabled = false, updated_at = $2 WHERE id = $1`, id, now); err != nil {
			return nil, err
		}
		grants, err := loadSkillGrants(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		r, err := loadSkillRow(ctx, tx, id, false, true)
		if err != nil {
			return nil, err
		}
		out := r.out(grants)
		return &outcome{Value: out, Ident: map[string]any{"id": id}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
