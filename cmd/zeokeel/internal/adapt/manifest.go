package adapt

import (
	"context"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ManifestPerms 实现 uimanifest.Permissions（注入边 schema → authz，第 12.3.1 节）：
// 当前快照的权限编译产物 + 用户的有效角色。
type ManifestPerms struct {
	// Policies 按应用 key 返回当前快照的权限编译产物。
	Policies func(app string) (*authz.Policy, bool)
	Subjects authz.SubjectSource
}

// Viewer 实现 uimanifest.Permissions。系统用户为隐式应用 admin；没有任何有效角色时 forbidden（第 8.11 节）。
func (m *ManifestPerms) Viewer(ctx context.Context, app string, p *contract.Principal) (*uimanifest.Viewer, error) {
	if p == nil {
		return nil, contract.Errorf(contract.CodeForbidden, "缺少调用者")
	}
	// 按调用者环境取权限快照与有效角色：测试环境为 "<key>@test"（第 6.20.3 节）。
	ref := store.AppRef(app, p.Env)
	pol, ok := m.Policies(ref)
	if !ok || pol == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用 %s 的快照未加载", ref)
	}
	var sub authz.Subject
	if p.IsSystem() {
		sub = authz.SystemSubject()
	} else {
		s, err := m.Subjects.Subject(ctx, ref, p.UserID)
		if err != nil {
			return nil, err
		}
		sub = s
	}
	u := uimanifest.User{ID: p.UserID.String(), Roles: []string{}, Departments: append([]string{}, sub.DeptIDs...), PrimaryDepartment: sub.PrimaryDept,
		Company: sub.PrimaryCompany, Companies: append([]string(nil), sub.CompanyIDs...)}
	var ids []string
	for _, id := range sub.RoleIDs {
		if r, ok := pol.Role(id); ok {
			ids = append(ids, id)
			u.Roles = append(u.Roles, r.Name)
		}
	}
	if len(ids) == 0 {
		return nil, contract.Errorf(contract.CodeForbidden, "在应用 %s 中没有任何角色", app)
	}
	return &uimanifest.Viewer{User: u, RoleIDs: ids, Perms: &manifestObjectPerms{pol: pol, sub: sub, plans: map[string]*authz.ReadPlan{}}}, nil
}

// manifestObjectPerms 按第 8.8 节判定对象与字段的访问级别（一次 Build 内使用，不并发）。
type manifestObjectPerms struct {
	pol   *authz.Policy
	sub   authz.Subject
	plans map[string]*authz.ReadPlan
}

func (o *manifestObjectPerms) Readable(object string) bool {
	return o.pol.Allowed(o.sub, object, authz.ActionRead)
}

// FieldAccess：所有授予 read 的条目都 deny 时为 none；存在授予 create 或 update 的条目且字段不在其
// deny ∪ readOnly 中（计算字段、系统只读字段除外）时为 write（第 8.8 节写规则第 3、4 条；与
// Policy.FileUploadAllowed 的判定相同，它对任意字段适用）；否则为 read。
func (o *manifestObjectPerms) FieldAccess(object, field string) uimanifest.Access {
	if !o.Readable(object) {
		return uimanifest.AccessNone
	}
	rp, ok := o.plans[object]
	if !ok {
		var err error
		if rp, err = o.pol.ReadPlan(o.sub, object, "t", 0); err != nil {
			rp = nil
		}
		o.plans[object] = rp
	}
	if rp == nil {
		return uimanifest.AccessNone
	}
	if r, ok := rp.Fields[field]; ok && r.Mode == authz.FieldHidden {
		return uimanifest.AccessNone
	}
	if o.pol.FileUploadAllowed(o.sub, object, field) {
		return uimanifest.AccessWrite
	}
	return uimanifest.AccessRead
}

// ActionAllowed 按 registry 第 ⑤ 步的能力级授权判定动作（第 8.4 节，ADR-050）：对象级动作的能力 ID 为
// <app>.<object>.<动作>，应用级为 <app>.<动作>；行范围与 when 在执行时判定。
func (o *manifestObjectPerms) ActionAllowed(object, name string) bool {
	id := o.pol.AppKey + "." + name
	if object != "" {
		if !o.Readable(object) {
			return false
		}
		id = o.pol.AppKey + "." + object + "." + name
	}
	return o.pol.CapabilityAllowed(o.sub, id)
}

// VerbAllowed 报告对象上是否存在授予 verb 的角色条目（第 8.4 节能力级授权；行范围在执行时判定）：
// 组成明细能否编辑按父对象 update，转换按钮另需目标对象 create（ADR-060、ADR-066）。
func (o *manifestObjectPerms) VerbAllowed(object, verb string) bool {
	return o.pol.Allowed(o.sub, object, verb)
}
