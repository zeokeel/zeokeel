package dsl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// PatchOp 是按路径修改单个资源的一条操作（ADR-511）。路径为 JSON Pointer（RFC 6901），相对资源根。
//   - set：设置值；键不存在时新增（父节点必须存在）；数组末段写 "-" 表示追加。
//   - add：数组中在该下标前插入（"-" 为追加）；用于映射时与 set 相同。
//   - remove：删除键或数组项（必须存在）。
//   - rename：把映射键改名为 value（字符串），位置不变；新键不能已存在。
//
// 资源身份（apiVersion、kind、metadata.name、metadata.id）不能按路径修改，改名用整资源替换或重构操作。
type PatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value,omitempty"`
}

// patchFallbacks 统计没能只改目标节点、退回重写祖先节点的次数（测试用来盯住保留注释的比例）。
var patchFallbacks atomic.Int64

// MaxPatchOps 是一次按路径修改的操作数上限。
const MaxPatchOps = 200

// PatchResource 对单个资源文档的原文依次执行 ops，返回新文本。
// 改写基于原文：只替换受影响的节点，保留其余部分的注释、键顺序与格式；每一步都重新解析并与按 JSON 语义计算的
// 期望值比对，不一致时退回重写父节点（最终退回整份重写），因此结果总与语义一致。
func PatchResource(src string, ops []PatchOp) (string, error) {
	if len(ops) > MaxPatchOps {
		return "", fmt.Errorf("一次最多 %d 个操作", MaxPatchOps)
	}
	for i, op := range ops {
		out, err := patchOne(src, op, false)
		if err != nil {
			return "", fmt.Errorf("第 %d 个操作（%s %s）：%w", i+1, op.Op, op.Path, err)
		}
		src = out
	}
	return src, nil
}

func parseSingle(src string) (*Document, error) {
	docs, ds := Parse([]byte(src))
	if ds.HasErrors() {
		return nil, fmt.Errorf("资源文本有语法错误：%s", ds.Errors().Error())
	}
	if len(docs) != 1 {
		return nil, fmt.Errorf("资源文本应恰好包含一个文档，实际 %d 个", len(docs))
	}
	return docs[0], nil
}

// bounded: 只读常量表，初始化后不再写入。
var identityPaths = map[string]bool{"/apiVersion": true, "/kind": true, "/metadata": true, "/metadata/name": true, "/metadata/id": true}

func patchOne(src string, op PatchOp, allowIdentity bool) (string, error) {
	switch op.Op {
	case "set", "add", "remove", "rename":
	default:
		return "", fmt.Errorf("不支持的操作 %q（可用：set、add、remove、rename）", op.Op)
	}
	if !strings.HasPrefix(op.Path, "/") {
		return "", errors.New("路径必须是以 / 开头的 JSON Pointer，不能修改整个资源")
	}
	if identityPaths[op.Path] && !(allowIdentity && op.Path == "/metadata/name" && op.Op == "set") {
		return "", fmt.Errorf("不能按路径修改资源身份 %s", op.Path)
	}
	if op.Op != "remove" {
		if len(op.Value) == 0 || !json.Valid(op.Value) {
			return "", errors.New("value 必须是合法的 JSON")
		}
	}
	d, err := parseSingle(src)
	if err != nil {
		return "", err
	}
	root, err := decodeOrdered(d.JSON)
	if err != nil {
		return "", err
	}
	segs := splitPointer(op.Path)
	var val any
	if op.Op != "remove" {
		if val, err = decodeOrdered(op.Value); err != nil {
			return "", err
		}
	}
	if op.Op == "rename" {
		if k, ok := val.(string); !ok || k == "" {
			return "", errors.New("rename 的 value 必须是非空字符串（新键名）")
		}
	}
	want, err := applyOrdered(root, segs, op.Op, val)
	if err != nil {
		return "", err
	}
	wantKey := canonicalJSON(encodeOrdered(want))
	ok := func(out string) bool {
		d2, err := parseSingle(out)
		return err == nil && canonicalJSON(d2.JSON) == wantKey
	}
	for _, out := range preciseEdits(src, d, segs, op, val) {
		if ok(out) {
			return out, nil
		}
	}
	// 退回：从父节点起逐级向上重写为期望值。
	patchFallbacks.Add(1)
	for n := len(segs) - 1; n >= 1; n-- {
		sub := lookupOrdered(want, segs[:n])
		for _, out := range replaceNode(src, d, joinPointer(segs[:n]), encodeOrdered(sub)) {
			if ok(out) {
				return out, nil
			}
		}
	}
	whole := encodeOrdered(want)
	if y, err := yaml.JSONToYAML(whole); err == nil && ok(string(y)) {
		return string(y), nil
	}
	if ok(string(whole) + "\n") {
		return string(whole) + "\n", nil
	}
	return "", errors.New("无法生成与期望一致的文本")
}

