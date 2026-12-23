package dsl

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// ParseAPIVersion 把 "<api-group>/<version>" 拆成组名与版本。
func ParseAPIVersion(s string) (group, version string, ok bool) {
	i := strings.IndexByte(s, '/')
	if i <= 0 || i == len(s)-1 || strings.IndexByte(s[i+1:], '/') >= 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// APIVersion 拼出 apiVersion。
func APIVersion(group, version string) string { return group + "/" + version }

// edit 是对原始文本的一处替换（字节偏移）。
type edit struct {
	off, end int
	text     string
}

func applyEdits(src string, edits []edit) string {
	// 一次拼出结果（大应用，ADR-504）：原先每个编辑都复制整段文本，编辑数与文本长度相乘。
	// 结果与 "按 off 从大到小依次替换" 相同：同一位置的多个编辑，后给出的排在前面。
	order := make([]int, len(edits))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ea, eb := edits[order[a]], edits[order[b]]
		if ea.off != eb.off {
			return ea.off < eb.off
		}
		return order[a] > order[b]
	})
	var b strings.Builder
	b.Grow(len(src))
	pos := 0
	for _, i := range order {
		e := edits[i]
		if e.off < pos { // 编辑区间重叠（不应发生）：退回逐个替换
			return applyEditsSequential(src, edits)
		}
		b.WriteString(src[pos:e.off])
		b.WriteString(e.text)
		pos = max(pos, e.end)
	}
	b.WriteString(src[pos:])
	return b.String()
}

func applyEditsSequential(src string, edits []edit) string {
	edits = append([]edit(nil), edits...)
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].off > edits[j].off })
	for _, e := range edits {
		src = src[:e.off] + e.text + src[e.end:]
	}
	return src
}

// docOffset 返回文档内 token 在整个输入中的字节偏移。
func docOffset(src string, d *Document, tk *token.Token) int {
	return byteOffset(src, d.StartLine+tk.Position.Line-1, tk.Position.Column)
}

// prefixEdit 在 token 处把值的前缀 old 替换为 new（跳过引号）；值不以 old 开头时返回 false。
func prefixEdit(src string, d *Document, tk *token.Token, old, repl string) (edit, bool) {
	if tk == nil || tk.Position == nil || !strings.HasPrefix(tk.Value, old) {
		return edit{}, false
	}
	off := docOffset(src, d, tk)
	if off < len(src) && (src[off] == '"' || src[off] == '\'') {
		off++
	}
	if !strings.HasPrefix(src[off:], old) {
		return edit{}, false
	}
	return edit{off: off, end: off + len(old), text: repl}, true
}

// unwrap 跳过锚点与标签。
func unwrap(n ast.Node) ast.Node {
	for {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		default:
			return n
		}
	}
}

func entries(n ast.Node) []*ast.MappingValueNode {
	switch v := unwrap(n).(type) {
	case *ast.MappingNode:
		return v.Values
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{v}
	}
	return nil
}

func entry(n ast.Node, key string) *ast.MappingValueNode {
	for _, mv := range entries(n) {
		if mv.Key.GetToken() != nil && mv.Key.GetToken().Value == key {
			return mv
		}
	}
	return nil
}

// child 返回映射中 key 的值，或序列中第 key 项；不存在或经过别名时返回 nil。
func child(n ast.Node, key string) ast.Node {
	n = unwrap(n)
	if sq, ok := n.(*ast.SequenceNode); ok {
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || i >= len(sq.Values) {
			return nil
		}
		return sq.Values[i]
	}
	if mv := entry(n, key); mv != nil {
		if _, ok := mv.Value.(*ast.AliasNode); ok {
			return nil
		}
		return mv.Value
	}
	return nil
}

