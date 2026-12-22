package main

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// mutator 在 YAML 树上做语义变异（ADR-508）：删键、换成本应用中的其他名字、换类型、复制 / 删除列表项、
// 交换兄弟值、把别处的子树移过来、改表达式中的标识符。目的是造出 "引用错、类型错、冲突、逻辑矛盾" 的 DSL，
// 检查器要么拒绝，要么保证能发布能加载。
type mutator struct {
	rnd   *rand.Rand
	docs  []yaml.MapSlice
	names []string // 应用中出现的名字（对象、字段、角色、流程、状态……），用于造错引用
	exprs []string // 应用中出现的表达式
	nodes []nodeRef
}

// nodeRef 指向树中一个可替换的位置。
type nodeRef struct {
	path string
	get  func() any
	set  func(any)
	del  func() // 为空表示不能删
}

var docSep = regexp.MustCompile(`(?m)^---[ \t]*\n`)

func newMutator(src []byte, seed uint64) (*mutator, error) {
	m := &mutator{rnd: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
	for _, part := range docSep.Split(string(src), -1) {
		if strings.TrimSpace(part) == "" {
			continue
		}
		var d yaml.MapSlice
		if err := yaml.UnmarshalWithOptions([]byte(part), &d, yaml.UseOrderedMap()); err != nil {
			return nil, fmt.Errorf("解析模板: %w", err)
		}
		if d != nil {
			m.docs = append(m.docs, d)
		}
	}
	seen := map[string]bool{}
	for _, d := range m.docs {
		harvest(d, seen, &m.exprs)
	}
	for n := range seen {
		m.names = append(m.names, n)
	}
	sort.Strings(m.names)
	return m, nil
}

var identRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func harvest(v any, seen map[string]bool, exprs *[]string) {
	switch x := v.(type) {
	case yaml.MapSlice:
		for _, it := range x {
			if k, ok := it.Key.(string); ok && identRe.MatchString(k) {
				seen[k] = true
			}
			harvest(it.Value, seen, exprs)
		}
	case []any:
		for _, e := range x {
			harvest(e, seen, exprs)
		}
	case string:
		if identRe.MatchString(x) {
			seen[x] = true
		}
		if strings.Contains(x, "${") || strings.ContainsAny(x, "=<>&|") {
			*exprs = append(*exprs, x)
		}
	}
}

// collect 重新收集所有位置（每次变异前调用，树结构可能已经变了）。
func (m *mutator) collect() {
	m.nodes = m.nodes[:0]
	for i := range m.docs {
		di := i
		m.walk(fmt.Sprintf("doc%d", i), func() any { return m.docs[di] }, func(v any) {
			if ms, ok := v.(yaml.MapSlice); ok {
				m.docs[di] = ms
			}
		}, nil)
	}
}

func (m *mutator) walk(path string, get func() any, set func(any), del func()) {
	m.nodes = append(m.nodes, nodeRef{path, get, set, del})
	switch x := get().(type) {
	case yaml.MapSlice:
		for i := range x {
			idx := i
			key := fmt.Sprint(x[i].Key)
			m.walk(path+"."+key,
				func() any { return x[idx].Value },
				func(v any) { x[idx].Value = v },
				func() { set(append(append(yaml.MapSlice{}, x[:idx]...), x[idx+1:]...)) })
		}
	case []any:
		for i := range x {
			idx := i
			m.walk(fmt.Sprintf("%s[%d]", path, i),
				func() any { return x[idx] },
				func(v any) { x[idx] = v },
				func() { set(append(append([]any{}, x[:idx]...), x[idx+1:]...)) })
		}
	}
}

func (m *mutator) pick() nodeRef { return m.nodes[1+m.rnd.IntN(len(m.nodes)-1)] }

// mutate 做 n 次变异，返回变异说明。
func (m *mutator) mutate(n int) []string {
	var log []string
	for range n {
		m.collect()
		if len(m.nodes) < 2 {
			break
		}
		nd := m.pick()
		switch op := m.rnd.IntN(10); op {
		case 0, 1: // 删键 / 删列表项
			if nd.del != nil {
				nd.del()
				log = append(log, "删除 "+nd.path)
			}
		case 2, 3: // 换成本应用的另一个名字（错引用、重名冲突）
			if _, ok := nd.get().(string); ok && len(m.names) > 0 {
				v := m.names[m.rnd.IntN(len(m.names))]
				nd.set(v)
				log = append(log, fmt.Sprintf("%s = %q", nd.path, v))
			}
		case 4: // 换类型
			vals := []any{nil, 0, -1, 1.5, true, "", "x", []any{}, yaml.MapSlice{}, 1 << 40, "${ 1 }"}
			v := vals[m.rnd.IntN(len(vals))]
			nd.set(v)
			log = append(log, fmt.Sprintf("%s = %#v", nd.path, v))
		case 5: // 复制列表项（重复名字、重复状态、重复步骤）
			if l, ok := nd.get().([]any); ok && len(l) > 0 {
				e := deepCopy(l[m.rnd.IntN(len(l))])
				nd.set(append(append([]any{}, l...), e))
				log = append(log, "复制 "+nd.path+" 的一项")
			}
		case 6: // 交换两个兄弟值
			if ms, ok := nd.get().(yaml.MapSlice); ok && len(ms) >= 2 {
				i, j := m.rnd.IntN(len(ms)), m.rnd.IntN(len(ms))
				ms[i].Value, ms[j].Value = ms[j].Value, ms[i].Value
				log = append(log, fmt.Sprintf("交换 %s.%v 与 .%v", nd.path, ms[i].Key, ms[j].Key))
			}
		case 7: // 把别处的子树搬过来
			src := m.pick()
			if src.path != nd.path && !strings.HasPrefix(nd.path, src.path) {
				nd.set(deepCopy(src.get()))
				log = append(log, fmt.Sprintf("%s = <%s>", nd.path, src.path))
			}
		case 8: // 改表达式：换成别处的表达式，或把其中一个标识符换成别的名字
			if s, ok := nd.get().(string); ok && len(m.exprs) > 0 {
				var v string
				if m.rnd.IntN(2) == 0 {
					v = m.exprs[m.rnd.IntN(len(m.exprs))]
				} else {
					ids := exprIdent.FindAllStringIndex(s, -1)
					if len(ids) == 0 || len(m.names) == 0 {
						continue
					}
					at := ids[m.rnd.IntN(len(ids))]
					v = s[:at[0]] + m.names[m.rnd.IntN(len(m.names))] + s[at[1]:]
				}
				nd.set(v)
				log = append(log, fmt.Sprintf("%s = %q", nd.path, v))
			}
		case 9: // 在映射里加一个已有的键名（未知键 / 重复语义）
			if ms, ok := nd.get().(yaml.MapSlice); ok && len(m.names) > 0 {
				k := m.names[m.rnd.IntN(len(m.names))]
				nd.set(append(append(yaml.MapSlice{}, ms...), yaml.MapItem{Key: k, Value: deepCopy(m.pick().get())}))
				log = append(log, fmt.Sprintf("%s 增加键 %s", nd.path, k))
			}
		}
	}
	return log
}

var exprIdent = regexp.MustCompile(`[a-z][a-z0-9_]*`)

func deepCopy(v any) any {
	switch x := v.(type) {
	case yaml.MapSlice:
		out := make(yaml.MapSlice, len(x))
		for i, it := range x {
			out[i] = yaml.MapItem{Key: it.Key, Value: deepCopy(it.Value)}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = deepCopy(e)
		}
		return out
	}
	return v
}

// source 把变异后的树写回 YAML。
func (m *mutator) source() ([]byte, error) {
	var b strings.Builder
	for i, d := range m.docs {
		if i > 0 {
			b.WriteString("---\n")
		}
		out, err := yaml.Marshal(d)
		if err != nil {
			return nil, err
		}
		b.Write(out)
	}
	return []byte(b.String()), nil
}