// preciseEdits 返回只改动目标节点的候选文本（按优先级）。
func preciseEdits(src string, d *Document, segs []string, op PatchOp, val any) []string {
	ptr := joinPointer(segs)
	parentPtr, last := joinPointer(segs[:len(segs)-1]), segs[len(segs)-1]
	parent := unwrap(d.nodeAt(parentPtr))
	if parent == nil {
		return nil
	}
	vj := encodeOrdered(val)
	if op.Op == "rename" {
		return renameKey(src, d, parent, last, val.(string))
	}
	switch p := parent.(type) {
	case *ast.SequenceNode:
		i := len(p.Values)
		if last != "-" {
			i, _ = strconv.Atoi(last)
		}
		switch {
		case op.Op == "remove":
			return removeSeqItem(src, d, p, i)
		case op.Op == "add" || i == len(p.Values):
			return insertSeqItem(src, d, p, i, vj)
		default:
			return replaceNode(src, d, ptr, vj)
		}
	default:
		if op.Op == "remove" {
			return removeMapKey(src, d, parent, last)
		}
		if d.nodeAt(ptr) != nil {
			return replaceNode(src, d, ptr, vj)
		}
		return insertMapKey(src, d, parent, last, vj)
	}
}

// ---- 节点在原文中的范围 ----

func nodeTokens(n ast.Node) []*token.Token {
	var out []*token.Token
	add := func(t *token.Token) {
		if t != nil && t.Position != nil {
			out = append(out, t)
		}
	}
	ast.Walk(visitFn(func(x ast.Node) {
		switch v := x.(type) {
		case *ast.CommentGroupNode, *ast.CommentNode:
			return
		case *ast.MappingNode:
			add(v.Start)
			add(v.End)
		case *ast.SequenceNode:
			add(v.Start)
			add(v.End)
			for _, e := range v.Entries {
				if e != nil {
					add(e.Start)
				}
			}
		case *ast.LiteralNode:
			add(v.Start)
		}
		add(x.GetToken())
	}), n)
	return out
}

type visitFn func(ast.Node)

func (f visitFn) Visit(n ast.Node) ast.Visitor {
	if n == nil {
		return nil
	}
	f(n)
	return f
}

// span 返回节点 n 在 src 中的 [起, 止) 字节范围（不含其后的行尾注释与空白）。
func span(src string, d *Document, n ast.Node) (int, int, bool) {
	toks := nodeTokens(n)
	if len(toks) == 0 {
		return 0, 0, false
	}
	start, end := len(src), 0
	var lastTok *token.Token
	lastOff := -1
	for _, t := range toks {
		off := docOffset(src, d, t)
		start = min(start, off)
		if off > lastOff {
			lastOff, lastTok = off, t
		}
	}
	end = tokenEnd(src, lastOff, lastTok, n)
	if end <= start {
		return 0, 0, false
	}
	return start, end, true
}

