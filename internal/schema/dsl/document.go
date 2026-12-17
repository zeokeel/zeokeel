package dsl

import (
	"fmt"
	"slices"
	"sort"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 单据引擎（ADR-060～066）的校验：组成关系、对象级约束、带值、过账、转换，以及跨对象表达式变量。

// Owner 返回拥有明细对象 child 的组成关系：父对象与关系名；child 不是任何组成关系的明细时返回 nil。
// 一个明细只能属于一个组成关系（重复时取第一个，校验第 5 步报错）。
func (a *App) Owner(child string) (*Object, string) {
	for _, o := range a.Objects {
		for _, rn := range sortedRelationNames(o) {
			if rel := o.Spec.Relations[rn]; rel.Composition && rel.Object == child {
				return o, rn
			}
		}
	}
	return nil, ""
}

// Compositions 返回对象 o 的组成关系名（排序）。
func (o *Object) Compositions() []string {
	var out []string
	for _, rn := range sortedRelationNames(o) {
		if o.Spec.Relations[rn].Composition {
			out = append(out, rn)
		}
	}
	return out
}

// ObjectConversions 返回以对象 obj 为源的转换。
func (a *App) ObjectConversions(obj string) []*Conversion {
	var out []*Conversion
	for _, c := range a.Conversions {
		if c.Spec.From == obj {
			out = append(out, c)
		}
	}
	return out
}

func sortedRelationNames(o *Object) []string {
	out := make([]string, 0, len(o.Spec.Relations))
	for rn := range o.Spec.Relations {
		out = append(out, rn)
	}
	sort.Strings(out)
	return out
}

func isNumericType(lt LogicalType) bool {
	return lt == TypeInteger || lt == TypeDecimal || lt == TypeMoney || lt == TypePercent
}

func logicalOf(s *Schema) LogicalType {
	if s == nil {
		return ""
	}
	lt, _ := s.LogicalType()
	return lt
}

// checkDocumentShape：第 3 步中单据引擎相关的形状与功能开关。
func (v *validator) checkDocumentShape() {
	a := v.app
	for _, o := range a.Objects {
		d := v.doc(o)
		for _, rn := range sortedRelationNames(o) {
			rel := o.Spec.Relations[rn]
			rp := "/spec/relations/" + escapePtr(rn)
			if rel.Composition {
				v.unsupported(FeatureComposition, d, rp+"/composition")
				if rel.MinItems != nil && rel.MaxItems != nil && *rel.MinItems > *rel.MaxItems {
					v.errorf(CodeSemantic, d, rp+"/minItems", "minItems（%d）不能大于 maxItems（%d）", *rel.MinItems, *rel.MaxItems)
				}
				if rel.MinItems != nil && rel.MaxItems == nil && *rel.MinItems > CompositionDefaultMaxItems {
					v.errorf(CodeSemantic, d, rp+"/minItems", "minItems（%d）不能大于 maxItems（缺省 %d）", *rel.MinItems, CompositionDefaultMaxItems)
				}
				continue
			}
			for _, k := range []struct {
				key string
				set bool
			}{{"minItems", rel.MinItems != nil}, {"maxItems", rel.MaxItems != nil}, {"editableWhen", rel.EditableWhen != ""},
				{"orderBy", len(rel.OrderBy) > 0}} {
				if k.set {
					v.errorf(CodeSemantic, d, rp+"/"+k.key, "%s 只用于组成关系（composition: true）", k.key)
				}
			}
		}
		if len(o.Spec.Constraints) > 0 {
			v.unsupported(FeatureConstraints, d, "/spec/constraints")
			names := map[string]bool{}
			for i, c := range o.Spec.Constraints {
				cp := fmt.Sprintf("/spec/constraints/%d", i)
				if err := naming.CheckAPIName(c.Name); err != nil {
					v.errorf(CodeName, d, cp+"/name", "%v", err)
				} else if names[c.Name] {
					v.errorf(CodeDuplicate, d, cp+"/name", "约束重名：%q", c.Name)
				}
				names[c.Name] = true
				if c.Message == "" && c.MessageExpression == "" {
					v.errorf(CodeSemantic, d, cp, "约束必须给出 message 或 messageExpression（失败时展示给用户的业务提示）")
				}
			}
		}
		for i, ix := range o.Spec.Indexes {
			if ix.NullsNotDistinct && !ix.Unique {
				v.errorf(CodeSemantic, d, fmt.Sprintf("/spec/indexes/%d/nullsNotDistinct", i), "nullsNotDistinct 只用于 unique 索引")
			}
		}
		if o.Spec.Schema == nil {
			continue
		}
		for _, p := range o.Spec.Schema.Properties {
			if p.Schema.XLookup == nil {
				continue
			}
			fp := "/spec/schema/properties/" + escapePtr(p.Name) + "/x-zeokeel-lookup"
			v.unsupported(FeatureLookup, d, fp)
			if p.Schema.IsComputed() {
				v.errorf(CodeFieldType, d, fp, "x-zeokeel-lookup 不能用于计算字段（公式、汇总、自动编号）")
			}
		}
	}
	for _, p := range a.Postings {
		v.unsupported(FeaturePosting, v.doc(p), "/spec")
	}
	for _, c := range a.Conversions {
		v.unsupported(FeatureConversion, v.doc(c), "/spec")
	}
}

// checkConversionNames：第 4 步，转换名占用源对象的动词命名空间（与流转、对象级 Action 共享，第 5.9.1 节）。
func (v *validator) checkConversionNames() {
	a := v.app
	for _, c := range a.Conversions {
		d := v.doc(c)
		n := c.Metadata.Name
		if naming.IsGeneratedVerb(n) {
			v.errorf(CodeReserved, d, "/metadata/name", "转换名 %q 是生成动词（保留名）", n)
			continue
		}
		from := a.Object(c.Spec.From)
		if from == nil {
			continue
		}
		if from.Spec.StateMachine != nil {
			for _, t := range from.Spec.StateMachine.Transitions {
				if t.Name == n {
					v.errorf(CodeDuplicate, d, "/metadata/name", "转换名 %q 与对象 %s 的流转同名", n, from.Metadata.Name)
				}
			}
		}
		for _, ac := range a.ObjectActions(from.Metadata.Name) {
			if ac.Metadata.Name == n {
				v.errorf(CodeDuplicate, d, "/metadata/name", "转换名 %q 与对象 %s 的对象级 Action 同名", n, from.Metadata.Name)
			}
		}
	}
}

// checkDocumentRefs：第 5 步，组成关系、带值、过账、转换的引用与语义。
func (v *validator) checkDocumentRefs() {
	a := v.app
	owners := map[string]string{} // 明细对象 → "父.关系"
	for _, o := range a.Objects {
		d := v.doc(o)
		for _, rn := range o.Compositions() {
			rel := o.Spec.Relations[rn]
			rp := "/spec/relations/" + escapePtr(rn)
			if o.Field(rn) != nil {
				v.errorf(CodeSemantic, d, rp, "关系名 %q 与字段同名（单据的明细数组以关系名作为参数名）", rn)
			}
			child := a.Object(rel.Object)
			if child == nil {
				continue // 第 5 步已报告对象不存在
			}
			if prev, ok := owners[rel.Object]; ok {
				v.errorf(CodeSemantic, d, rp, "明细对象 %s 只能属于一个组成关系（已属于 %s）", rel.Object, prev)
				continue
			}
			owners[rel.Object] = o.Metadata.Name + "." + rn
			if child == o {
				v.errorf(CodeSemantic, d, rp, "组成关系的明细不能是对象自身")
				continue
			}
			if cf := child.Field(rel.Field); cf != nil && cf.XRef != nil && cf.XRef.Object == o.Metadata.Name && cf.XRef.OnDelete != "cascade" {
				v.refErr(d, rp+"/field", "组成关系的明细字段 %s.%s 必须设置 onDelete: cascade（单据删除时明细一并删除）", rel.Object, rel.Field)
			}
			v.fieldList(d, child, rp+"/orderBy", rel.OrderBy, true)
			if child.Spec.StateMachine != nil {
				v.errorf(CodeSemantic, v.doc(child), "/spec/stateMachine", "组成明细不能有自己的状态机（明细随单据 %s 一起流转）", o.Metadata.Name)
			}
		}
	}
	// 最多两层：明细不能再有组成明细
	for _, o := range a.Objects {
		if parent, rn := a.Owner(o.Metadata.Name); parent != nil {
			for _, sub := range o.Compositions() {
				v.errorf(CodeSemantic, v.doc(o), "/spec/relations/"+escapePtr(sub),
					"组成关系最多两层：%s 已是 %s.%s 的明细，不能再有组成明细", o.Metadata.Name, parent.Metadata.Name, rn)
			}
		}
	}
	// 明细的读写权限随单据：角色条目不能单独设置 rows
	for _, r := range a.Roles {
		for i, p := range r.Spec.Permissions {
			if len(p.Rows) == 0 || contains(p.Objects, "*") {
				continue
			}
			for _, n := range p.Objects {
				if parent, _ := a.Owner(n); parent != nil {
					v.errorf(CodeSemantic, v.doc(r), fmt.Sprintf("/spec/permissions/%d/rows", i),
						"%s 是 %s 的组成明细，读写权限随单据，不能单独设置 rows（只能设置 fields）", n, parent.Metadata.Name)
					break
				}
			}
		}
	}
	for _, o := range a.Objects {
		v.checkLookups(o)
	}
	for _, p := range a.Postings {
		v.checkPosting(p)
	}
	for _, c := range a.Conversions {
		v.checkConversion(c)
	}
}

func (v *validator) checkLookups(o *Object) {
	a := v.app
	if o.Spec.Schema == nil {
		return
	}
	d := v.doc(o)
	for _, p := range o.Spec.Schema.Properties {
		lk := p.Schema.XLookup
		if lk == nil {
			continue
		}
		lp := "/spec/schema/properties/" + escapePtr(p.Name) + "/x-zeokeel-lookup"
		var target *Object
		if lk.Ref == LookupParent {
			if target, _ = a.Owner(o.Metadata.Name); target == nil {
				v.refErr(d, lp+"/ref", "ref: parent 只能用于组成明细（%s 不是任何单据的明细）", o.Metadata.Name)
				continue
			}
		} else {
			rf := o.Field(lk.Ref)
			if rf == nil || rf.XRef == nil || rf.XRef.CrossApp(a.Key) || logicalOf(rf) != TypeRef {
				v.refErr(d, lp+"/ref", "%q 不是本对象的 ref 字段（或 parent）", lk.Ref)
				continue
			}
			if target = a.Object(rf.XRef.Object); target == nil {
				continue
			}
		}
		tf := target.Field(lk.Field)
		if tf == nil {
			v.refErr(d, lp+"/field", "对象 %s 没有字段 %q", target.Metadata.Name, lk.Field)
			continue
		}
		if tf.IsSensitive() || tf.IsEncrypted() {
			v.refErr(d, lp+"/field", "不能从敏感字段 %s.%s 带值", target.Metadata.Name, lk.Field)
			continue
		}
		if self, other := logicalOf(p.Schema), logicalOf(tf); !lookupCompatible(self, other) {
			v.refErr(d, lp+"/field", "类型不兼容：%s 是 %s，%s.%s 是 %s", p.Name, self, target.Metadata.Name, lk.Field, other)
		}
	}
}

// lookupCompatible：同一逻辑类型，或 money 与 decimal 互拷；文本类之间可拷。
func lookupCompatible(a, b LogicalType) bool {
	if a == b {
		return true
	}
	num := func(t LogicalType) bool { return t == TypeDecimal || t == TypeMoney }
	text := func(t LogicalType) bool { return t == TypeText || t == TypeLongtext }
	return (num(a) && num(b)) || (text(a) && text(b))
}

// transitionNames 返回对象的流转名集合。
func transitionNames(o *Object) map[string]bool {
	out := map[string]bool{}
	if sm := o.Spec.StateMachine; sm != nil {
		for _, t := range sm.Transitions {
			out[t.Name] = true
		}
	}
	return out
}

// checkTargetFields 检查写入目标对象的字段：存在、非计算字段；numeric 为 true 时还要求数值类型。
func (v *validator) checkTargetFields(d *Document, ptr string, tgt *Object, m map[string]string, numeric bool) {
	for _, k := range sortedKeys(anyMap(m)) {
		kp := ptr + "/" + escapePtr(k)
		f := tgt.Field(k)
		switch {
		case f == nil:
			v.refErr(d, kp, "对象 %s 没有字段 %q", tgt.Metadata.Name, k)
		case f.IsComputed():
			v.errorf(CodeSemantic, d, kp, "%s.%s 是计算字段（公式、汇总、自动编号），不能写入", tgt.Metadata.Name, k)
		case numeric && !isNumericType(logicalOf(f)):
			v.errorf(CodeSemantic, d, kp, "%s.%s 必须是数值字段（integer、decimal、money、percent）", tgt.Metadata.Name, k)
		}
	}
}

func (v *validator) checkPosting(p *Posting) {
	a := v.app
	d := v.doc(p)
	sp := p.Spec
	src := a.Object(sp.Object)
	if src == nil {
		v.refErr(d, "/spec/object", "源对象 %q 不存在", sp.Object)
	} else {
		trs := transitionNames(src)
		for key, names := range map[string][]string{"on": sp.On, "reverseOn": sp.ReverseOn} {
			for i, n := range names {
				if !trs[n] {
					v.refErr(d, fmt.Sprintf("/spec/%s/%d", key, i), "%q 不是对象 %s 的流转", n, sp.Object)
				}
			}
		}
		if sp.For != "" && !src.Spec.Relations[sp.For].Composition {
			v.refErr(d, "/spec/for", "%q 不是对象 %s 的组成关系", sp.For, sp.Object)
		}
	}
	tgt := a.Object(sp.Target)
	if tgt == nil {
		v.refErr(d, "/spec/target", "目标对象 %q 不存在", sp.Target)
		return
	}
	v.checkTargetFields(d, "/spec/key", tgt, sp.Key, false)
	v.checkTargetFields(d, "/spec/increment", tgt, sp.Increment, true)
	v.checkTargetFields(d, "/spec/set", tgt, sp.Set, false)
	for _, k := range sortedKeys(anyMap(sp.Key)) {
		if encryptedField(tgt, k) { // 加密字段按随机密文存储，无法按值定位目标行
			v.errorf(CodeSemantic, d, "/spec/key/"+escapePtr(k), "加密字段 %s 不能作为过账 key", k)
		}
	}
	for k := range sp.Increment {
		if _, ok := sp.Key[k]; ok {
			v.errorf(CodeSemantic, d, "/spec/increment/"+escapePtr(k), "字段 %q 同时出现在 key 与 increment 中", k)
		}
	}
	keys := sortedKeys(anyMap(sp.Key))
	var uniques []string
	for _, ix := range tgt.Spec.Indexes {
		if !ix.Unique {
			continue
		}
		fs := slices.Clone(ix.Fields)
		sort.Strings(fs)
		if slices.Equal(fs, keys) {
			return
		}
		uniques = append(uniques, fmt.Sprint(ix.Fields))
	}
	hint := "目标对象没有 unique 索引"
	if len(uniques) > 0 {
		hint = "可用的 unique 索引：" + fmt.Sprint(uniques)
	}
	v.errorf(CodeSemantic, d, "/spec/key", "key 的字段集合 %v 必须等于目标对象 %s 某个 unique 索引的字段（%s）", keys, sp.Target, hint)
}

func (v *validator) checkConversion(c *Conversion) {
	a := v.app
	d := v.doc(c)
	sp := c.Spec
	from, to := a.Object(sp.From), a.Object(sp.To)
	if from == nil {
		v.refErr(d, "/spec/from", "源对象 %q 不存在", sp.From)
	}
	if to == nil {
		v.refErr(d, "/spec/to", "目标对象 %q 不存在", sp.To)
	}
	if from == nil || to == nil {
		return
	}
	v.checkTargetFields(d, "/spec/map", to, sp.Map, false)
	trs := transitionNames(to)
	for i, n := range sp.ReverseOn {
		if !trs[n] {
			v.refErr(d, fmt.Sprintf("/spec/reverseOn/%d", i), "%q 不是目标对象 %s 的流转", n, sp.To)
		}
	}
	l := sp.Lines
	if l == nil {
		return
	}
	var srcChild, tgtChild *Object
	if rel := from.Spec.Relations[l.From]; rel.Composition {
		srcChild = a.Object(rel.Object)
	} else {
		v.refErr(d, "/spec/lines/from", "%q 不是对象 %s 的组成关系", l.From, sp.From)
	}
	if rel := to.Spec.Relations[l.To]; rel.Composition {
		tgtChild = a.Object(rel.Object)
	} else {
		v.refErr(d, "/spec/lines/to", "%q 不是对象 %s 的组成关系", l.To, sp.To)
	}
	if srcChild == nil || tgtChild == nil {
		return
	}
	if q := l.Quantity; q != nil {
		for _, x := range []struct {
			key, field string
			o          *Object
		}{{"source", q.Source, srcChild}, {"converted", q.Converted, srcChild}, {"target", q.Target, tgtChild}} {
			qp := "/spec/lines/quantity/" + x.key
			f := x.o.Field(x.field)
			switch {
			case f == nil:
				v.refErr(d, qp, "对象 %s 没有字段 %q", x.o.Metadata.Name, x.field)
			case !isNumericType(logicalOf(f)):
				v.errorf(CodeSemantic, d, qp, "%s.%s 必须是数值字段（integer、decimal、money、percent）", x.o.Metadata.Name, x.field)
			}
		}
	}
	v.checkTargetFields(d, "/spec/lines/map", tgtChild, l.Map, false)
	for k, e := range l.Map {
		if f := tgtChild.Field(k); e == "line.id" && f != nil && f.XRef != nil && f.XRef.Object == srcChild.Metadata.Name {
			return
		}
	}
	v.errorf(CodeSemantic, d, "/spec/lines/map", "目标明细 %s 必须有一个指向源明细 %s 的 ref 字段，并在 lines.map 中映射为 line.id（回写与冲销依赖它）",
		tgtChild.Metadata.Name, srcChild.Metadata.Name)
}

// crossFields 是对象 o 在服务端表达式中可用的跨对象字段表（ADR-062）。
type crossFields struct {
	ref         map[string]map[string]Field
	parent      map[string]Field
	children    map[string]map[string]Field
	childrenMax map[string]int
}

// visibleFields 返回记录字段表，去掉敏感与加密字段（跨对象取值不读取敏感字段）。
func visibleFields(o *Object) map[string]Field {
	out := RecordFields(o)
	for _, p := range o.Spec.Schema.Properties {
		if p.Schema.IsSensitive() || p.Schema.IsEncrypted() {
			delete(out, p.Name)
		}
	}
	return out
}

// crossOf 返回对象 o 的跨对象字段表；单据引擎跨对象表达式未开启时返回 nil。
func (v *validator) crossOf(o *Object) *crossFields {
	if o == nil || o.Spec.Schema == nil || v.feat.unsupported(FeatureCrossObjectExpr) != "" {
		return nil
	}
	a := v.app
	cf := &crossFields{}
	parent, rn := a.Owner(o.Metadata.Name)
	fk := ""
	if parent != nil {
		fk = parent.Spec.Relations[rn].Field
		if parent.Spec.Schema != nil {
			cf.parent = visibleFields(parent)
		}
	}
	for _, p := range o.Spec.Schema.Properties {
		r := p.Schema.XRef
		if r == nil || r.CrossApp(a.Key) || logicalOf(p.Schema) != TypeRef || p.Name == fk {
			continue
		}
		if t := a.Object(r.Object); t != nil && t.Spec.Schema != nil {
			if cf.ref == nil {
				cf.ref = map[string]map[string]Field{}
			}
			cf.ref[p.Name] = visibleFields(t)
		}
	}
	for _, rn := range o.Compositions() {
		rel := o.Spec.Relations[rn]
		if c := a.Object(rel.Object); c != nil && c.Spec.Schema != nil {
			if cf.children == nil {
				cf.children, cf.childrenMax = map[string]map[string]Field{}, map[string]int{}
			}
			cf.children[rn] = visibleFields(c)
			cf.childrenMax[rn] = rel.Max()
		}
	}
	return cf
}

// withCross 为请求追加跨对象变量；children 为 false 时不声明 children。
func (cf *crossFields) withCross(req ExprRequest, children bool) ExprRequest {
	if cf == nil {
		return req
	}
	req.Vars = slices.Clone(req.Vars)
	if cf.ref != nil {
		req.Vars, req.Ref = append(req.Vars, "ref"), cf.ref
	}
	if cf.parent != nil {
		req.Vars, req.Parent = append(req.Vars, "parent"), cf.parent
	}
	if children && cf.children != nil {
		req.Vars, req.Children, req.ChildrenMax = append(req.Vars, "children"), cf.children, cf.childrenMax
	}
	return req
}

// checkDocumentExprs：第 6 步，约束、editableWhen、过账、转换中的表达式。
func (v *validator) checkDocumentExprs(check func(*Document, string, ExprRequest) (ExprInfo, bool)) {
	a := v.app
	for _, o := range a.Objects {
		if o.Spec.Schema == nil {
			continue
		}
		d := v.doc(o)
		self := RecordFields(o)
		cf := v.crossOf(o)
		vars := []string{"self", "oldSelf", "user", "now"}
		for i, c := range o.Spec.Constraints {
			cp := fmt.Sprintf("/spec/constraints/%d", i)
			check(d, cp+"/rule", cf.withCross(ExprRequest{Expr: c.Rule, Kind: ExprConstraint, Result: "bool", Vars: vars, Self: self}, true))
			if c.MessageExpression != "" {
				check(d, cp+"/messageExpression", cf.withCross(ExprRequest{Expr: c.MessageExpression, Kind: ExprMessageExpression,
					Result: "string", Vars: vars, Self: self}, true))
			}
		}
		for _, rn := range o.Compositions() {
			if e := o.Spec.Relations[rn].EditableWhen; e != "" {
				check(d, "/spec/relations/"+escapePtr(rn)+"/editableWhen", ExprRequest{Expr: e, Kind: ExprEditableWhen, Result: "bool",
					Vars: []string{"self", "user", "now"}, Self: self})
			}
		}
	}
	for _, p := range a.Postings {
		d := v.doc(p)
		src := a.Object(p.Spec.Object)
		if src == nil || src.Spec.Schema == nil {
			continue
		}
		req := ExprRequest{Kind: ExprPosting, Vars: []string{"self", "user", "now"}, Self: RecordFields(src)}
		if cf := v.crossOf(src); cf != nil && cf.ref != nil {
			req.Vars, req.Ref = append(req.Vars, "ref"), cf.ref
		}
		if p.Spec.For != "" {
			if c := a.Object(src.Spec.Relations[p.Spec.For].Object); c != nil && c.Spec.Schema != nil {
				req.Vars, req.Line = append(req.Vars, "line"), RecordFields(c)
			}
		}
		if p.Spec.Where != "" {
			r := req
			r.Expr, r.Result = p.Spec.Where, "bool"
			check(d, "/spec/where", r)
		}
		for key, m := range map[string]map[string]string{"key": p.Spec.Key, "increment": p.Spec.Increment, "set": p.Spec.Set} {
			for _, k := range sortedKeys(anyMap(m)) {
				r := req
				r.Expr, r.Result = m[k], "dyn"
				check(d, "/spec/"+key+"/"+escapePtr(k), r)
			}
		}
	}
	for _, c := range a.Conversions {
		d := v.doc(c)
		src := a.Object(c.Spec.From)
		if src == nil || src.Spec.Schema == nil {
			continue
		}
		head := ExprRequest{Kind: ExprConversion, Vars: []string{"self", "user", "now"}, Self: RecordFields(src)}
		if cf := v.crossOf(src); cf != nil && cf.ref != nil {
			head.Vars, head.Ref = append(head.Vars, "ref"), cf.ref
		}
		one := func(ptr, src, result string, req ExprRequest) {
			req.Expr, req.Result = src, result
			check(d, ptr, req)
		}
		if c.Spec.When != "" {
			one("/spec/when", c.Spec.When, "bool", head)
		}
		for _, k := range sortedKeys(anyMap(c.Spec.Map)) {
			one("/spec/map/"+escapePtr(k), c.Spec.Map[k], "dyn", head)
		}
		l := c.Spec.Lines
		if l == nil {
			continue
		}
		line := head
		if ch := a.Object(src.Spec.Relations[l.From].Object); ch != nil && ch.Spec.Schema != nil {
			line.Vars, line.Line = append(slices.Clone(head.Vars), "line"), RecordFields(ch)
		}
		if l.Where != "" {
			one("/spec/lines/where", l.Where, "bool", line)
		}
		for _, k := range sortedKeys(anyMap(l.Map)) {
			one("/spec/lines/map/"+escapePtr(k), l.Map[k], "dyn", line)
		}
	}
}
