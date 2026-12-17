package expr

import (
	"sort"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// 跨对象变量 ref / parent / children / line 的 CEL 类型名（ADR-062）。
const (
	refsTypeName     = "zeokeel.refs"
	refTypePrefix    = "zeokeel.ref"
	parentTypeName   = "zeokeel.parent"
	childrenTypeName = "zeokeel.children"
	childTypePrefix  = "zeokeel.childrec"
	lineTypeName     = "zeokeel.line"
)

func sortedRecordKeys(m map[string]*Record) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// named 返回改名后的记录副本（CEL 类型名由变量位置决定，与调用方给的 Name 无关）。
func named(r *Record, name string) *Record {
	c := *r
	c.Name = name
	return &c
}

// declareCrossObject 声明 ref、parent、children、line。
func declareCrossObject(p *provider, d Decls, declare func(string, *cel.Type)) error {
	if len(d.Refs) > 0 {
		of := &objFields{types: map[string]*cel.Type{}}
		for _, n := range sortedRecordKeys(d.Refs) {
			t, err := p.addRecord(refTypePrefix, named(d.Refs[n], n))
			if err != nil {
				return err
			}
			of.names = append(of.names, n)
			of.types[n] = t
		}
		p.objs[refsTypeName] = of
		declare("ref", types.NewObjectType(refsTypeName))
	}
	if d.Parent != nil {
		t, err := p.addRecord(parentTypeName, named(d.Parent, ""))
		if err != nil {
			return err
		}
		declare("parent", t)
	}
	if len(d.Children) > 0 {
		of := &objFields{types: map[string]*cel.Type{}}
		for _, n := range sortedRecordKeys(d.Children) {
			t, err := p.addRecord(childTypePrefix, named(d.Children[n], n))
			if err != nil {
				return err
			}
			of.names = append(of.names, n)
			of.types[n] = cel.ListType(t)
		}
		p.objs[childrenTypeName] = of
		declare("children", types.NewObjectType(childrenTypeName))
	}
	if d.Line != nil {
		t, err := p.addRecord(lineTypeName, named(d.Line, ""))
		if err != nil {
			return err
		}
		declare("line", t)
	}
	return nil
}

// bindCrossObject 把 Activation 中的跨对象值绑定到 vars。
func bindCrossObject(d Decls, a Activation, adapter types.Adapter, vars map[string]any) {
	obj := func(typ string, m map[string]any) *objVal {
		return &objVal{typ: types.NewObjectType(typ), m: dropNil(m), adapter: adapter}
	}
	if len(d.Refs) > 0 {
		m := map[string]any{}
		for n := range d.Refs {
			if t, ok := a.Refs[n]; ok && t != nil {
				m[n] = obj(refTypePrefix+"."+n, t)
			}
		}
		vars["ref"] = obj(refsTypeName, m)
	}
	if d.Parent != nil {
		vars["parent"] = obj(parentTypeName, a.Parent)
	}
	if len(d.Children) > 0 {
		m := map[string]any{}
		for n := range d.Children {
			rows := a.Children[n]
			vals := make([]ref.Val, len(rows))
			for i, r := range rows {
				vals[i] = obj(childTypePrefix+"."+n, r)
			}
			m[n] = types.NewRefValList(adapter, vals)
		}
		vars["children"] = obj(childrenTypeName, m)
	}
	if d.Line != nil {
		vars["line"] = obj(lineTypeName, a.Line)
	}
}

// collectCrossRefs 收集 ref.<f>.<g>、parent.<g>、children.<rel> 及宏中明细元素的字段；
// 跨对象取值只读一层，ref.<f>.<g> 之后继续取字段时返回错误消息。
func (p *Program) collectCrossRefs() string {
	d := p.env.decls
	refs, kids, msg := crossRefs(p.ast.NativeRep(), len(d.Refs) > 0, d.Parent != nil, len(d.Children) > 0)
	p.refPaths, p.childPaths = refs, kids
	return msg
}

// ParseCrossRefs 只做语法分析（不需要变量声明），返回表达式引用的跨对象字段（同 Program.RefPaths /
// ChildPaths）。供构建数据模型时预计算对象的 RefDeps（第 7.5 节 10a 跨对象预取）。
func ParseCrossRefs(src string) (refs, children map[string][]string, err error) {
	env, err := parseEnv()
	if err != nil {
		return nil, nil, err
	}
	a, iss := env.Parse(src)
	if iss != nil && iss.Err() != nil {
		return nil, nil, translateIssues(iss)
	}
	refs, children, _ = crossRefs(a.NativeRep(), true, true, true)
	return refs, children, nil
}

var (
	parseEnvOnce sync.Once
	parseEnvVal  *cel.Env
	parseEnvErr  error
)

func parseEnv() (*cel.Env, error) {
	parseEnvOnce.Do(func() {
		parseEnvVal, parseEnvErr = cel.NewEnv(cel.OptionalTypes(), cel.ParserExpressionSizeLimit(MaxSourceLen))
	})
	return parseEnvVal, parseEnvErr
}

func crossRefs(native *ast.AST, hasRefs, hasParent, hasChildren bool) (map[string][]string, map[string][]string, string) {
	refs := map[string]map[string]bool{}
	kids := map[string]map[string]bool{}
	add := func(m map[string]map[string]bool, k, f string) {
		if m[k] == nil {
			m[k] = map[string]bool{}
		}
		if f != "" {
			m[k][f] = true
		}
	}
	isIdent := func(e ast.Expr, name string) bool { return e.Kind() == ast.IdentKind && e.AsIdent() == name }
	// childrenRel 报告 e 是否为 children.<rel>，返回 rel。
	childrenRel := func(e ast.Expr) (string, bool) {
		if !hasChildren || e.Kind() != ast.SelectKind || !isIdent(e.AsSelect().Operand(), "children") {
			return "", false
		}
		return e.AsSelect().FieldName(), true
	}
	msg := ""
	nav := ast.NavigateAST(native)
	// 宏迭代变量 → 关系名
	iters := map[string]string{}
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool { return e.Kind() == ast.ComprehensionKind }) {
		c := e.AsComprehension()
		if rel, ok := childrenRel(c.IterRange()); ok {
			iters[c.IterVar()] = rel
		}
	}
	for _, e := range ast.MatchDescendants(nav, func(e ast.NavigableExpr) bool { return e.Kind() == ast.SelectKind }) {
		s := e.AsSelect()
		op := s.Operand()
		switch {
		case hasRefs && isIdent(op, "ref"):
			add(refs, s.FieldName(), "")
		case hasRefs && op.Kind() == ast.SelectKind && isIdent(op.AsSelect().Operand(), "ref"):
			add(refs, op.AsSelect().FieldName(), s.FieldName())
		case hasRefs && op.Kind() == ast.SelectKind && op.AsSelect().Operand().Kind() == ast.SelectKind &&
			isIdent(op.AsSelect().Operand().AsSelect().Operand(), "ref"):
			msg = "跨对象取值只能读取一层（ref.<关联字段>.<目标字段>），不能继续访问 ." + s.FieldName()
		case hasParent && isIdent(op, "parent"):
			add(refs, "parent", s.FieldName())
		case op.Kind() == ast.IdentKind && iters[op.AsIdent()] != "":
			add(kids, iters[op.AsIdent()], s.FieldName())
		}
		if rel, ok := childrenRel(e); ok {
			add(kids, rel, "")
		}
	}
	return flatten(refs), flatten(kids), msg
}

func flatten(m map[string]map[string]bool) map[string][]string {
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
