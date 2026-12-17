package sample

import (
	"slices"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// order 按依赖顺序排列对象（第 6.20.5 节第 2 条）：被 ref / multiref 引用的对象在前。
// 有环时（强连通分量）环内优先处理 "必填引用都指向已处理对象" 的对象，其余可空引用先留空、写完后回填；自引用不参与排序。
func order(objs []*model.Object) []*model.Object {
	in := map[string]*model.Object{}
	for _, o := range objs {
		in[o.Name] = o
	}
	deps := func(o *model.Object) []string {
		var out []string
		for _, f := range o.Fields {
			if f.Ref == nil || f.Ref.CrossApp() || f.Ref.Object == o.Name || in[f.Ref.Object] == nil {
				continue
			}
			if !slices.Contains(out, f.Ref.Object) {
				out = append(out, f.Ref.Object)
			}
		}
		return out
	}
	// Tarjan 强连通分量：分量按 "被依赖者在前" 的顺序产出。
	index, low := map[string]int{}, map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var comps [][]*model.Object
	next := 0
	var visit func(o *model.Object)
	visit = func(o *model.Object) {
		index[o.Name], low[o.Name] = next, next
		next++
		stack = append(stack, o.Name)
		onStack[o.Name] = true
		for _, d := range deps(o) {
			if _, seen := index[d]; !seen {
				visit(in[d])
				low[o.Name] = min(low[o.Name], low[d])
			} else if onStack[d] {
				low[o.Name] = min(low[o.Name], index[d])
			}
		}
		if low[o.Name] == index[o.Name] {
			var comp []*model.Object
			for {
				n := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[n] = false
				comp = append(comp, in[n])
				if n == o.Name {
					break
				}
			}
			comps = append(comps, comp)
		}
	}
	for _, o := range objs {
		if _, seen := index[o.Name]; !seen {
			visit(o)
		}
	}
	var out []*model.Object
	for _, comp := range comps {
		out = append(out, orderCycle(comp, objs)...)
	}
	return out
}

// orderCycle 排列一个强连通分量内的对象：每次取必填引用不指向未处理成员的对象（按原顺序），没有时取第一个。
func orderCycle(comp, all []*model.Object) []*model.Object {
	if len(comp) == 1 {
		return comp
	}
	left := map[string]bool{}
	for _, o := range comp {
		left[o.Name] = true
	}
	var members []*model.Object
	for _, o := range all { // 保持原顺序
		if left[o.Name] {
			members = append(members, o)
		}
	}
	var out []*model.Object
	for len(members) > 0 {
		pick := 0
		for i, o := range members {
			ok := true
			for _, f := range o.Fields {
				if f.Ref != nil && f.Ref.Object != o.Name && left[f.Ref.Object] && required(o, f) {
					ok = false
					break
				}
			}
			if ok {
				pick = i
				break
			}
		}
		o := members[pick]
		out = append(out, o)
		delete(left, o.Name)
		members = slices.Delete(members, pick, pick+1)
	}
	return out
}
