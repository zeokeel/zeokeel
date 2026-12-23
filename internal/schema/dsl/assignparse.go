package dsl

import (
	"context"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/zeokeel/zeokeel/internal/run"
)

// assignDoc 是分配稳定 ID 需要的一个文档的信息：AST（定位插入点）与 kind、名称、字段名、流转数、索引数。
// full 为 true 表示来自完整解析（解析缓存命中或小应用），否则只解析了 YAML（light）。
type assignDoc struct {
	d           *Document
	kind        Kind
	name        string
	object      bool // 解码为 Object（解码失败时与完整解析一样只补 metadata.id）
	props       []string
	transitions int
	indexes     int
	full        bool
}

func fullAssignDoc(d *Document) assignDoc {
	a := assignDoc{d: d, kind: d.Kind(), name: d.Name(), full: true}
	if o, ok := d.Resource.(*Object); ok {
		a.object = true
		if o.Spec.Schema != nil {
			for _, p := range o.Spec.Schema.Properties {
				a.props = append(a.props, p.Name)
			}
		}
		if o.Spec.StateMachine != nil {
			a.transitions = len(o.Spec.StateMachine.Transitions)
		}
		a.indexes = len(o.Spec.Indexes)
	}
	return a
}

// parseForAssign 为分配 ID 解析输入（大应用，ADR-516）。
// 要补 ID 的文档改写后文本就变了，原文的完整解析（JSON 转换、通用值、类型化解码）与解析缓存都用不上，
// 所以大应用解析缓存未命中的文档只解析 YAML、从 AST 读出所需信息；含锚点、别名、标签、合并键，
// 或 kind / 名称不是普通字符串的文档仍做完整解析，保证与完整解析的结果一致。
// 转换与解码层面的错误（重复键等）此时还没有发现，由调用方改写后对结果做完整解析时兜底（见 AssignIDsWith）。
// 返回 nil 文档与诊断表示有语法错误。
func parseForAssign(src []byte) ([]assignDoc, Diagnostics) {
	if int64(len(src)) < cacheMinBytes.Load() {
		docs, ds := Parse(src)
		if ds.HasErrors() {
			return nil, ds
		}
		out := make([]assignDoc, len(docs))
		for i, d := range docs {
			out[i] = fullAssignDoc(d)
		}
		return out, nil
	}
	if d, ok := bareCRDiag(src); ok {
		return nil, Diagnostics{d}
	}
	var chunks []chunk
	for _, ch := range splitDocuments(string(src)) {
		if strings.TrimSpace(ch.text) != "" {
			chunks = append(chunks, ch)
		}
	}
	res := make([]assignChunk, len(chunks))
	forEachChunk(len(chunks), func(i int) { res[i] = assignParseChunk(chunks[i]) })
	var out []assignDoc
	idx := 0
	for _, r := range res {
		if r.syntax {
			_, ds := Parse(src) // 语法错误：诊断与完整解析一致
			return nil, ds
		}
		if r.doc == nil {
			continue // 只有注释的文档不占序号
		}
		r.doc.d.Index = idx
		out = append(out, *r.doc)
		idx++
	}
	return out, nil
}

type assignChunk struct {
	doc    *assignDoc
	syntax bool
}

func assignParseChunk(ch chunk) assignChunk {
	if p := cachedParse(ch.text); p != nil {
		a := fullAssignDoc(newDocument(ch, p))
		return assignChunk{doc: &a}
	}
	f, err := parser.ParseBytes([]byte(ch.text), parser.ParseComments)
	if err != nil {
		return assignChunk{syntax: true}
	}
	var dn *ast.DocumentNode
	for _, d := range f.Docs {
		if d.Body != nil && d.Body.Type() != ast.CommentType {
			dn = d
			break
		}
	}
	if dn == nil {
		return assignChunk{}
	}
	if a, ok := lightAssignDoc(ch, dn); ok {
		return assignChunk{doc: &a}
	}
	pc := parseChunk(ch, true)
	if pc.diag != nil {
		return assignChunk{syntax: true}
	}
	if pc.doc == nil {
		return assignChunk{}
	}
	a := fullAssignDoc(pc.doc)
	return assignChunk{doc: &a}
}

// lightAssignDoc 从 AST 读出分配 ID 所需的信息；文档不是普通形式（见 parseForAssign）时返回 false。
func lightAssignDoc(ch chunk, dn *ast.DocumentNode) (assignDoc, bool) {
	var plain plainVisitor = true
	ast.Walk(&plain, dn.Body)
	if !plain {
		return assignDoc{}, false
	}
	if _, ok := dn.Body.(*ast.MappingNode); !ok {
		if _, ok := dn.Body.(*ast.MappingValueNode); !ok {
			return assignDoc{}, false
		}
	}
	d := &Document{Source: ch.text, StartLine: ch.startLine, ast: dn}
	kind, ok := plainString(d.nodeAt("/kind"))
	if !ok {
		return assignDoc{}, false
	}
	name, ok := plainString(d.nodeAt("/metadata/name"))
	if !ok {
		return assignDoc{}, false
	}
	a := assignDoc{d: d, kind: Kind(kind), name: name, object: Kind(kind) == KindObject}
	if !a.object {
		return a, true
	}
	var c converter
	for _, mv := range entries(d.nodeAt("/spec/schema/properties")) {
		k, err := c.keyString(mv.Key)
		if err != nil {
			return assignDoc{}, false
		}
		a.props = append(a.props, k)
	}
	if sq, ok := d.nodeAt("/spec/stateMachine/transitions").(*ast.SequenceNode); ok {
		a.transitions = len(sq.Values)
	}
	if sq, ok := d.nodeAt("/spec/indexes").(*ast.SequenceNode); ok {
		a.indexes = len(sq.Values)
	}
	return a, true
}

// plainString：节点是普通字符串时返回其值；节点不存在时返回空串（与完整解析取不到值一致）。
func plainString(n ast.Node) (string, bool) {
	switch v := n.(type) {
	case nil:
		return "", true
	case *ast.StringNode:
		return v.Value, true
	}
	return "", false
}

// plainVisitor 遍历 AST，遇到锚点、别名、标签或合并键时置为 false。
type plainVisitor bool

func (p *plainVisitor) Visit(n ast.Node) ast.Visitor {
	switch n.(type) {
	case *ast.AnchorNode, *ast.AliasNode, *ast.TagNode, *ast.MergeKeyNode:
		*p = false
		return nil
	}
	if !*p {
		return nil
	}
	return p
}

// forEachChunk 对 n 个文档并行执行 fn（与 parseChunks 同样的分工方式）。
func forEachChunk(n int, fn func(i int)) {
	workers := min(runtime.GOMAXPROCS(0), n/parallelParseMin+1)
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	g, ctx := run.WithContext(context.Background())
	for w := 0; w < workers; w++ {
		g.Go("dsl.assignparse", func(context.Context) error {
			for {
				i := int(next.Add(1) - 1)
				if i >= n || ctx.Err() != nil {
					return nil
				}
				fn(i)
			}
		})
	}
	if err := g.Wait(); err != nil {
		for i := 0; i < n; i++ {
			fn(i)
		}
	}
}