// tokenEnd 返回从 off 开始的 token 在原文中的结束偏移。
func tokenEnd(src string, off int, t *token.Token, n ast.Node) int {
	if off >= len(src) {
		return len(src)
	}
	if hasLiteral(n) {
		// 块标量：到下一个 token 之前，去掉末尾空白。
		next := t.Next
		for next != nil && next.Type == token.CommentType {
			next = next.Next
		}
		end := len(src)
		if next != nil && next.Position != nil {
			// 字面量的内容 token 本身可能是 t.Next：跳到真正位于其后的 token
			for next != nil && next.Position != nil && next.Position.Line <= t.Position.Line {
				next = next.Next
			}
		}
		if next != nil && next.Position != nil {
			end = byteOffset(src, next.Position.Line, next.Position.Column)
			// 回到该行行首
			end = strings.LastIndexByte(src[:end], '\n') + 1
		}
		return off + len(strings.TrimRight(src[off:end], " \t\r\n"))
	}
	switch c := src[off]; c {
	case '"':
		for i := off + 1; i < len(src); i++ {
			if src[i] == '\\' {
				i++
				continue
			}
			if src[i] == '"' {
				return i + 1
			}
		}
		return len(src)
	case '\'':
		for i := off + 1; i < len(src); i++ {
			if src[i] == '\'' {
				if i+1 < len(src) && src[i+1] == '\'' {
					i++
					continue
				}
				return i + 1
			}
		}
		return len(src)
	case '{', '}', '[', ']', ',', ':', '-':
		if t.Value == string(c) {
			return off + 1
		}
	}
	// 普通标量：到行尾，去掉行尾注释；位于流式集合中时到分隔符为止。
	eol := strings.IndexByte(src[off:], '\n')
	if eol < 0 {
		eol = len(src) - off
	}
	line := src[off : off+eol]
	if i := strings.Index(line, " #"); i >= 0 {
		line = line[:i]
	}
	if v := t.Value; v != "" && strings.HasPrefix(line, v) {
		return off + len(v)
	}
	return off + len(strings.TrimRight(line, " \t\r"))
}

func hasLiteral(n ast.Node) bool {
	found := false
	ast.Walk(visitFn(func(x ast.Node) {
		if _, ok := x.(*ast.LiteralNode); ok {
			found = true
		}
	}), n)
	return found
}

func column(src string, off int) int {
	ls := strings.LastIndexByte(src[:off], '\n') + 1
	return len([]rune(src[ls:off])) + 1
}

func lineStart(src string, off int) int { return strings.LastIndexByte(src[:off], '\n') + 1 }

// lineEnd 返回 off 所在行换行符之后的偏移。
func lineEnd(src string, off int) int {
	if i := strings.IndexByte(src[off:], '\n'); i >= 0 {
		return off + i + 1
	}
	return len(src)
}

// onlyTrailing 报告 src[off:行尾] 只有空白或注释。
func onlyTrailing(src string, off int) bool {
	rest := strings.TrimLeft(src[off:lineEnd(src, off)], " \t\r\n")
	return rest == "" || strings.HasPrefix(rest, "#")
}

func blankBefore(src string, off int) bool {
	return strings.TrimSpace(src[lineStart(src, off):off]) == ""
}

// inFlow 报告 ptr 的某个祖先（不含自身）是流格式集合。
func inFlow(d *Document, segs []string) bool {
	for i := 0; i < len(segs); i++ {
		switch v := unwrap(d.nodeAt(joinPointer(segs[:i]))).(type) {
		case *ast.MappingNode:
			if v.IsFlowStyle {
				return true
			}
		case *ast.SequenceNode:
			if v.IsFlowStyle {
				return true
			}
		}
	}
	return false
}

// ---- 渲染 ----

// renderBlock 把 JSON 值渲染为块格式 YAML，后续行缩进 indent 个空格。
func renderBlock(vj []byte, indent int) (string, bool) {
	y, err := yaml.JSONToYAML(vj)
	if err != nil {
		return "", false
	}
	s := strings.TrimRight(string(y), "\n")
	return strings.ReplaceAll(s, "\n", "\n"+strings.Repeat(" ", indent)), true
}

