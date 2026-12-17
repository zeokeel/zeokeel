// Package adapt 是 zeokeel 装配使用的模块间适配器（第 3.3 节注入边）：把 DSL 与物理模型转换为
// authz、data 的输入，实现 schema 的 PolicyCompiler、dsl 的 ExprChecker、data 的 Decider 与 expr 的 Org。
package adapt

import (
	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// AuthzInput 把已校验的 DSL 转换为权限编译的输入（第 8 章；schema → authz 注入边）。
func AuthzInput(app *dsl.App) authz.AppInput {
	in := authz.AppInput{Key: app.Key}
	if app.Application != nil {
		in.TimeZone = app.Application.Spec.Timezone
	}
	for _, a := range app.AppActions() {
		in.AppActions = append(in.AppActions, a.Metadata.Name)
	}
	for _, o := range app.Objects {
		oi := authz.ObjectInput{Name: o.Metadata.Name, ID: o.Metadata.ID, Title: o.Metadata.Title}
		if c := o.Spec.Company; c != nil { // 组织内多公司（ADR-095）
			oi.CompanyField = c.Field
		}
		if o.Spec.Schema != nil {
			for _, p := range o.Spec.Schema.Properties {
				lt, _ := p.Schema.LogicalType()
				f := authz.FieldInput{Name: p.Name, Type: string(lt), Computed: p.Schema.IsComputed()}
				if p.Schema.MaxLength != nil {
					f.MaxLength = *p.Schema.MaxLength
				}
				if p.Schema.MaxItems != nil {
					f.MaxItems = *p.Schema.MaxItems
				}
				oi.Fields = append(oi.Fields, f)
			}
		}
		if sm := o.Spec.StateMachine; sm != nil {
			oi.StateField = sm.Field
			for _, t := range sm.Transitions {
				oi.Transitions = append(oi.Transitions, authz.TransitionInput{Name: t.Name, Roles: t.Roles})
			}
		}
		for _, a := range app.ObjectActions(o.Metadata.Name) {
			oi.Actions = append(oi.Actions, a.Metadata.Name)
		}
		// 转换以源对象上的同名动作授权（ADR-066）
		for _, c := range app.ObjectConversions(o.Metadata.Name) {
			oi.Actions = append(oi.Actions, c.Metadata.Name)
		}
		// 组成明细的读写权限随单据（ADR-060）
		if parent, rn := app.Owner(o.Metadata.Name); parent != nil {
			oi.Parent = &authz.ParentInput{Object: parent.Metadata.Name, FK: parent.Spec.Relations[rn].Field}
		}
		in.Objects = append(in.Objects, oi)
	}
	for _, r := range app.Roles {
		ri := authz.RoleInput{Name: r.Metadata.Name, ID: r.Metadata.ID, Title: r.Metadata.Title, AppActions: r.Spec.AppActions,
			ScopedByDept: r.Spec.ScopedByDepartment, Default: r.Spec.Default}
		for _, p := range r.Spec.Permissions {
			pi := authz.PermissionInput{Objects: p.Objects, Actions: p.Actions, When: p.When}
			for _, row := range p.Rows {
				pi.Rows = append(pi.Rows, authz.RowInput{Scope: row.Scope, Field: row.Field, Filter: row.Filter,
					IncludeChildren: row.IncludeChildren, IncludeSubsidiaries: row.IncludeSubsidiaries})
			}
			if p.Fields != nil {
				pi.Deny, pi.ReadOnly = p.Fields.Deny, p.Fields.ReadOnly
			}
			ri.Permissions = append(ri.Permissions, pi)
		}
		in.Roles = append(in.Roles, ri)
	}
	return in
}
