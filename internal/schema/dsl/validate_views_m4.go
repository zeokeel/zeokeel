package dsl

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// 透视 / 甘特 / 树视图与多来源仪表盘部件的引用检查（第 5.11 节，ADR-088）。

// ExprComputed 是多来源仪表盘部件的计算列（ADR-088）：变量为各来源的指标别名（double），结果 double。
// 检查时把别名改写为 self.<别名>，以 self 字段表送检。
const ExprComputed ExprKind = "dashboard_computed"

// 多来源部件至多 4 个来源（ADR-088）。
const maxWidgetSources = 4

// checkViewM4 检查 pivot / gantt / tree 配置与仪表盘部件的 object、sources、join、computed。
func (v *validator) checkViewM4(d *Document, o *Object, sp ViewSpec) {
	if p := sp.Pivot; p != nil {
		v.checkPivot(d, o, "/spec/pivot", p)
	}
	if g := sp.Gantt; g != nil {
		v.checkGantt(d, o, g)
	}
	if t := sp.Tree; t != nil {
		v.checkTree(d, o, t)
	}
	if db := sp.Dashboard; db != nil {
		for i := range db.Widgets {
			v.checkWidget(d, o, fmt.Sprintf("/spec/dashboard/widgets/%d", i), &db.Widgets[i])
		}
	}
}

// fieldType 返回字段（含系统时间列）的逻辑类型；不存在时 ok 为 false。
func fieldType(o *Object, name string) (LogicalType, bool) {
	if f := o.Field(name); f != nil {
		lt, _ := f.LogicalType()
		return lt, true
	}
	switch name {
	case "created_at", "updated_at":
		return TypeDatetime, true
	}
	return "", hasField(o, name)
}

// checkGroup 检查一个分组：字段存在；日期截断只用于 date / datetime。
func (v *validator) checkGroup(d *Document, o *Object, ptr string, g GroupBy) {
	lt, ok := fieldType(o, g.Field)
	if !ok {
		v.refErr(d, ptr, "对象 %s 没有字段 %q", o.Metadata.Name, g.Field)
		return
	}
	if g.Trunc != "" && lt != TypeDate && lt != TypeDatetime {
		v.refErr(d, ptr+"/trunc", "字段 %q 不是日期类型，不能按 %s 截断", g.Field, g.Trunc)
	}
}

// checkMetrics 检查指标：sum / avg 需要数值字段，min / max 需要数值或日期字段，别名不重复。
// seen 跨来源共享（多来源部件的指标别名都是计算列的变量）。
func (v *validator) checkMetrics(d *Document, o *Object, ptr string, ms []Metric, seen map[string]bool) {
	for i, m := range ms {
		mp := fmt.Sprintf("%s/%d", ptr, i)
		if seen[m.As] {
			v.refErr(d, mp+"/as", "指标别名 %q 重复", m.As)
		}
		seen[m.As] = true
		if m.Field == "" {
			if m.Fn != "count" {
				v.refErr(d, mp+"/field", "%s 需要 field", m.Fn)
			}
			continue
		}
		lt, ok := fieldType(o, m.Field)
		if !ok {
			v.refErr(d, mp+"/field", "对象 %s 没有字段 %q", o.Metadata.Name, m.Field)
			continue
		}
		switch m.Fn {
		case "sum", "avg":
			if !isNumericType(lt) {
				v.refErr(d, mp+"/field", "%s 只适用于数值字段，%q 是 %s", m.Fn, m.Field, lt)
			}
		case "min", "max":
			if !isNumericType(lt) && lt != TypeDate && lt != TypeDatetime {
				v.refErr(d, mp+"/field", "%s 只适用于数值或日期字段，%q 是 %s", m.Fn, m.Field, lt)
			}
		}
	}
}

func (v *validator) checkPivot(d *Document, o *Object, ptr string, p *PivotView) {
	for i, g := range p.Rows {
		v.checkGroup(d, o, fmt.Sprintf("%s/rows/%d", ptr, i), g)
	}
	for i, g := range p.Columns {
		v.checkGroup(d, o, fmt.Sprintf("%s/columns/%d", ptr, i), g)
	}
	if n := len(p.Rows) + len(p.Columns); n > 3 {
		v.refErr(d, ptr, "行与列的分组合计至多 3 个，实际 %d 个", n)
	}
	v.checkMetrics(d, o, ptr+"/metrics", p.Metrics, map[string]bool{})
}

// sameObjectField 检查字段是本对象指向自身的 ref / multiref。
func (v *validator) sameObjectField(d *Document, o *Object, ptr, name string, want LogicalType) {
	f := o.Field(name)
	if f == nil {
		v.refErr(d, ptr, "对象 %s 没有字段 %q", o.Metadata.Name, name)
		return
	}
	lt, _ := f.LogicalType()
	if lt != want {
		v.refErr(d, ptr, "字段 %q 必须是 %s 类型", name, want)
		return
	}
	if f.XRef == nil || f.XRef.Object != o.Metadata.Name || (f.XRef.App != "" && f.XRef.App != v.app.Key) {
		v.refErr(d, ptr, "字段 %q 必须指向本对象 %s", name, o.Metadata.Name)
	}
}

