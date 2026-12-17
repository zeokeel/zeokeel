package adapt

import (
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// linkDocuments 填写单据引擎（ADR-060～066）的模型：组成关系与反向指针、过账、转换，以及跨对象预取依赖。
func linkDocuments(app *dsl.App, out *model.App) error {
	for _, ob := range app.Objects {
		mo := out.Object(ob.Metadata.Name)
		for _, rn := range ob.Compositions() {
			rel := ob.Spec.Relations[rn]
			child := out.Object(rel.Object)
			if child == nil {
				return fmt.Errorf("对象 %s 的组成关系 %s：明细对象 %s 不存在", ob.Metadata.Name, rn, rel.Object)
			}
			c := &model.Composition{Name: rn, Title: rel.Title, Parent: mo, ParentName: mo.Name, Child: child, ChildName: child.Name,
				FK: rel.Field, Min: rel.Min(), Max: rel.Max(), EditableWhen: rel.EditableWhen, OrderBy: rel.OrderBy}
			mo.Compositions = append(mo.Compositions, c)
			child.Parent = c
		}
	}
	for _, p := range app.Postings {
		src := out.Object(p.Spec.Object)
		if src == nil {
			return fmt.Errorf("过账 %s：源对象 %s 不存在", p.Metadata.Name, p.Spec.Object)
		}
		mp := &model.Posting{ID: p.Metadata.ID, Name: p.Metadata.Name, Title: p.Metadata.Title, Object: p.Spec.Object, On: p.Spec.On,
			ReverseOn: p.Spec.ReverseOn, For: p.Spec.For, Where: p.Spec.Where, Target: p.Spec.Target, Key: p.Spec.Key,
			Increment: p.Spec.Increment, Set: p.Spec.Set, Create: p.Spec.Create}
		src.Postings = append(src.Postings, mp)
		if out.PostingsByTarget == nil {
			out.PostingsByTarget = map[string][]*model.Posting{}
		}
		out.PostingsByTarget[mp.Target] = append(out.PostingsByTarget[mp.Target], mp)
	}
	for _, c := range app.Conversions {
		src := out.Object(c.Spec.From)
		if src == nil {
			return fmt.Errorf("转换 %s：源对象 %s 不存在", c.Metadata.Name, c.Spec.From)
		}
		mc := &model.Conversion{ID: c.Metadata.ID, Name: c.Metadata.Name, Title: c.Metadata.Title, From: c.Spec.From, To: c.Spec.To,
			When: c.Spec.When, Map: c.Spec.Map, ReverseOn: c.Spec.ReverseOn}
		if c.Spec.UI != nil {
			mc.ConfirmText = c.Spec.UI.ConfirmText
		}
		if l := c.Spec.Lines; l != nil {
			ml := &model.ConvLines{From: l.From, To: l.To, Where: l.Where, Map: l.Map}
			if q := l.Quantity; q != nil {
				ml.Source, ml.Converted, ml.Target = q.Source, q.Converted, q.Target
			}
			for _, k := range slices.Sorted(maps.Keys(l.Map)) {
				if l.Map[k] == "line.id" {
					ml.SourceRef = k
					break
				}
			}
			mc.Lines = ml
		}
		src.Conversions = append(src.Conversions, mc)
		if out.Converted == nil {
			out.Converted = map[string][]*model.Conversion{}
		}
		out.Converted[mc.To] = append(out.Converted[mc.To], mc)
	}
	for _, ob := range app.Objects {
		if err := crossDeps(app, ob, out.Object(ob.Metadata.Name)); err != nil {
			return fmt.Errorf("对象 %s: %w", ob.Metadata.Name, err)
		}
	}
	return nil
}

// crossDeps 预计算对象服务端表达式用到的跨对象字段（第 7.5 节 10a）：校验、约束、守卫、审批条件，
// 以及带值字段的来源字段；以本对象为源的过账、转换表达式中的 ref 也计入源对象。
func crossDeps(app *dsl.App, ob *dsl.Object, mo *model.Object) error {
	refs := map[string]map[string]bool{}
	kids := map[string]map[string]bool{}
	merge := func(dst map[string]map[string]bool, src map[string][]string) {
		for k, fs := range src {
			if dst[k] == nil {
				dst[k] = map[string]bool{}
			}
			for _, f := range fs {
				dst[k][f] = true
			}
		}
	}
	add := func(src string) error {
		if src == "" {
			return nil
		}
		r, c, err := expr.ParseCrossRefs(src)
		if err != nil {
			return fmt.Errorf("表达式 %q：%w", src, err)
		}
		merge(refs, r)
		merge(kids, c)
		return nil
	}
	var srcs []string
	rule := func(rs []dsl.ValidationRule) {
		for _, r := range rs {
			srcs = append(srcs, r.Rule, r.MessageExpression)
		}
	}
	if s := ob.Spec.Schema; s != nil {
		rule(s.XValidations)
		for _, p := range s.Properties {
			rule(p.Schema.XValidations)
			if lk := p.Schema.XLookup; lk != nil {
				merge(refs, map[string][]string{lk.Ref: {lk.Field}})
			}
		}
	}
	for _, c := range ob.Spec.Constraints {
		srcs = append(srcs, c.Rule, c.MessageExpression)
	}
	if sm := ob.Spec.StateMachine; sm != nil {
		for _, t := range sm.Transitions {
			srcs = append(srcs, t.Guard)
			if t.Approval != nil {
				srcs = append(srcs, t.Approval.When)
			}
		}
	}
	// Role.when 与审批条件同样在服务端对本对象记录求值
	for _, r := range app.Roles {
		for _, p := range r.Spec.Permissions {
			if p.When != "" && (slices.Contains(p.Objects, ob.Metadata.Name) || slices.Contains(p.Objects, "*")) {
				srcs = append(srcs, p.When)
			}
		}
	}
	for _, ap := range app.Approvals {
		if ap.Spec.Object != ob.Metadata.Name {
			continue
		}
		for _, st := range ap.Spec.Steps {
			srcs = append(srcs, st.When)
			for _, as := range st.Assignees {
				srcs = append(srcs, as.ManagerOf, as.DepartmentLeaderOf, as.Expr)
			}
		}
	}
	for _, p := range app.Postings {
		if p.Spec.Object == ob.Metadata.Name {
			srcs = append(srcs, p.Spec.Where)
			for _, m := range []map[string]string{p.Spec.Key, p.Spec.Increment, p.Spec.Set} {
				srcs = append(srcs, slices.Collect(maps.Values(m))...)
			}
		}
	}
	for _, c := range app.ObjectConversions(ob.Metadata.Name) {
		srcs = append(srcs, c.Spec.When)
		srcs = append(srcs, slices.Collect(maps.Values(c.Spec.Map))...)
		if l := c.Spec.Lines; l != nil {
			srcs = append(srcs, l.Where)
			srcs = append(srcs, slices.Collect(maps.Values(l.Map))...)
		}
	}
	for _, s := range srcs {
		if err := add(s); err != nil {
			return err
		}
	}
	// 只保留本对象确有的 ref 字段、父记录与组成关系（作用于多个对象的 Role.when 可能引用别的对象的字段）
	for k := range refs {
		f := mo.Field(k)
		if !(k == model.LookupParent && mo.Parent != nil) && (f == nil || f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp()) {
			delete(refs, k)
		}
	}
	for k := range kids {
		if mo.Composition(k) == nil {
			delete(kids, k)
		}
	}
	mo.RefDeps, mo.ChildDeps = setMap(refs), setMap(kids)
	return nil
}

func setMap(m map[string]map[string]bool) map[string][]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string][]string, len(m))
	for k, fs := range m {
		l := make([]string, 0, len(fs))
		for f := range fs {
			l = append(l, f)
		}
		sort.Strings(l)
		out[k] = l
	}
	return out
}
