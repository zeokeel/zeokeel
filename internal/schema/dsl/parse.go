package dsl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"

	"github.com/zeokeel/zeokeel/internal/run"
)

// Pos 是输入文本中的位置（行、列均从 1 开始，列按字符计）。
type Pos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Document 是多文档输入中的一个 DSL 资源。
type Document struct {
	Index     int      // 非空文档的序号（0 起）
	Source    string   // 该文档的原始 YAML 文本（保留注释与键顺序）
	StartLine int      // Source 第一行在整个输入中的行号
	JSON      []byte   // 等价 JSON（保持键顺序、数字字面量原文）
	Value     any      // JSON 的通用解码结果（数字为 json.Number）
	Resource  Resource // 类型化资源；kind 未知或结构不符时为 nil
	DecodeErr error    // 类型化解码失败的原因

	ast  *ast.DocumentNode
	pos  map[string]Pos // JSON Pointer → 位置
	hash *[32]byte      // Source 的 SHA-256（增量检查用，首次用到时计算）
}

// Kind 返回文档的 kind（取自原始值，可能是未知 kind）。
func (d *Document) Kind() Kind { return Kind(d.str("kind")) }

// APIVersion 返回文档的 apiVersion。
func (d *Document) APIVersion() string { return d.str("apiVersion") }

// Name 返回 metadata.name。
func (d *Document) Name() string {
	m, _ := d.Value.(map[string]any)
	md, _ := m["metadata"].(map[string]any)
	s, _ := md["name"].(string)
	return s
}

// ID 返回 metadata.id。
func (d *Document) ID() string {
	m, _ := d.Value.(map[string]any)
	md, _ := m["metadata"].(map[string]any)
	s, _ := md["id"].(string)
	return s
}

func (d *Document) str(k string) string {
	m, _ := d.Value.(map[string]any)
	s, _ := m[k].(string)
	return s
}

// Pos 返回 JSON Pointer 对应的位置（整个输入中的行号）；该路径不存在时返回最近的祖先的位置。
func (d *Document) Pos(ptr string) Pos {
	for {
		if p, ok := d.pos[ptr]; ok {
			p.Line += d.StartLine - 1 // pos 中的行号相对文档（解析缓存按文本共享）
			return p
		}
		if ptr == "" {
			return Pos{Line: d.StartLine, Column: 1}
		}
		i := strings.LastIndexByte(ptr, '/')
		if i < 0 {
			ptr = ""
		} else {
			ptr = ptr[:i]
		}
	}
}

var docMarker = regexp.MustCompile(`^(---|\.\.\.)(\s|$)`)

type chunk struct {
	text      string
	startLine int
}

// splitDocuments 按 "---" / "..." 标记把输入切成文档片段。标记行上的内容（"--- {a: 1}"）以空格替换标记后保留。
func splitDocuments(src string) []chunk {
	lines := strings.SplitAfter(src, "\n")
	var out []chunk
	cur := chunk{startLine: 1}
	var b strings.Builder
	for i, ln := range lines {
		if docMarker.MatchString(ln) {
			cur.text = b.String()
			out = append(out, cur)
			b.Reset()
			rest := ln[3:]
			if strings.TrimSpace(rest) == "" || strings.HasPrefix(ln, "...") {
				cur = chunk{startLine: i + 2}
				continue
			}
			cur = chunk{startLine: i + 1}
			b.WriteString("   " + rest)
			continue
		}
		b.WriteString(ln)
	}
	cur.text = b.String()
	return append(out, cur)
}