func (v *validator) typedField(d *Document, o *Object, ptr, name string, types ...LogicalType) {
	lt, ok := fieldType(o, name)
	if !ok {
		v.refErr(d, ptr, "对象 %s 没有字段 %q", o.Metadata.Name, name)
		return
	}
	if !contains(types, lt) {
		v.refErr(d, ptr, "字段 %q 必须是 %v 类型", name, types)
	}
}

func (v *validator) checkGantt(d *Document, o *Object, g *GanttView) {
	v.typedField(d, o, "/spec/gantt/startField", g.StartField, TypeDate, TypeDatetime)
	v.typedField(d, o, "/spec/gantt/endField", g.EndField, TypeDate, TypeDatetime)
	if g.TitleField != "" && !hasField(o, g.TitleField) {
		v.refErr(d, "/spec/gantt/titleField", "对象 %s 没有字段 %q", o.Metadata.Name, g.TitleField)
	}
	if g.ProgressField != "" {
		v.typedField(d, o, "/spec/gantt/progressField", g.ProgressField, TypePercent, TypeInteger)
	}
	if g.DependsOnField != "" {
		v.sameObjectField(d, o, "/spec/gantt/dependsOnField", g.DependsOnField, TypeMultiref)
	}
	if g.ParentField != "" {
		v.sameObjectField(d, o, "/spec/gantt/parentField", g.ParentField, TypeRef)
	}
	if g.GroupBy != "" && !hasField(o, g.GroupBy) {
		v.refErr(d, "/spec/gantt/groupBy", "对象 %s 没有字段 %q", o.Metadata.Name, g.GroupBy)
	}
}

func (v *validator) checkTree(d *Document, o *Object, t *TreeView) {
	v.sameObjectField(d, o, "/spec/tree/parentField", t.ParentField, TypeRef)
	if t.TitleField != "" && !hasField(o, t.TitleField) {
		v.refErr(d, "/spec/tree/titleField", "对象 %s 没有字段 %q", o.Metadata.Name, t.TitleField)
	}
	v.fieldList(d, o, "/spec/tree/columns", t.Columns, true)
	if t.OrderBy != "" && !hasField(o, t.OrderBy) {
		v.refErr(d, "/spec/tree/orderBy", "对象 %s 没有字段 %q", o.Metadata.Name, t.OrderBy)
	}
}

// aggGroups 读出 aggregate 参数中的 groupBy（字段名或 {field, trunc}）。
func aggGroups(agg map[string]any) []GroupBy {
	list, _ := agg["groupBy"].([]any)
	out := make([]GroupBy, 0, len(list))
	for _, x := range list {
		switch g := x.(type) {
		case string:
			out = append(out, GroupBy{Field: g})
		case map[string]any:
			f, _ := g["field"].(string)
			tr, _ := g["trunc"].(string)
			out = append(out, GroupBy{Field: f, Trunc: tr})
		}
	}
	return out
}

// aggMetrics 读出 aggregate 参数中的 metrics。
func aggMetrics(agg map[string]any) []Metric {
	list, _ := agg["metrics"].([]any)
	out := make([]Metric, 0, len(list))
	for _, x := range list {
		m, _ := x.(map[string]any)
		fn, _ := m["fn"].(string)
		f, _ := m["field"].(string)
		as, _ := m["as"].(string)
		out = append(out, Metric{Fn: fn, Field: f, As: as})
	}
	return out
}

func (v *validator) checkWidget(d *Document, view *Object, ptr string, w *Widget) {
	o := view
	if w.Object != "" {
		if o = v.app.Object(w.Object); o == nil {
			v.refErr(d, ptr+"/object", "对象 %q 不存在", w.Object)
			return
		}
	}
	if w.Type == "pivot" {
		if w.Pivot == nil || w.Aggregate != nil || w.Sources != nil {
			v.refErr(d, ptr, "pivot 部件需要 pivot 配置，且不能同时给出 aggregate 或 sources")
			return
		}
		v.checkPivot(d, o, ptr+"/pivot", w.Pivot)
		return
	}
	if w.Pivot != nil {
		v.refErr(d, ptr, "只有 type 为 pivot 的部件才能给出 pivot 配置")
		return
	}
	switch {
	case w.Sources == nil && w.Aggregate == nil:
		v.refErr(d, ptr, "部件需要 aggregate（单个对象）或 sources（多个来源）")
	case w.Sources != nil && w.Aggregate != nil:
		v.refErr(d, ptr, "aggregate 与 sources 只能二选一")
	case w.Sources != nil:
		v.checkSources(d, ptr, w)
	default:
		if w.Join != "" || len(w.Computed) > 0 {
			v.refErr(d, ptr, "join 与 computed 只用于多来源部件（sources）")
		}
		v.checkWidgetAggregate(d, o, ptr+"/aggregate", w.Aggregate, map[string]bool{})
	}
}