func isCollection(vj []byte) bool {
	t := bytes.TrimSpace(vj)
	return len(t) > 2 && (t[0] == '{' || t[0] == '[')
}

var plainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]*$`)

func yamlKey(k string) string {
	if plainKey.MatchString(k) && !reservedScalar[strings.ToLower(k)] {
		return k
	}
	b, _ := json.Marshal(k)
	return string(b)
}

// bounded: 只读常量表，初始化后不再写入。
var reservedScalar = map[string]bool{"true": true, "false": true, "null": true, "yes": true, "no": true, "on": true, "off": true, "y": true, "n": true, "~": true}

func splice(src string, off, end int, text string) string { return src[:off] + text + src[end:] }

// replaceNode 把 ptr 处的节点替换为 vj；返回块格式与流格式两个候选。
func replaceNode(src string, d *Document, ptr string, vj []byte) []string {
	n := d.nodeAt(ptr)
	if n == nil {
		return nil
	}
	s, e, ok := span(src, d, n)
	if !ok {
		return nil
	}
	segs := splitPointer(ptr)
	var out []string
	flow := string(compactJSON(vj))
	if isCollection(vj) && !inFlow(d, segs) && !sameLineAsKey(src, d, segs, s) {
		if b, ok := renderBlock(vj, column(src, s)-1); ok {
			out = append(out, splice(src, s, e, b))
		}
	}
	if !isCollection(vj) {
		if b, ok := renderBlock(vj, 0); ok && !strings.Contains(b, "\n") {
			// 原值是另起一行的块，新值是标量或空集合：写回键所在行（"key: []"）。
			if c, ok := colonAfterKey(src, d, segs, s); ok {
				out = append(out, splice(src, c, e, " "+b))
			}
			out = append(out, splice(src, s, e, b))
		}
	}
	return append(out, splice(src, s, e, flow))
}

// sameLineAsKey 报告值从其映射键所在行开始（"key: value"）。
func sameLineAsKey(src string, d *Document, segs []string, valStart int) bool {
	if len(segs) == 0 {
		return false
	}
	parent := unwrap(d.nodeAt(joinPointer(segs[:len(segs)-1])))
	if _, isSeq := parent.(*ast.SequenceNode); isSeq || parent == nil {
		return false
	}
	mv := entry(parent, segs[len(segs)-1])
	if mv == nil || mv.Key.GetToken() == nil {
		return false
	}
	ko := docOffset(src, d, mv.Key.GetToken())
	return lineStart(src, ko) == lineStart(src, valStart)
}

// colonAfterKey 在值另起一行时返回映射键后 ":" 之后的偏移。
func colonAfterKey(src string, d *Document, segs []string, valStart int) (int, bool) {
	if len(segs) == 0 || sameLineAsKey(src, d, segs, valStart) {
		return 0, false
	}
	parent := unwrap(d.nodeAt(joinPointer(segs[:len(segs)-1])))
	if _, isSeq := parent.(*ast.SequenceNode); isSeq || parent == nil {
		return 0, false
	}
	mv := entry(parent, segs[len(segs)-1])
	if mv == nil || mv.Start == nil || mv.Start.Position == nil {
		return 0, false
	}
	c := docOffset(src, d, mv.Start)
	if c >= len(src) || src[c] != ':' || !onlyTrailing(src, c+1) {
		return 0, false
	}
	return c + 1, true
}

func insertMapKey(src string, d *Document, parent ast.Node, key string, vj []byte) []string {
	m, ok := parent.(*ast.MappingNode)
	if !ok {
		if mv, ok2 := parent.(*ast.MappingValueNode); ok2 {
			m = &ast.MappingNode{Values: []*ast.MappingValueNode{mv}}
		} else {
			return nil
		}
	}
	flow := string(compactJSON(vj))
	k := yamlKey(key)
	if m.IsFlowStyle {
		if m.End == nil || m.End.Position == nil {
			return nil
		}
		off := docOffset(src, d, m.End)
		sep := ", "
		if len(m.Values) == 0 {
			sep = ""
		}
		return []string{splice(src, off, off, sep+k+": "+flow)}
	}
	if len(m.Values) == 0 {
		return nil
	}
	lastMV := m.Values[len(m.Values)-1]
	_, e, ok := span(src, d, lastMV)
	if !ok {
		return nil
	}
	if lastMV.Value != nil {
		if _, e2, ok := span(src, d, lastMV.Value); ok && e2 > e {
			e = e2
		}
	}
	firstKey := m.Values[0].Key.GetToken()
	if firstKey == nil {
		return nil
	}
	indent := column(src, docOffset(src, d, firstKey)) - 1
	pad := strings.Repeat(" ", indent)
	// 插在最后一项所在行之后（保留该行的行尾注释）。
	at := lineEnd(src, e)
	nl := ""
	if at == len(src) && !strings.HasSuffix(src, "\n") {
		nl = "\n"
	}
	var out []string
	if isCollection(vj) {
		if b, ok := renderBlock(vj, indent+2); ok {
			out = append(out, splice(src, at, at, nl+pad+k+":\n"+pad+"  "+b+"\n"))
		}
	} else if b, ok := renderBlock(vj, 0); ok && !strings.Contains(b, "\n") {
		out = append(out, splice(src, at, at, nl+pad+k+": "+b+"\n"))
	}
	return append(out, splice(src, at, at, nl+pad+k+": "+flow+"\n"))
}

func removeMapKey(src string, d *Document, parent ast.Node, key string) []string {
	mv := entry(parent, key)
	if mv == nil {
		return nil
	}
	m, isMap := parent.(*ast.MappingNode)
	if !isMap || len(m.Values) == 1 {
		// 删除最后一个键：容器变为空映射。
		return emptyContainer(src, d, parent, "{}")
	}
	if m.IsFlowStyle {
		nodes := make([]ast.Node, len(m.Values))
		at := 0
		for i, x := range m.Values {
			nodes[i] = x
			if x == mv {
				at = i
			}
		}
		return removeFlowItem(src, d, nodes, at)
	}
	s, e, ok := span(src, d, mv)
	if !ok {
		return nil
	}
	if ks := mv.Key.GetToken(); ks != nil {
		s = min(s, docOffset(src, d, ks))
	}
	if !blankBefore(src, s) || !onlyTrailing(src, e) {
		return nil
	}
	return []string{src[:lineStart(src, s)] + src[lineEnd(src, e):]}
}

// hyphenOffset 返回块序列第 i 项的 "-" 偏移。
func hyphenOffset(src string, d *Document, sq *ast.SequenceNode, i int) (int, bool) {
	if i < len(sq.Entries) && sq.Entries[i] != nil && sq.Entries[i].Start != nil && sq.Entries[i].Start.Position != nil {
		return docOffset(src, d, sq.Entries[i].Start), true
	}
	s, _, ok := span(src, d, sq.Values[i])
	if !ok {
		return 0, false
	}
	j := s - 1
	for j >= 0 && (src[j] == ' ' || src[j] == '\t') {
		j--
	}
	if j < 0 || src[j] != '-' {
		return 0, false
	}
	return j, true
}

func insertSeqItem(src string, d *Document, sq *ast.SequenceNode, i int, vj []byte) []string {
	flow := string(compactJSON(vj))
	if i < 0 || i > len(sq.Values) {
		return nil
	}
	if sq.IsFlowStyle {
		if i < len(sq.Values) {
			s, _, ok := span(src, d, sq.Values[i])
			if !ok {
				return nil
			}
			return []string{splice(src, s, s, flow+", ")}
		}
		if sq.End == nil || sq.End.Position == nil {
			return nil
		}
		off := docOffset(src, d, sq.End)
		sep := ", "
		if len(sq.Values) == 0 {
			sep = ""
		}
		return []string{splice(src, off, off, sep+flow)}
	}
	if len(sq.Values) == 0 {
		return nil
	}
	ref := min(i, len(sq.Values)-1)
	h, ok := hyphenOffset(src, d, sq, ref)
	if !ok || !blankBefore(src, h) {
		return nil
	}
	indent := column(src, h) - 1
	pad := strings.Repeat(" ", indent)
	item := pad + "- " + flow
	if b, ok := renderBlock(vj, indent+2); ok {
		item = pad + "- " + b
	}
	if i < len(sq.Values) {
		at := lineStart(src, h)
		return []string{splice(src, at, at, item+"\n")}
	}
	_, e, ok := span(src, d, sq.Values[ref])
	if !ok {
		return nil
	}
	at := lineEnd(src, e)
	nl := ""
	if at == len(src) && !strings.HasSuffix(src, "\n") {
		nl = "\n"
	}
	return []string{splice(src, at, at, nl+item+"\n")}
}

func removeSeqItem(src string, d *Document, sq *ast.SequenceNode, i int) []string {
	if i < 0 || i >= len(sq.Values) {
		return nil
	}
	if len(sq.Values) == 1 {
		return emptyContainer(src, d, sq, "[]")
	}
	if sq.IsFlowStyle {
		return removeFlowItem(src, d, sq.Values, i)
	}
	h, ok := hyphenOffset(src, d, sq, i)
	if !ok || !blankBefore(src, h) {
		return nil
	}
	_, e, ok := span(src, d, sq.Values[i])
	if !ok || !onlyTrailing(src, e) {
		return nil
	}
	return []string{src[:lineStart(src, h)] + src[lineEnd(src, e):]}
}

// renameKey 只替换键的原文。
func renameKey(src string, d *Document, parent ast.Node, key, to string) []string {
	mv := entry(parent, key)
	if mv == nil || mv.Key == nil || mv.Key.GetToken() == nil {
		return nil
	}
	kt := mv.Key.GetToken()
	off := docOffset(src, d, kt)
	end := tokenEnd(src, off, kt, mv.Key)
	if end <= off {
		return nil
	}
	return []string{splice(src, off, end, yamlKey(to))}
}

// emptyContainer 把容器节点整体替换为空集合 empty。
func emptyContainer(src string, d *Document, n ast.Node, empty string) []string {
	s, e, ok := span(src, d, n)
	if !ok {
		return nil
	}
	return []string{splice(src, s, e, empty)}
}

// removeFlowItem 删除流格式集合的第 i 项及相邻的逗号。
func removeFlowItem(src string, d *Document, items []ast.Node, i int) []string {
	s, e, ok := span(src, d, items[i])
	if !ok {
		return nil
	}
	if mv, isMV := items[i].(*ast.MappingValueNode); isMV && mv.Key != nil && mv.Key.GetToken() != nil {
		s = min(s, docOffset(src, d, mv.Key.GetToken()))
	}
	if i+1 < len(items) {
		ns, _, ok := span(src, d, items[i+1])
		if mv, isMV := items[i+1].(*ast.MappingValueNode); isMV && mv.Key != nil && mv.Key.GetToken() != nil {
			ns = min(ns, docOffset(src, d, mv.Key.GetToken()))
		}
		if !ok {
			return nil
		}
		return []string{src[:s] + src[ns:]}
	}
	_, pe, ok := span(src, d, items[i-1])
	if !ok {
		return nil
	}
	return []string{src[:pe] + src[e:]}
}

// ---- 保持键顺序的 JSON 值 ----

// omap 是保持键顺序的 JSON 对象。
type omap struct {
	keys []string
	vals map[string]any
}

func decodeOrdered(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, fmt.Errorf("解析 JSON：%w", err)
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		m := &omap{vals: map[string]any{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := kt.(string)
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			if _, dup := m.vals[k]; !dup {
				m.keys = append(m.keys, k)
			}
			m.vals[k] = v
		}
		_, err = dec.Token()
		return m, err
	case json.Delim('['):
		out := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		_, err = dec.Token()
		return out, err
	}
	return t, nil
}

func encodeOrdered(v any) []byte {
	var b bytes.Buffer
	writeOrdered(&b, v)
	return b.Bytes()
}

func writeOrdered(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case *omap:
		b.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			writeOrdered(b, x.vals[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeOrdered(b, e)
		}
		b.WriteByte(']')
	case json.Number:
		b.WriteString(string(x))
	default:
		eb, _ := json.Marshal(x)
		b.Write(eb)
	}
}

func compactJSON(vj []byte) []byte {
	var b bytes.Buffer
	if json.Compact(&b, vj) != nil {
		return vj
	}
	return b.Bytes()
}

// canonicalJSON 把 JSON 规范化（键排序，数字保留原文）用于比较。
func canonicalJSON(b []byte) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return "\x00invalid"
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func splitPointer(p string) []string {
	if p == "" {
		return nil
	}
	segs := strings.Split(p[1:], "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return segs
}

func joinPointer(segs []string) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteByte('/')
		b.WriteString(escapePtr(s))
	}
	return b.String()
}

func lookupOrdered(v any, segs []string) any {
	for _, s := range segs {
		switch x := v.(type) {
		case *omap:
			v = x.vals[s]
		case []any:
			i, _ := strconv.Atoi(s)
			v = x[i]
		}
	}
	return v
}

// applyOrdered 按 JSON 语义执行一条操作，返回新的根（原值不被修改的部分共享）。
func applyOrdered(cur any, segs []string, op string, val any) (any, error) {
	seg, last := segs[0], len(segs) == 1
	switch x := cur.(type) {
	case *omap:
		nm := &omap{keys: append([]string(nil), x.keys...), vals: make(map[string]any, len(x.vals)+1)}
		for k, v := range x.vals {
			nm.vals[k] = v
		}
		child, exists := x.vals[seg]
		if last && op == "rename" {
			nk := val.(string)
			if !exists {
				return nil, fmt.Errorf("键 %q 不存在", seg)
			}
			if _, dup := x.vals[nk]; dup && nk != seg {
				return nil, fmt.Errorf("键 %q 已存在", nk)
			}
			for i, k := range nm.keys {
				if k == seg {
					nm.keys[i] = nk
				}
			}
			delete(nm.vals, seg)
			nm.vals[nk] = child
			return nm, nil
		}
		if last {
			if op == "remove" {
				if !exists {
					return nil, fmt.Errorf("键 %q 不存在", seg)
				}
				delete(nm.vals, seg)
				nm.keys = removeString(nm.keys, seg)
				return nm, nil
			}
			if !exists {
				nm.keys = append(nm.keys, seg)
			}
			nm.vals[seg] = val
			return nm, nil
		}
		if !exists {
			return nil, fmt.Errorf("键 %q 不存在", seg)
		}
		nv, err := applyOrdered(child, segs[1:], op, val)
		if err != nil {
			return nil, err
		}
		nm.vals[seg] = nv
		return nm, nil
	case []any:
		if op == "rename" && last {
			return nil, errors.New("rename 只能用于映射键")
		}
		i := len(x)
		if seg != "-" {
			n, err := strconv.Atoi(seg)
			if err != nil || n < 0 || n > len(x) || (n == len(x) && (op == "remove" || !last)) {
				return nil, fmt.Errorf("数组下标 %q 越界（长度 %d）", seg, len(x))
			}
			i = n
		} else if op == "remove" || !last {
			return nil, errors.New(`"-" 只能用于追加`)
		}
		out := append([]any(nil), x...)
		if !last {
			nv, err := applyOrdered(x[i], segs[1:], op, val)
			if err != nil {
				return nil, err
			}
			out[i] = nv
			return out, nil
		}
		switch {
		case op == "remove":
			return append(out[:i], out[i+1:]...), nil
		case op == "add" || i == len(x):
			out = append(out[:i], append([]any{val}, out[i:]...)...)
			return out, nil
		default:
			out[i] = val
			return out, nil
		}
	}
	return nil, fmt.Errorf("路径段 %q 的父节点不是对象或数组", seg)
}

func removeString(list []string, s string) []string {
	out := list[:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}