// Parse 解析多文档 YAML（或 JSON）输入（第 5.16 节第 1 步）。返回全部非空文档；语法错误作为诊断返回，
// 出错的文档不出现在结果中。
func Parse(src []byte) ([]*Document, Diagnostics) {
	if d, ok := bareCRDiag(src); ok {
		return nil, Diagnostics{d}
	}
	var chunks []chunk
	for _, ch := range splitDocuments(string(src)) {
		if strings.TrimSpace(ch.text) != "" {
			chunks = append(chunks, ch)
		}
	}
	parsed := make([]parsedChunk, len(chunks))
	parseChunks(chunks, parsed, int64(len(src)) >= cacheMinBytes.Load())
	var docs []*Document
	var ds Diagnostics
	idx := 0
	for _, pc := range parsed {
		switch {
		case pc.diag != nil:
			d := *pc.diag
			d.Doc = idx
			ds = append(ds, d)
		case pc.doc != nil:
			pc.doc.Index = idx
			docs = append(docs, pc.doc)
		default:
			continue // 只有注释的文档不占序号
		}
		idx++
	}
	return docs, ds
}

// parsedChunk 是单个文档的解析结果：doc 与 diag 至多一个非空；都为空表示只有注释。
type parsedChunk struct {
	doc  *Document
	diag *Diagnostic
}

// parallelParseMin 是并行解析的最少文档数；文档少时并行的调度开销大于收益。
const parallelParseMin = 64

// parseChunks 逐个解析文档（大应用，ADR-504）：文档之间互不依赖，数量多时按 CPU 数并行，结果按原顺序写回。
func parseChunks(chunks []chunk, out []parsedChunk, cache bool) {
	workers := min(runtime.GOMAXPROCS(0), len(chunks)/parallelParseMin+1)
	if workers <= 1 {
		for i, ch := range chunks {
			out[i] = parseChunk(ch, cache)
		}
		return
	}
	var next atomic.Int64
	g, ctx := run.WithContext(context.Background())
	for w := 0; w < workers; w++ {
		g.Go("dsl.parse", func(context.Context) error {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(chunks) || ctx.Err() != nil {
					return nil
				}
				out[i] = parseChunk(chunks[i], cache)
			}
		})
	}
	if err := g.Wait(); err != nil {
		// 解析过程 panic（不应发生）时退回顺序解析，让错误在调用方的 goroutine 中照常暴露。
		for i, ch := range chunks {
			out[i] = parseChunk(ch, cache)
		}
	}
}

// parsed 是一个文档与位置无关的解析结果（AST、等价 JSON、通用值、相对文档的位置），按文本缓存、只读共享。
type parsed struct {
	json  []byte
	value any
	ast   *ast.DocumentNode
	pos   map[string]Pos
	res   Resource // 类型化资源，只读共享（TestCompileDoesNotMutateResources 守住）
	err   error
}

// parseCache 按文档文本缓存解析结果（大应用，ADR-511）：保存一个资源时其余资源的文本不变，不必重新解析 YAML。
// 超过 maxParseCacheBytes 时整体清空。
var parseCache struct {
	sync.Mutex
	m     map[string]*parsed
	bytes int
}

var maxParseCacheBytes = 512 << 20

func cachedParse(text string) *parsed {
	parseCache.Lock()
	defer parseCache.Unlock()
	return parseCache.m[text]
}

func storeParse(text string, p *parsed) {
	parseCache.Lock()
	defer parseCache.Unlock()
	// AST、通用值与位置表实测约为文本的 80 倍（kitchen 用例 8 KB 文本占 630 KB 堆）。
	size := 96*len(text) + 3*len(p.json)
	if parseCache.m == nil || parseCache.bytes+size > maxParseCacheBytes {
		parseCache.m, parseCache.bytes = map[string]*parsed{}, 0
	}
	if _, ok := parseCache.m[text]; !ok {
		parseCache.m[text] = p
		parseCache.bytes += size
	}
}

