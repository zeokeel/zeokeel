package dsl

import "sort"

// ResourceKey 返回资源的 "<Kind>/<name>"。
func ResourceKey(kind Kind, name string) string { return string(kind) + "/" + name }

// References 返回资源级引用关系（第 5.16 节第 5 步检查的同一组引用，粒度到资源）：键与值均为 "<Kind>/<name>"，
// 只包含 docs 中存在的目标资源，不含自身；值按字典序排序。AI 构建助手据此计算提议各项的 requires（第 14.3.3 节）。
// 类型化解码失败的文档不产生引用。
func References(docs []*Document) map[string][]string {
	exists := map[string]bool{}
	for _, d := range docs {
		exists[ResourceKey(d.Kind(), d.Name())] = true
	}
	out := map[string][]string{}
	for _, d := range docs {
		self := ResourceKey(d.Kind(), d.Name())
		set := map[string]bool{}
		add := func(kind Kind, name string) {
			if k := ResourceKey(kind, name); name != "" && name != "*" && k != self && exists[k] {
				set[k] = true
			}
		}
		switch r := d.Resource.(type) {
		case *Object:
			if r.Spec.Schema != nil {
				for _, p := range r.Spec.Schema.Properties {
					if p.Schema != nil && p.Schema.XRef != nil && p.Schema.XRef.App == "" {
						add(KindObject, p.Schema.XRef.Object)
					}
				}
			}
			for _, rel := range r.Spec.Relations {
				add(KindObject, rel.Object)
			}
			if sm := r.Spec.StateMachine; sm != nil {
				for _, t := range sm.Transitions {
					if t.Approval != nil {
						add(KindApproval, t.Approval.Name)
					}
					for _, role := range t.Roles {
						add(KindRole, role)
					}
				}
			}
		case *Role:
			for _, p := range r.Spec.Permissions {
				for _, o := range p.Objects {
					add(KindObject, o)
				}
			}
			for _, a := range r.Spec.AppActions {
				add(KindAction, a)
			}
		case *Approval:
			add(KindObject, r.Spec.Object)
			addAll := func(list []Assignee) {
				for _, a := range list {
					add(KindRole, a.Role)
					if a.RoleInDepartment != nil {
						add(KindRole, a.RoleInDepartment.Role)
					}
				}
			}
			for _, s := range r.Spec.Steps {
				addAll(s.Assignees)
				addAll(s.CC)
				for _, b := range s.Parallel {
					addAll(b.Assignees)
				}
			}
		case *Action:
			add(KindObject, r.Spec.Object)
			add(KindWorkflow, r.Spec.Run.Workflow)
			add(KindScript, r.Spec.Run.Script)
		case *Form:
			add(KindObject, r.Spec.Object)
		case *View:
			add(KindObject, r.Spec.Object)
			for _, a := range r.Spec.Actions {
				add(KindAction, a)
			}
		case *Navigation:
			var walk func(items []NavItem)
			walk = func(items []NavItem) {
				for _, it := range items {
					add(KindView, it.View)
					add(KindObject, it.Object)
					walk(it.Children)
				}
			}
			walk(r.Spec.Items)
		}
		if len(set) == 0 {
			continue
		}
		list := make([]string, 0, len(set))
		for k := range set {
			list = append(list, k)
		}
		sort.Strings(list)
		out[self] = list
	}
	return out
}
