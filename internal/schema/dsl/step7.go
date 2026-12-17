package dsl

import (
	"regexp"
	"sort"
	"strings"
)

// MaxRollupDepth 是汇总嵌套的最多层数（第 5.5.6 节）。
const MaxRollupDepth = 3

var (
	reCELString = regexp.MustCompile(`'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"`)
	reSelfField = regexp.MustCompile(`\bself\.([A-Za-z_][A-Za-z0-9_]*)`)
	reChild     = regexp.MustCompile(`\bchild\.([A-Za-z_][A-Za-z0-9_]*)`)
)

// exprRefs 返回表达式中 <变量>.<字段> 引用的字段名（忽略字符串字面量中的文本）。
func exprRefs(src string, re *regexp.Regexp) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(reCELString.ReplaceAllString(src, "''"), -1) {
		out = append(out, m[1])
	}
	return out
}

// depNode 是依赖图中的一个计算字段（公式或汇总）。
type depNode struct {
	obj, field string
	doc        *Document
	path       string
	rollup     bool
	deps       []string // "<对象>.<字段>"
}

// step7：依赖（第 5.16 节第 7 步）——公式依赖环、汇总依赖环、汇总层数（≤ 3）、状态机可达性（警告）。
func (v *validator) step7() {
	v.step = 7
	nodes := map[string]*depNode{}
	var order []string
	for _, o := range v.app.Objects {
		if o.Spec.Schema == nil {
			continue
		}
		on := o.Metadata.Name
		for _, p := range o.Spec.Schema.Properties {
			s := p.Schema
			base := "/spec/schema/properties/" + escapePtr(p.Name)
			var n *depNode
			switch {
			case s.XFormula != "":
				n = &depNode{obj: on, field: p.Name, path: base + "/x-zeokeel-formula"}
				for _, f := range exprRefs(s.XFormula, reSelfField) {
					n.deps = append(n.deps, on+"."+f)
				}
			case s.XRollup != nil:
				n = &depNode{obj: on, field: p.Name, path: base + "/x-zeokeel-rollup", rollup: true}
				if rel, ok := o.Spec.Relations[s.XRollup.Relation]; ok {
					if s.XRollup.Field != "" {
						n.deps = append(n.deps, rel.Object+"."+s.XRollup.Field)
					}
					for _, f := range exprRefs(s.XRollup.Filter, reChild) {
						n.deps = append(n.deps, rel.Object+"."+f)
					}
				}
			default:
				continue
			}
			n.doc = v.doc(o)
			key := on + "." + p.Name
			nodes[key] = n
			order = append(order, key)
		}
	}
	if !v.checkCycles(nodes, order) {
		v.checkRollupDepth(nodes, order)
	}
	for _, o := range v.app.Objects {
		if sm := o.Spec.StateMachine; sm != nil {
			v.checkReachability(o, sm)
		}
	}
}

// checkCycles 报告依赖环（每个环报告一次，位置为环的起点）；有环时返回 true。
func (v *validator) checkCycles(nodes map[string]*depNode, order []string) bool {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack []string
	reported := map[string]bool{}
	found := false
	var visit func(k string)
	visit = func(k string) {
		color[k] = grey
		stack = append(stack, k)
		for _, d := range nodes[k].deps {
			if nodes[d] == nil {
				continue
			}
			switch color[d] {
			case white:
				visit(d)
			case grey:
				i := len(stack) - 1
				for stack[i] != d {
					i--
				}
				cycle := append(append([]string{}, stack[i:]...), d)
				set := append([]string{}, stack[i:]...)
				sort.Strings(set)
				if id := strings.Join(set, ","); !reported[id] {
					reported[id] = true
					found = true
					v.reportCycle(nodes, cycle)
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[k] = black
	}
	for _, k := range order {
		if color[k] == white {
			visit(k)
		}
	}
	return found
}

func (v *validator) reportCycle(nodes map[string]*depNode, cycle []string) {
	start := nodes[cycle[0]]
	same, formulas := true, true
	for _, k := range cycle {
		same = same && nodes[k].obj == start.obj
		formulas = formulas && !nodes[k].rollup
	}
	names := make([]string, len(cycle))
	for i, k := range cycle {
		names[i] = k
		if same {
			names[i] = nodes[k].field
		}
	}
	what := "汇总依赖环"
	if formulas {
		what = "公式依赖环"
	}
	v.errorf(CodeDependency, start.doc, start.path, "%s：%s", what, strings.Join(names, " → "))
}

// checkRollupDepth 计算每个汇总的嵌套层数（经由公式的依赖也计入），超过 3 层时报错。调用前已确认无环。
func (v *validator) checkRollupDepth(nodes map[string]*depNode, order []string) {
	level := map[string]int{}
	var depth func(k string) int
	depth = func(k string) int {
		if l, ok := level[k]; ok {
			return l
		}
		n := nodes[k]
		if n == nil {
			return 0
		}
		m := 0
		for _, d := range n.deps {
			m = max(m, depth(d))
		}
		if n.rollup {
			m++
		}
		level[k] = m
		return m
	}
	for _, k := range order {
		if n := nodes[k]; n.rollup && depth(k) > MaxRollupDepth {
			v.errorf(CodeDependency, n.doc, n.path, "汇总 %s 嵌套 %d 层，最多 %d 层", k, depth(k), MaxRollupDepth)
		}
	}
}

// checkReachability 警告从 initial 经流转不可达的状态（第 5.16 节第 7 步）。
func (v *validator) checkReachability(o *Object, sm *StateMachine) {
	f := o.Field(sm.Field)
	if f == nil {
		return
	}
	states := f.EnumValues()
	seen := map[string]bool{sm.Initial: true}
	queue := []string{sm.Initial}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, t := range sm.Transitions {
			if !seen[t.To] && t.AllowsFrom(cur) {
				seen[t.To] = true
				queue = append(queue, t.To)
			}
		}
	}
	var bad []string
	for _, s := range states {
		if !seen[s] {
			bad = append(bad, s)
		}
	}
	if len(bad) > 0 {
		v.warnf(CodeReachability, v.doc(o), "/spec/stateMachine", "状态 %s 从初始状态 %s 不可达", strings.Join(bad, "、"), sm.Initial)
	}
}

// AllowsFrom 报告流转能否从状态 state 发起（"*" 表示除 to 以外的所有状态）。
func (t *Transition) AllowsFrom(state string) bool {
	for _, f := range t.From {
		if f == state || (f == "*" && state != t.To) {
			return true
		}
	}
	return false
}