// nodeAt 按 JSON Pointer 在文档 AST 中定位节点。
func (d *Document) nodeAt(ptr string) ast.Node {
	if d.ast == nil {
		return nil
	}
	n := d.ast.Body
	if ptr == "" {
		return n
	}
	for _, seg := range strings.Split(ptr[1:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		if n = child(n, seg); n == nil {
			return nil
		}
	}
	return n
}

// RewriteAPIGroup 把每个资源的 apiVersion 组名、metadata.annotations 中的平台注解前缀、
// 事件类型（Application.spec.webhooks[].events、Workflow 中 with.type）的前缀改写为 group（第 5.2.4 节）。
// 改写基于原始文本，保留注释与键顺序。
func RewriteAPIGroup(src []byte, group string) ([]byte, Diagnostics) {
	if err := naming.CheckAPIGroup(group); err != nil {
		return nil, Diagnostics{{Severity: SeverityError, Step: 1, Code: CodeAPIVersion, Doc: -1, Message: err.Error()}}
	}
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, ds
	}
	text := string(src)
	var edits []edit
	for _, d := range docs {
		old, _, ok := ParseAPIVersion(d.APIVersion())
		if !ok || naming.CheckAPIGroup(old) != nil {
			p := d.Pos("/apiVersion")
			ds = append(ds, Diagnostic{Severity: SeverityError, Step: 1, Code: CodeAPIVersion, Doc: d.Index,
				Kind: d.Kind(), Name: d.Name(), Path: "/apiVersion", Line: p.Line, Column: p.Column,
				Message: fmt.Sprintf("apiVersion %q 格式非法，应为 <api-group>/<版本>", d.APIVersion())})
			continue
		}
		if old == group {
			continue
		}
		if n := d.nodeAt("/apiVersion"); n != nil {
			e, ok := prefixEdit(text, d, n.GetToken(), old+"/", group+"/")
			if !ok {
				// 原文里定位不到组名（例如跨行的纯量写法）：报错，不能静默留下旧组名
				p := d.Pos("/apiVersion")
				ds = append(ds, Diagnostic{Severity: SeverityError, Step: 1, Code: CodeAPIVersion, Doc: d.Index,
					Kind: d.Kind(), Name: d.Name(), Path: "/apiVersion", Line: p.Line, Column: p.Column,
					Message: fmt.Sprintf("无法在原文中定位 apiVersion %q 的组名，请写成单行的 <api-group>/<版本>", d.APIVersion())})
				continue
			}
			edits = append(edits, e)
		}
		for _, mv := range entries(d.nodeAt("/metadata/annotations")) {
			if e, ok := prefixEdit(text, d, mv.Key.GetToken(), old+"/", group+"/"); ok {
				edits = append(edits, e)
			}
		}
		oldEv, newEv := naming.ReverseGroup(old)+".", naming.ReverseGroup(group)+"."
		switch d.Kind() {
		case KindApplication:
			for i := 0; ; i++ {
				wh := d.nodeAt("/spec/webhooks/" + strconv.Itoa(i))
				if wh == nil {
					break
				}
				if sq, ok := unwrap(child(wh, "events")).(*ast.SequenceNode); ok {
					for _, ev := range sq.Values {
						if e, ok := prefixEdit(text, d, ev.GetToken(), oldEv, newEv); ok {
							edits = append(edits, e)
						}
					}
				}
			}
		case KindWorkflow:
			walkMappings(d.nodeAt("/spec"), "", func(parentKey string, mv *ast.MappingValueNode) {
				if parentKey == "with" && mv.Key.GetToken().Value == "type" {
					if e, ok := prefixEdit(text, d, unwrap(mv.Value).GetToken(), oldEv, newEv); ok {
						edits = append(edits, e)
					}
				}
			})
		}
	}
	if ds.HasErrors() {
		return nil, ds
	}
	return []byte(applyEdits(text, edits)), nil
}