// checkWidgetAggregate 检查部件的一组 aggregate 参数：分组与指标字段（与多来源一致），
// 以及按该对象 aggregate 能力的 inputSchema 检查（未知参数、类型、范围，ADR-509）。
func (v *validator) checkWidgetAggregate(d *Document, o *Object, ap string, agg map[string]any, seen map[string]bool) {
	for j, g := range aggGroups(agg) {
		v.checkGroup(d, o, fmt.Sprintf("%s/groupBy/%d", ap, j), g)
	}
	v.checkMetrics(d, o, ap+"/metrics", aggMetrics(agg), seen)
	if v.app.Key != "" {
		capID := v.app.Key + "." + o.Metadata.Name + ".aggregate"
		v.checkArgsSchema(d, ap, agg, capID, v.ownInputSchemas()[capID])
	}
}

func (v *validator) checkSources(d *Document, ptr string, w *Widget) {
	switch w.Type {
	case "table", "bar", "line":
	default:
		v.refErr(d, ptr+"/type", "多来源部件只能是 table、bar 或 line，不能是 %s", w.Type)
	}
	if n := len(w.Sources); n == 0 || n > maxWidgetSources {
		v.refErr(d, ptr+"/sources", "来源个数应为 1–%d，实际 %d", maxWidgetSources, n)
	}
	aliases := make([]string, 0, len(w.Sources))
	for a := range w.Sources {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	seen := map[string]bool{}
	var groups []GroupBy
	for i, a := range aliases {
		s := w.Sources[a]
		sp := ptr + "/sources/" + escapePtr(a)
		o := v.app.Object(s.Object)
		if o == nil {
			v.refErr(d, sp+"/object", "对象 %q 不存在", s.Object)
			continue
		}
		gs := aggGroups(s.Aggregate)
		v.checkWidgetAggregate(d, o, sp+"/aggregate", s.Aggregate, seen)
		if i == 0 {
			groups = gs
		} else if !reflect.DeepEqual(groups, gs) {
			v.refErr(d, sp+"/aggregate/groupBy", "各来源的 groupBy 必须相同（按 join 对齐）")
		}
	}
	if len(w.Sources) > 1 || w.Join != "" {
		ok := false
		for _, g := range groups {
			ok = ok || g.Field == w.Join
		}
		if !ok {
			v.refErr(d, ptr+"/join", "join 字段 %q 必须出现在各来源的 groupBy 中", w.Join)
		}
	}
	for i, c := range w.Computed {
		if seen[c.As] {
			v.refErr(d, fmt.Sprintf("%s/computed/%d/as", ptr, i), "计算列别名 %q 与指标或其他计算列重复", c.As)
		}
		seen[c.As] = true
	}
}

// computedVars 返回多来源部件中计算列可用的变量（各来源的指标别名）。
func computedVars(w *Widget) map[string]bool {
	out := map[string]bool{}
	for _, s := range w.Sources {
		for _, m := range aggMetrics(s.Aggregate) {
			out[m.As] = true
		}
	}
	return out
}

// checkComputed 在第 6 步检查各视图中多来源部件的计算列。
func (v *validator) checkComputed(check func(*Document, string, ExprRequest) (ExprInfo, bool)) {
	for _, vw := range v.app.Views {
		db := vw.Spec.Dashboard
		if db == nil {
			continue
		}
		d := v.doc(vw)
		for i := range db.Widgets {
			w := &db.Widgets[i]
			if len(w.Computed) == 0 {
				continue
			}
			vars := computedVars(w)
			self := make(map[string]Field, len(vars))
			for n := range vars {
				self[n] = Field{Type: "double", Logical: string(TypeDecimal)}
			}
			for j, c := range w.Computed {
				check(d, fmt.Sprintf("/spec/dashboard/widgets/%d/computed/%d/expr", i, j), ExprRequest{
					Expr: rewriteComputed(c.Expr, vars), Kind: ExprComputed, Result: "double", Vars: []string{"self"}, Self: self})
			}
		}
	}
}

// rewriteComputed 把表达式中独立出现的变量名（不在字符串字面量中、前面不是 "."）改写为 self.<名>。
func rewriteComputed(src string, vars map[string]bool) string {
	var b strings.Builder
	isIdent := func(c byte, first bool) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (!first && c >= '0' && c <= '9')
	}
	prevDot := func(i int) bool {
		for j := i - 1; j >= 0; j-- {
			switch src[j] {
			case ' ', '\t', '\n', '\r':
				continue
			case '.':
				return true
			}
			return false
		}
		return false
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			if j < len(src) {
				j++
			}
			b.WriteString(src[i:j])
			i = j
		case isIdent(c, true):
			j := i + 1
			for j < len(src) && isIdent(src[j], false) {
				j++
			}
			w := src[i:j]
			if vars[w] && !prevDot(i) {
				b.WriteString("self.")
			}
			b.WriteString(w)
			i = j
		case c >= '0' && c <= '9':
			// 数字字面量（含 1e5、0x1F 这样的后缀）整体跳过
			j := i + 1
			for j < len(src) && (isIdent(src[j], false) || src[j] == '.') {
				j++
			}
			b.WriteString(src[i:j])
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}