// parseChunk 解析一个文档；Index 由 Parse 按顺序填写。
// cache 为 false（小应用）时不查也不写解析缓存。
func parseChunk(ch chunk, cache bool) parsedChunk {
	if cache {
		if p := cachedParse(ch.text); p != nil {
			return parsedChunk{doc: newDocument(ch, p)}
		}
	}
	f, err := parser.ParseBytes([]byte(ch.text), parser.ParseComments)
	if err != nil {
		d := syntaxDiag(0, ch, err)
		return parsedChunk{diag: &d}
	}
	var body ast.Node
	var dn *ast.DocumentNode
	for _, d := range f.Docs {
		if d.Body != nil && d.Body.Type() != ast.CommentType {
			body, dn = d.Body, d
			break
		}
	}
	if body == nil {
		return parsedChunk{}
	}
	c := &converter{start: 1, lines: strings.Split(ch.text, "\n"), pos: map[string]Pos{}, anchors: map[string]ast.Node{}}
	var buf bytes.Buffer
	if err := c.convert(body, "", &buf); err != nil {
		d := Diagnostic{Severity: SeverityError, Step: 1, Code: CodeSyntax, Message: err.Error()}
		var ce *convError
		if errors.As(err, &ce) {
			d.Line, d.Column, d.Path, d.Message = ce.pos.Line+ch.startLine-1, ce.pos.Column, ce.ptr, ce.msg
		}
		return parsedChunk{diag: &d}
	}
	p := &parsed{json: buf.Bytes(), ast: dn, pos: c.pos}
	_ = decodeJSON(p.json, &p.value)
	p.res, p.err = decodeResource(p)
	if cache {
		storeParse(ch.text, p)
	}
	return parsedChunk{doc: newDocument(ch, p)}
}

// newDocument 由解析结果生成本次的文档。大应用的解析结果按文本缓存，类型化资源与通用值在多次解析之间只读共享：
// 校验、编译与保存都不得改写它们（TestCompileDoesNotMutateResources 守住；要改的测试先 Clone）。
func newDocument(ch chunk, p *parsed) *Document {
	return &Document{Source: ch.text, StartLine: ch.startLine, JSON: p.json, Value: p.value, ast: p.ast, pos: p.pos,
		Resource: p.res, DecodeErr: p.err}
}

// decodeResource 解码类型化资源（kind 未知时为 nil）。
func decodeResource(p *parsed) (Resource, error) {
	m, ok := p.value.(map[string]any)
	if !ok {
		return nil, nil
	}
	k, _ := m["kind"].(string)
	r := newResource(Kind(k))
	if r == nil {
		return nil, nil
	}
	if err := decodeJSON(p.json, r); err != nil {
		return nil, err
	}
	return r, nil
}

func syntaxDiag(idx int, ch chunk, err error) Diagnostic {
	d := Diagnostic{Severity: SeverityError, Step: 1, Code: CodeSyntax, Doc: idx,
		Message: "YAML 语法错误：" + err.Error()}
	var ye yaml.Error
	if errors.As(err, &ye) {
		d.Message = "YAML 语法错误：" + ye.GetMessage()
		if tk := ye.GetToken(); tk != nil && tk.Position != nil {
			d.Line = ch.startLine + tk.Position.Line - 1
			d.Column = tk.Position.Column
		}
	}
	return d
}

type convError struct {
	pos Pos
	ptr string
	msg string
}

func (e *convError) Error() string { return fmt.Sprintf("%d:%d %s", e.pos.Line, e.pos.Column, e.msg) }

type converter struct {
	start   int
	lines   []string
	pos     map[string]Pos
	anchors map[string]ast.Node
	depth   int
}

func (c *converter) tokPos(tk *token.Token) Pos {
	if tk == nil || tk.Position == nil {
		return Pos{Line: c.start, Column: 1}
	}
	return Pos{Line: c.start + tk.Position.Line - 1, Column: tk.Position.Column}
}

// nodePos 返回节点在文本中的起点：映射取第一个键的位置。
func (c *converter) nodePos(n ast.Node) Pos {
	switch v := n.(type) {
	case *ast.MappingNode:
		if len(v.Values) > 0 {
			return c.nodePos(v.Values[0])
		}
		return c.tokPos(v.Start)
	case *ast.MappingValueNode:
		return c.tokPos(v.Key.GetToken())
	case *ast.SequenceNode:
		return c.tokPos(v.Start)
	case *ast.AnchorNode:
		return c.tokPos(v.Start)
	case *ast.TagNode:
		return c.tokPos(v.Start)
	}
	return c.tokPos(n.GetToken())
}

