package main

import (
	"context"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// roleAdminSource 是 appRoleAdmin 需要的 authz.Roles 方法（ADR-235、ADR-239）。
type roleAdminSource interface {
	Explain(ctx context.Context, app string, userID uuid.UUID) (authz.Explanation, error)
	AssignOwner(ctx context.Context, app string, userID, actor uuid.UUID, reason, requestID string) (bool, error)
	OwnerCount(ctx context.Context, app string) (int, error)
}

var _ roleAdminSource = (*authz.Roles)(nil)

// appRoleAdmin 把 authz.Roles 适配为 platform.AppRoleAdmin（platform → authz 注入边）。
// roles 延迟读取：platform 服务在 authz.Roles 之前创建（wire.go 第 5、6 步）。
type appRoleAdmin struct {
	roles func() roleAdminSource
}

var _ platform.AppRoleAdmin = appRoleAdmin{}

func (a appRoleAdmin) src() (roleAdminSource, error) {
	if a.roles == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用角色服务未启用")
	}
	r := a.roles()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用角色服务尚未就绪")
	}
	return r, nil
}

func (a appRoleAdmin) Explain(ctx context.Context, app string, userID uuid.UUID) (platform.AppRoleExplanation, error) {
	r, err := a.src()
	if err != nil {
		return platform.AppRoleExplanation{}, err
	}
	ex, err := r.Explain(ctx, app, userID)
	if err != nil {
		return platform.AppRoleExplanation{}, err
	}
	return platform.AppRoleExplanation{Roles: explainedRoles(ex.Roles), Test: explainedRolesOrNil(ex.Test)}, nil
}

func (a appRoleAdmin) AssignOwner(ctx context.Context, app string, userID, actor uuid.UUID, reason, requestID string) (bool, error) {
	r, err := a.src()
	if err != nil {
		return false, err
	}
	return r.AssignOwner(ctx, app, userID, actor, reason, requestID)
}

func (a appRoleAdmin) OwnerCount(ctx context.Context, app string) (int, error) {
	r, err := a.src()
	if err != nil {
		return 0, err
	}
	return r.OwnerCount(ctx, app)
}

func explainedRolesOrNil(in []authz.ExplainedRole) []platform.ExplainedAppRole {
	if in == nil {
		return nil
	}
	return explainedRoles(in)
}

func explainedRoles(in []authz.ExplainedRole) []platform.ExplainedAppRole {
	out := make([]platform.ExplainedAppRole, 0, len(in))
	for _, r := range in {
		srcs := make([]platform.AppRoleSource, 0, len(r.Sources))
		for _, s := range r.Sources {
			srcs = append(srcs, platform.AppRoleSource{Type: s.Type, ID: s.ID, Name: s.Name,
				IncludeSubDepartments: s.IncludeSubDepartments, ScopeDepartmentName: s.ScopeDepartmentName})
		}
		out = append(out, platform.ExplainedAppRole{ID: r.ID, Name: r.Name, Title: r.Title, Level: r.Level, Sources: srcs})
	}
	return out
}

// roleAdminSource 返回已创建的 authz.Roles（loadSnapshots 之前为 nil）。
func (w *wiring) roleAdminSource() roleAdminSource {
	if w.roles == nil {
		return nil
	}
	return w.roles
}