// walkMappings 遍历 n 下全部映射项，回调参数为所在映射的父键名。
func walkMappings(n ast.Node, parentKey string, fn func(parentKey string, mv *ast.MappingValueNode)) {
	if n == nil {
		return
	}
	switch v := unwrap(n).(type) {
	case *ast.MappingNode:
		for _, mv := range v.Values {
			walkMappings(mv, parentKey, fn)
		}
	case *ast.MappingValueNode:
		fn(parentKey, v)
		walkMappings(v.Value, v.Key.GetToken().Value, fn)
	case *ast.SequenceNode:
		for _, it := range v.Values {
			walkMappings(it, parentKey, fn)
		}
	}
}

// AssignedID 是 AssignIDs 生成的一个稳定 ID。
type AssignedID struct {
	Doc  int    // 文档序号
	Kind Kind   // 资源 kind
	Name string // 资源名
	Path string // 写入位置（JSON Pointer），如 /metadata/id、/spec/schema/properties/name/x-zeokeel-id
	ID   string
}

// AssignIDs 为缺少稳定 ID 的资源、字段、流转、索引生成 ID 并写回原始文本（第 5.3.1 节），
// 保持原有的键顺序和注释。已有的 ID 不变。
func AssignIDs(src []byte) ([]byte, []AssignedID, Diagnostics) {
	return AssignIDsWith(src, func(_ Kind, _, _, prefix string) string { return naming.NewID(prefix) })
}

// AssignIDsWith 同 AssignIDs，但 ID 由 pick 给出（资源 kind、资源名、写入位置 JSON Pointer、ID 前缀）；
// pick 返回空串时跳过该位置。zeokeel dsl apply --write-ids 用它把服务端分配的 ID 写回文件（ADR-097）。
func AssignIDsWith(src []byte, pick func(kind Kind, name, path, prefix string) string) ([]byte, []AssignedID, Diagnostics) {
	docs, ds := parseForAssign(src)
	if ds.HasErrors() {
		return nil, nil, ds
	}
	res, out, edited := assignWith(src, docs, pick)
	if !edited {
		if allFull(docs) {
			return src, nil, nil
		}
		// 只解析了 YAML 的文档还没有经过转换检查（重复键等）：完整解析一次，诊断与完整解析的路径一致。
		if _, ds := Parse(src); ds.HasErrors() {
			return nil, nil, ds
		}
		return src, nil, nil
	}
	rdocs, ds := Parse(res)
	if !allFull(docs) && (ds.HasErrors() || lightDecodeFailed(docs, rdocs)) {
		// 只解析 YAML 的文档有转换或解码问题：退回完整解析的路径，结果与诊断都与之一致。
		fdocs, fds := Parse(src)
		if fds.HasErrors() {
			return nil, nil, fds
		}
		full := make([]assignDoc, len(fdocs))
		for i, d := range fdocs {
			full[i] = fullAssignDoc(d)
		}
		res, out, edited = assignWith(src, full, pick)
		if !edited {
			return src, nil, nil
		}
		_, ds = Parse(res)
	}
	if ds.HasErrors() {
		return nil, nil, append(ds, Diagnostic{Severity: SeverityError, Step: 1, Code: CodeSyntax, Doc: -1,
			Message: "自动生成稳定 ID 后文档无法解析（请改用块格式书写该映射）"})
	}
	return res, out, nil
}

func allFull(docs []assignDoc) bool {
	for _, a := range docs {
		if !a.full {
			return false
		}
	}
	return true
}

// lightDecodeFailed：只解析了 YAML 的 Object 文档改写后解码失败。完整解析的路径对解码失败的对象只补 metadata.id，
// 而只看 AST 时还会补字段、流转与索引的 ID，两者不一致，须退回完整解析。
func lightDecodeFailed(docs []assignDoc, rdocs []*Document) bool {
	if len(docs) != len(rdocs) {
		return true
	}
	for i, a := range docs {
		if !a.full && a.object && rdocs[i].DecodeErr != nil {
			return true
		}
	}
	return false
}