func escapePtr(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

var jsonNumberRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func (c *converter) fail(n ast.Node, ptr, format string, args ...any) error {
	return &convError{pos: c.nodePos(n), ptr: ptr, msg: fmt.Sprintf(format, args...)}
}

func (c *converter) convert(n ast.Node, ptr string, buf *bytes.Buffer) error {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > 200 {
		return c.fail(n, ptr, "嵌套层次过深")
	}
	if _, ok := c.pos[ptr]; !ok {
		c.pos[ptr] = c.nodePos(n)
	}
	switch v := n.(type) {
	case *ast.DocumentNode:
		return c.convert(v.Body, ptr, buf)
	case *ast.AnchorNode:
		c.anchors[v.Name.GetToken().Value] = v.Value
		return c.convert(v.Value, ptr, buf)
	case *ast.AliasNode:
		name := v.Value.GetToken().Value
		target, ok := c.anchors[name]
		if !ok {
			return c.fail(n, ptr, "未定义的锚点 %q", name)
		}
		return c.convert(target, ptr, buf)
	case *ast.TagNode:
		return c.convert(v.Value, ptr, buf)
	case *ast.MappingNode:
		return c.mapping(v.Values, ptr, buf)
	case *ast.MappingValueNode:
		return c.mapping([]*ast.MappingValueNode{v}, ptr, buf)
	case *ast.SequenceNode:
		buf.WriteByte('[')
		for i, item := range v.Values {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := c.convert(item, ptr+"/"+strconv.Itoa(i), buf); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case *ast.NullNode:
		buf.WriteString("null")
		return nil
	case *ast.FloatNode:
		lit := strings.ReplaceAll(v.GetToken().Value, "_", "")
		if jsonNumberRe.MatchString(lit) {
			buf.WriteString(lit)
			return nil
		}
		if math.IsInf(v.Value, 0) || math.IsNaN(v.Value) {
			return c.fail(n, ptr, "不支持的数值 %s", v.GetToken().Value)
		}
		buf.WriteString(strconv.FormatFloat(v.Value, 'g', -1, 64))
		return nil
	case *ast.InfinityNode, *ast.NanNode:
		return c.fail(n, ptr, "不支持的数值 %s", n.GetToken().Value)
	case *ast.LiteralNode:
		b, _ := json.Marshal(v.Value.Value)
		buf.Write(b)
		return nil
	case ast.ScalarNode:
		b, err := json.Marshal(v.GetValue())
		if err != nil {
			return c.fail(n, ptr, "无法转换为 JSON 的值：%v", err)
		}
		buf.Write(b)
		return nil
	}
	return c.fail(n, ptr, "不支持的 YAML 节点类型 %s", n.Type())
}

func (c *converter) mapping(values []*ast.MappingValueNode, ptr string, buf *bytes.Buffer) error {
	buf.WriteByte('{')
	seen := map[string]bool{}
	first := true
	var emit func(values []*ast.MappingValueNode, merged bool) error
	emit = func(values []*ast.MappingValueNode, merged bool) error {
		for _, mv := range values {
			if _, ok := mv.Key.(*ast.MergeKeyNode); ok {
				target := mv.Value
				if al, ok := target.(*ast.AliasNode); ok {
					t, ok := c.anchors[al.Value.GetToken().Value]
					if !ok {
						return c.fail(mv, ptr, "未定义的锚点 %q", al.Value.GetToken().Value)
					}
					target = t
				}
				if an, ok := target.(*ast.AnchorNode); ok {
					target = an.Value
				}
				m, ok := target.(*ast.MappingNode)
				if !ok {
					return c.fail(mv, ptr, "合并键 << 的值必须是映射")
				}
				if err := emit(m.Values, true); err != nil {
					return err
				}
				continue
			}
			key, err := c.keyString(mv.Key)
			if err != nil {
				return c.fail(mv, ptr, "%s", err.Error())
			}
			if seen[key] {
				if merged {
					continue
				}
				return c.fail(mv, ptr+"/"+escapePtr(key), "重复的键 %q", key)
			}
			seen[key] = true
			if !first {
				buf.WriteByte(',')
			}
			first = false
			kb, _ := json.Marshal(key)
			buf.Write(kb)
			buf.WriteByte(':')
			child := ptr + "/" + escapePtr(key)
			if !merged {
				c.pos[child] = c.tokPos(mv.Key.GetToken())
			}
			if err := c.convert(mv.Value, child, buf); err != nil {
				return err
			}
		}
		return nil
	}
	// 显式键在前；合并键（<<）中与已有键重复的项被忽略。
	var direct, merges []*ast.MappingValueNode
	for _, mv := range values {
		if _, ok := mv.Key.(*ast.MergeKeyNode); ok {
			merges = append(merges, mv)
		} else {
			direct = append(direct, mv)
		}
	}
	if err := emit(direct, false); err != nil {
		return err
	}
	if err := emit(merges, true); err != nil {
		return err
	}
	buf.WriteByte('}')
	return nil
}

func (c *converter) keyString(k ast.MapKeyNode) (string, error) {
	switch v := k.(type) {
	case *ast.StringNode:
		return v.Value, nil
	case ast.ScalarNode:
		if v.GetToken() != nil {
			return v.GetToken().Value, nil
		}
	}
	return "", fmt.Errorf("映射的键必须是标量")
}

// byteOffset 把（行, 字符列）转换为 text 中的字节偏移，用于基于原始文本的改写。
// bareCRDiag：单独的回车符（不是 CRLF 的一部分）在 YAML 里算换行，而平台的行列与改写偏移都按 LF 计算，
// 两者对不上会让位置错位、改写越界；直接作为语法错误返回（行列按 LF 计算，列从 1 开始）。
func bareCRDiag(src []byte) (Diagnostic, bool) {
	line, lineStart := 1, 0
	for i, b := range src {
		switch {
		case b == '\n':
			line, lineStart = line+1, i+1
		case b == '\r' && (i+1 >= len(src) || src[i+1] != '\n'):
			col := utf8.RuneCount(src[lineStart:i]) + 1
			return Diagnostic{Severity: SeverityError, Step: 1, Code: CodeSyntax, Line: line, Column: col,
				Message: "不支持单独的回车符（CR）换行，请改用 LF 或 CRLF 换行"}, true
		}
	}
	return Diagnostic{}, false
}

func byteOffset(text string, line, col int) int {
	starts := lineStartsOf(text)
	if line < 1 {
		line = 1
	}
	if line > len(starts) {
		return len(text)
	}
	off := starts[line-1]
	for c := 1; c < col && off < len(text) && text[off] != '\n'; c++ {
		_, size := utf8.DecodeRuneInString(text[off:])
		off += size
	}
	return off
}

// lineTable 缓存最近一段文本的行首偏移（大应用，ADR-504）：改写类函数对同一段文本反复按行列求偏移，
// 原先每次从头数行，随文本长度与编辑数相乘。按字符串底层指针与长度识别同一段文本。
type lineTable struct {
	data   *byte
	n      int
	starts []int
}

var lastLines atomic.Pointer[lineTable]

func lineStartsOf(text string) []int {
	p := unsafe.StringData(text)
	if t := lastLines.Load(); t != nil && t.data == p && t.n == len(text) {
		return t.starts
	}
	starts := make([]int, 1, strings.Count(text, "\n")+1)
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	lastLines.Store(&lineTable{data: p, n: len(text), starts: starts})
	return starts
}

// setParseCacheLimit 供测试调整解析缓存上限，返回恢复函数。
func setParseCacheLimit(n int) func() {
	parseCache.Lock()
	old := maxParseCacheBytes
	maxParseCacheBytes, parseCache.m, parseCache.bytes = n, nil, 0
	parseCache.Unlock()
	return func() {
		parseCache.Lock()
		maxParseCacheBytes, parseCache.m, parseCache.bytes = old, nil, 0
		parseCache.Unlock()
	}
}
