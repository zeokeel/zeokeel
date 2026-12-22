package dsl

import (
	"slices"
	"strings"
)

// Restrict 返回只含对象 objects 的应用视图（ADR-512，按对象生成能力参数）：对象、以它们为源的过账与转换、
// 它们的打印模板按原顺序保留，其余资源原样共享；按名字查找对象、角色、主对象与 Action 仍在完整应用中进行。
// 视图与原应用共享资源，只读。
func (a *App) Restrict(objects []string) *App {
	set := make(map[string]bool, len(objects))
	for _, n := range objects {
		set[n] = true
	}
	base := a
	if a.base != nil {
		base = a.base
	}
	r := &App{Key: a.Key, Application: a.Application, Roles: a.Roles, Workflows: a.Workflows, Approvals: a.Approvals,
		Actions: a.Actions, Scripts: a.Scripts, Forms: a.Forms, Views: a.Views, Navigation: a.Navigation, Prompts: a.Prompts,
		Connectors: a.Connectors, Inbounds: a.Inbounds, PublicForms: a.PublicForms, docs: a.docs, group: a.group, base: base}
	for _, o := range a.Objects {
		if set[o.Metadata.Name] {
			r.Objects = append(r.Objects, o)
		}
	}
	for _, p := range a.Postings {
		if set[p.Spec.Object] {
			r.Postings = append(r.Postings, p)
		}
	}
	for _, c := range a.Conversions {
		if set[c.Spec.From] {
			r.Conversions = append(r.Conversions, c)
		}
	}
	for _, p := range a.PrintTemplates {
		if set[p.Spec.Object] {
			r.PrintTemplates = append(r.PrintTemplates, p)
		}
	}
	return r
}

// ContentOrder 返回按 dsl.Content 的资源顺序（每类按名字）排列的应用视图：与从 content 还原（AppFromContent）
// 得到的资源顺序相同，供结果与顺序有关的编译（如 RLS 策略）直接使用已校验的 DSL（ADR-512）。视图与原应用共享资源，只读。
func (a *App) ContentOrder() *App {
	base := a
	if a.base != nil {
		base = a.base
	}
	return &App{Key: a.Key, Application: a.Application, Navigation: a.Navigation, docs: a.docs, group: a.group, base: base,
		Objects:        byName(a.Objects, func(x *Object) string { return x.Metadata.Name }),
		Roles:          byName(a.Roles, func(x *Role) string { return x.Metadata.Name }),
		Workflows:      byName(a.Workflows, func(x *Workflow) string { return x.Metadata.Name }),
		Approvals:      byName(a.Approvals, func(x *Approval) string { return x.Metadata.Name }),
		Actions:        byName(a.Actions, func(x *Action) string { return x.Metadata.Name }),
		Scripts:        byName(a.Scripts, func(x *Script) string { return x.Metadata.Name }),
		Forms:          byName(a.Forms, func(x *Form) string { return x.Metadata.Name }),
		Views:          byName(a.Views, func(x *View) string { return x.Metadata.Name }),
		Prompts:        byName(a.Prompts, func(x *Prompt) string { return x.Metadata.Name }),
		Connectors:     byName(a.Connectors, func(x *Connector) string { return x.Metadata.Name }),
		Postings:       byName(a.Postings, func(x *Posting) string { return x.Metadata.Name }),
		Conversions:    byName(a.Conversions, func(x *Conversion) string { return x.Metadata.Name }),
		Inbounds:       byName(a.Inbounds, func(x *Inbound) string { return x.Metadata.Name }),
		PublicForms:    byName(a.PublicForms, func(x *PublicForm) string { return x.Metadata.Name }),
		PrintTemplates: byName(a.PrintTemplates, func(x *PrintTemplate) string { return x.Metadata.Name }),
	}
}

func byName[T any](xs []T, name func(T) string) []T {
	out := slices.Clone(xs)
	slices.SortStableFunc(out, func(x, y T) int { return strings.Compare(name(x), name(y)) })
	return out
}