// assignWith 按文档信息生成插入 ID 的改写；返回改写后的文本、分配的 ID 与是否有改写。
func assignWith(src []byte, docs []assignDoc, pick func(kind Kind, name, path, prefix string) string) ([]byte, []AssignedID, bool) {
	text := string(src)
	var edits []edit
	var out []AssignedID
	for _, a := range docs {
		d := a.d
		add := func(mapPtr, key, prefix, after string) {
			n := d.nodeAt(mapPtr)
			if n == nil || entry(n, key) != nil {
				return
			}
			path := mapPtr + "/" + escapePtr(key)
			id := pick(a.kind, a.name, path, prefix)
			if id == "" {
				return
			}
			e, ok := insertEdit(text, d, n, key, id, after)
			if !ok {
				return
			}
			edits = append(edits, e)
			out = append(out, AssignedID{Doc: d.Index, Kind: a.kind, Name: a.name, Path: path, ID: id})
		}
		prefix := a.kind.IDPrefix()
		if prefix == "" {
			continue
		}
		add("/metadata", "id", prefix, "name")
		if !a.object {
			continue
		}
		for _, p := range a.props {
			add("/spec/schema/properties/"+escapePtr(p), "x-zeokeel-id", naming.PrefixField, "title")
		}
		for i := 0; i < a.transitions; i++ {
			add("/spec/stateMachine/transitions/"+strconv.Itoa(i), "id", naming.PrefixTransition, "name")
		}
		for i := 0; i < a.indexes; i++ {
			add("/spec/indexes/"+strconv.Itoa(i), "id", naming.PrefixIndex, "")
		}
	}
	if len(edits) == 0 {
		return src, nil, false
	}
	return []byte(applyEdits(text, edits)), out, true
}

// insertEdit 在映射 n 中插入 "key: value"。块格式映射：插在 after 键之后的下一个键所在行之前；
// 否则插在第一个键之前并保持缩进。流格式映射：插在 "{" 之后。
func insertEdit(src string, d *Document, n ast.Node, key, value, after string) (edit, bool) {
	m, ok := unwrap(n).(*ast.MappingNode)
	if !ok {
		if mv, ok2 := unwrap(n).(*ast.MappingValueNode); ok2 {
			m = &ast.MappingNode{Values: []*ast.MappingValueNode{mv}}
		} else {
			return edit{}, false
		}
	}
	kv := key + ": " + value
	if m.IsFlowStyle {
		if m.Start == nil || m.Start.Position == nil {
			return edit{}, false
		}
		off := docOffset(src, d, m.Start) + 1
		if len(m.Values) == 0 {
			return edit{off: off, end: off, text: kv}, true
		}
		return edit{off: off, end: off, text: kv + ", "}, true
	}
	if len(m.Values) == 0 {
		return edit{}, false
	}
	if after != "" {
		for i, mv := range m.Values {
			if mv.Key.GetToken().Value != after || i+1 >= len(m.Values) {
				continue
			}
			next := m.Values[i+1].Key.GetToken()
			off := docOffset(src, d, next)
			ls := strings.LastIndexByte(src[:off], '\n') + 1
			if strings.TrimSpace(src[ls:off]) == "" {
				return edit{off: ls, end: ls, text: src[ls:off] + kv + "\n"}, true
			}
		}
	}
	first := m.Values[0].Key.GetToken()
	off := docOffset(src, d, first)
	return edit{off: off, end: off, text: kv + "\n" + strings.Repeat(" ", first.Position.Column-1)}, true
}

