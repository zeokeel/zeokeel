package platform

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func (s *Service) skillGrant(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in skillGrantArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if cerr := validateSkillGrantArgs(&in, true); cerr != nil {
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
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以分发 Skill")
		}
		skill, err := loadSkillRow(ctx, tx, in.SkillID, true, false)
		if err != nil {
			return nil, err
		}
		if skill.ScopeLevel == skillScopePersonal {
			return nil, notFound("Skill") // 个人技能不能分发（分享走 ADR-338 的提升）
		}
		if !admin && !sc.canManageSkill(skill.ScopeLevel, skill.OwnerDeptID) {
			return nil, errSkillForbidden("无权分发该 Skill（不在你的管理范围）")
		}
		if err := checkSkillSubject(ctx, tx, sc, in.SubjectType, in.SubjectID, true); err != nil {
			return nil, err
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.skill_grant (skill_id, subject_type, subject_id, include_sub_departments, granted_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (skill_id, subject_type, subject_id) DO UPDATE
SET include_sub_departments = EXCLUDED.include_sub_departments, granted_by = EXCLUDED.granted_by, created_at = EXCLUDED.created_at, revoked_at = NULL`,
			in.SkillID, in.SubjectType, in.SubjectID, in.IncludeSubDepartments, c.Principal.UserID, now); err != nil {
			return nil, err
		}
		grants, err := loadSkillGrants(ctx, tx, in.SkillID)
		if err != nil {
			return nil, err
		}
		out := skill.out(grants)
		return &outcome{Value: out, Ident: map[string]any{"skillId": in.SkillID, "subjectType": in.SubjectType, "subjectId": in.SubjectID}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) skillRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in skillGrantArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if cerr := validateSkillGrantArgs(&in, false); cerr != nil {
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
			return nil, errSkillForbidden("只有平台管理员或分级管理员可以撤回 Skill 分发")
		}
		skill, err := loadSkillRow(ctx, tx, in.SkillID, true, false)
		if err != nil {
			return nil, err
		}
		if skill.ScopeLevel == skillScopePersonal {
			return nil, notFound("Skill") // 个人技能不能分发（分享走 ADR-338 的提升）
		}
		if !admin && !sc.canManageSkill(skill.ScopeLevel, skill.OwnerDeptID) {
			return nil, errSkillForbidden("无权分发该 Skill（不在你的管理范围）")
		}
		if err := checkSkillSubject(ctx, tx, sc, in.SubjectType, in.SubjectID, false); err != nil {
			return nil, err
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `UPDATE platform.skill_grant SET revoked_at = $4
WHERE skill_id = $1 AND subject_type = $2 AND subject_id = $3 AND revoked_at IS NULL`,
			in.SkillID, in.SubjectType, in.SubjectID, now); err != nil {
			return nil, err
		}
		grants, err := loadSkillGrants(ctx, tx, in.SkillID)
		if err != nil {
			return nil, err
		}
		out := skill.out(grants)
		return &outcome{Value: out, Ident: map[string]any{"skillId": in.SkillID, "subjectType": in.SubjectType, "subjectId": in.SubjectID}}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

type skillGrantArgs struct {
	SkillID               uuid.UUID `json:"skillId"`
	SubjectType           string    `json:"subjectType"`
	SubjectID             uuid.UUID `json:"subjectId"`
	IncludeSubDepartments bool      `json:"includeSubDepartments"`
}

// validateSkillGrantArgs 校验分发 / 撤回的输入；grant 时校验 includeSubDepartments 只能用于 department。
func validateSkillGrantArgs(in *skillGrantArgs, isGrant bool) *contract.Error {
	switch in.SubjectType {
	case "user", "group", "department":
	default:
		return validation("subjectType", reasonInvalid, "subjectType 必须是 user、group 或 department")
	}
	if isGrant && in.IncludeSubDepartments && in.SubjectType != "department" {
		return validation("includeSubDepartments", reasonInvalid, "只有 department 主体支持 includeSubDepartments")
	}
	return nil
}

func decodeSkillID(c *contract.Call) (uuid.UUID, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return uuid.Nil, err
	}
	return in.ID, nil
}