// RewriteAppKey 把模板 DSL 的应用 key 改写为 key（从模板新建应用时 key 可与模板名不同，第 6.19.1 节）。
// 旧 key 取 Application.metadata.name；改写：Application.metadata.name；Object 字段 x-zeokeel-ref.app
// 等于旧 key 的同应用引用；Workflow 的 document.namespace；Workflow 中 with.capability 的能力 ID 前缀
// "<旧 key>."；Workflow 中以 "<旧 key>/" 开头的字符串值（事件 subject "<key>/<对象>"、角色引用
// "<key>/<角色>"）；Workflow 中 link.app 等于旧 key 的值（通知链接）；Script 源码中 ctx.call 的能力 ID
// 字面量前缀 "<旧 key>."。指向其他应用的引用、CEL 表达式（${ … }）与其他自由文本不改写。
// 改写基于原始文本，保留注释与键顺序；key 与旧 key 相同时原样返回。
func RewriteAppKey(src []byte, key string) ([]byte, Diagnostics) {
	fail := func(msg string) ([]byte, Diagnostics) {
		return nil, Diagnostics{{Severity: SeverityError, Step: 4, Code: CodeName, Doc: -1, Message: msg}}
	}
	if err := naming.CheckAppKey(key); err != nil {
		return fail(err.Error())
	}
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, ds
	}
	old := ""
	for _, d := range docs {
		if d.Kind() == KindApplication {
			old = d.Name()
		}
	}
	if old == "" {
		return fail("缺少 Application 资源，无法确定模板的应用 key")
	}
	if old == key {
		return src, nil
	}
	text := string(src)
	var edits []edit
	exact := func(d *Document, n ast.Node) {
		if n == nil {
			return
		}
		if tk := unwrap(n).GetToken(); tk != nil && tk.Value == old {
			if e, ok := prefixEdit(text, d, tk, old, key); ok {
				edits = append(edits, e)
			}
		}
	}
	for _, d := range docs {
		switch d.Kind() {
		case KindApplication:
			exact(d, d.nodeAt("/metadata/name"))
		case KindObject:
			walkMappings(d.nodeAt("/spec/schema"), "", func(parentKey string, mv *ast.MappingValueNode) {
				if parentKey == "x-zeokeel-ref" && mv.Key.GetToken().Value == "app" {
					exact(d, mv.Value)
				}
			})
		case KindScript:
			edits = append(edits, scriptCallEdits(text, d, old, key)...)
		case KindWorkflow:
			exact(d, d.nodeAt("/spec/document/namespace"))
			walkMappings(d.nodeAt("/spec"), "", func(parentKey string, mv *ast.MappingValueNode) {
				sn, ok := unwrap(mv.Value).(*ast.StringNode)
				if !ok {
					return
				}
				if parentKey == "link" && mv.Key.GetToken().Value == "app" {
					exact(d, mv.Value)
					return
				}
				tk := sn.GetToken()
				prefix := old + "/"
				if parentKey == "with" && mv.Key.GetToken().Value == "capability" {
					prefix = old + "."
				}
				if strings.HasPrefix(tk.Value, prefix) {
					if e, ok := prefixEdit(text, d, tk, prefix, key+prefix[len(old):]); ok {
						edits = append(edits, e)
					}
				}
			})
		}
	}
	return []byte(applyEdits(text, edits)), nil
}

// scriptCallEdits 把 Script 文档中 ctx.call 第一个参数（字符串字面量）的能力 ID 前缀 "<old>." 改为 "<key>."。
// Script 文档中只有 spec.source 是脚本文本，其余键不会出现 "ctx.call(" 形式。
func scriptCallEdits(src string, d *Document, old, key string) []edit {
	start := byteOffset(src, d.StartLine, 1)
	if start < 0 || start > len(src) {
		return nil
	}
	end := min(start+len(d.Source), len(src))
	re := regexp.MustCompile(`ctx\.call\(\s*["'` + "`" + `]` + regexp.QuoteMeta(old) + `\.`)
	var out []edit
	for _, m := range re.FindAllStringIndex(src[start:end], -1) {
		off := start + m[1] - len(old) - 1
		out = append(out, edit{off: off, end: off + len(old), text: key})
	}
	return out
}
