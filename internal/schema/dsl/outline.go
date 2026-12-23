package dsl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 大应用的按需读取（ADR-511）：大纲、读资源 / 路径、依赖签名、搜索。做应用的 agent 先看大纲，再只读要改的资源与
// 它依赖的资源签名，不必把整份 DSL 放进上下文。

// OutlineItem 是大纲中的一个资源。
type OutlineItem struct {
	Kind      Kind   `json:"kind"`
	Name      string `json:"name"`
	ID        string `json:"id,omitempty"`
	Title     string `json:"title,omitempty"`
	Hash      string `json:"hash"`      // 资源文本的 sha256（按路径修改的 ifHash）
	StartLine int    `json:"startLine"` // 在整份 DSL 中的起始行
	EndLine   int    `json:"endLine"`   // 在整份 DSL 中的结束行（含）
	Lines     int    `json:"lines"`
	Bytes     int    `json:"bytes"`
	Summary   string `json:"summary,omitempty"` // 一行摘要：对象的字段、视图的对象与类型等
}

// ResourceHash 返回资源文本的哈希（与 schema.TextHash 相同算法：sha256 十六进制；文本以换行结尾）。
func ResourceHash(d *Document) string {
	s := d.Source
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Outline 按文档顺序列出全部资源。
func Outline(docs []*Document) []OutlineItem {
	out := make([]OutlineItem, 0, len(docs))
	for _, d := range docs {
		lines := strings.Count(strings.TrimRight(d.Source, "\n"), "\n") + 1
		out = append(out, OutlineItem{Kind: d.Kind(), Name: d.Name(), ID: d.ID(), Title: docTitle(d), Hash: ResourceHash(d),
			StartLine: d.StartLine, EndLine: d.StartLine + lines - 1, Lines: lines, Bytes: len(d.Source),
			Summary: summaryOf(d)})
	}
	return out
}

func docTitle(d *Document) string {
	m, _ := d.Value.(map[string]any)
	md, _ := m["metadata"].(map[string]any)
	s, _ := md["title"].(string)
	return s
}

const maxSummary = 200

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func summaryOf(d *Document) string {
	switch r := d.Resource.(type) {
	case *Object:
		var names []string
		if r.Spec.Schema != nil {
			names = r.Spec.Schema.Properties.Names()
		}
		s := fmt.Sprintf("%d 个字段：%s", len(names), strings.Join(names, ", "))
		if r.Spec.StateMachine != nil {
			s += fmt.Sprintf("；状态机 %s（%d 个流转）", r.Spec.StateMachine.Field, len(r.Spec.StateMachine.Transitions))
		}
		return clip(s, maxSummary)
	case *View:
		return clip("对象 "+r.Spec.Object+"，"+r.Spec.Type, maxSummary)
	case *Form:
		return "对象 " + r.Spec.Object
	case *Approval:
		return fmt.Sprintf("对象 %s，%d 个步骤", r.Spec.Object, len(r.Spec.Steps))
	case *Action:
		run := r.Spec.Run.Workflow
		if run == "" {
			run = r.Spec.Run.Script
		}
		return clip("对象 "+r.Spec.Object+"，执行 "+run, maxSummary)
	case *Role:
		return fmt.Sprintf("%d 条权限", len(r.Spec.Permissions))
	}
	return ""
}

// FindDocument 按稳定 ID 或 "<Kind>/<name>" 查找资源；找不到时返回 nil。
func FindDocument(docs []*Document, ref string) *Document {
	for _, d := range docs {
		if (d.ID() != "" && d.ID() == ref) || ResourceKey(d.Kind(), d.Name()) == ref {
			return d
		}
	}
	return nil
}

// ReadPath 返回资源中 ptr 处节点的原文（整行，含缩进与注释）及其在整份 DSL 中的起止行；ptr 为空时返回整个资源。
func ReadPath(d *Document, ptr string) (string, int, int, error) {
	src := d.Source
	if ptr == "" {
		return src, d.StartLine, d.StartLine + strings.Count(strings.TrimRight(src, "\n"), "\n"), nil
	}
	n := d.nodeAt(ptr)
	if n == nil {
		return "", 0, 0, fmt.Errorf("路径 %s 不存在", ptr)
	}
	// AST 的行号相对资源文本：按资源文本求偏移。
	local := *d
	local.StartLine = 1
	s, e, ok := span(src, &local, n)
	if !ok {
		return "", 0, 0, fmt.Errorf("无法定位路径 %s", ptr)
	}
	// 映射值：从键所在行开始。
	segs := splitPointer(ptr)
	if parent := unwrap(d.nodeAt(joinPointer(segs[:len(segs)-1]))); parent != nil {
		if mv := entry(parent, segs[len(segs)-1]); mv != nil && mv.Key != nil && mv.Key.GetToken() != nil {
			s = min(s, docOffset(src, &local, mv.Key.GetToken()))
		}
	}
	ls, le := lineStart(src, s), lineEnd(src, e)
	from := d.StartLine + strings.Count(src[:ls], "\n")
	to := from + strings.Count(strings.TrimRight(src[ls:le], "\n"), "\n")
	return src[ls:le], from, to, nil
}

// Signature 是一个被依赖资源的签名：引用方需要知道的名字、类型与可选值，不含实现细节。
type Signature struct {
	Kind      Kind   `json:"kind"`
	Name      string `json:"name"`
	Title     string `json:"title,omitempty"`
	Hash      string `json:"hash"`
	Signature string `json:"signature"`
}

// DependencySignatures 返回 d 引用的其他资源的签名（引用关系同 References），按 Kind/name 排序。
func DependencySignatures(app *App, d *Document) []Signature {
	docs := make([]*Document, 0, len(app.docs))
	for _, x := range app.docs {
		docs = append(docs, x)
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Index < docs[j].Index })
	refs := References(docs)[ResourceKey(d.Kind(), d.Name())]
	out := make([]Signature, 0, len(refs))
	for _, k := range refs {
		x := FindDocument(docs, k)
		if x == nil {
			continue
		}
		out = append(out, Signature{Kind: x.Kind(), Name: x.Name(), Title: docTitle(x), Hash: ResourceHash(x), Signature: signatureOf(x)})
	}
	return out
}

// ResourceSignature 返回资源的签名文本。
func ResourceSignature(d *Document) string { return signatureOf(d) }

func signatureOf(d *Document) string {
	o, ok := d.Resource.(*Object)
	if !ok {
		if s := summaryOf(d); s != "" {
			return s
		}
		return docTitle(d)
	}
	var b strings.Builder
	req := map[string]bool{}
	if o.Spec.Schema != nil {
		for _, r := range o.Spec.Schema.Required {
			req[r] = true
		}
		for _, p := range o.Spec.Schema.Properties {
			f := p.Schema
			if f == nil {
				continue
			}
			lt, _ := f.LogicalType()
			fmt.Fprintf(&b, "%s: %s", p.Name, lt)
			if f.Title != "" {
				fmt.Fprintf(&b, "（%s）", f.Title)
			}
			if req[p.Name] {
				b.WriteString(" 必填")
			}
			if ev := f.EnumValues(); len(ev) > 0 {
				b.WriteString(" 可选 " + strings.Join(ev, "|"))
			}
			if f.XRef != nil {
				t := f.XRef.Object
				if f.XRef.App != "" {
					t = f.XRef.App + "." + t
				}
				b.WriteString(" → " + t)
			}
			switch {
			case f.IsComputed():
				b.WriteString(" 计算")
			case f.IsReadOnly():
				b.WriteString(" 只读")
			}
			b.WriteByte('\n')
		}
	}
	rels := make([]string, 0, len(o.Spec.Relations))
	for k, r := range o.Spec.Relations {
		rels = append(rels, k+" → "+r.Object+"."+r.Field)
	}
	sort.Strings(rels)
	if len(rels) > 0 {
		b.WriteString("关系：" + strings.Join(rels, "，") + "\n")
	}
	if sm := o.Spec.StateMachine; sm != nil {
		fmt.Fprintf(&b, "状态机 %s，初始 %s；流转：", sm.Field, sm.Initial)
		for i, t := range sm.Transitions {
			if i > 0 {
				b.WriteString("，")
			}
			fmt.Fprintf(&b, "%s（%s → %s）", t.Name, strings.Join(t.From, "|"), t.To)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// SearchOptions 是 Search 的选项。
type SearchOptions struct {
	Kind   Kind // 只搜该 kind；空为全部
	Regexp bool // 查询为正则（RE2）；否则为不区分大小写的子串
	Keys   bool // 同时匹配键名
	Limit  int  // 最多返回的命中数，默认 100
}

// SearchHit 是一处命中。
type SearchHit struct {
	Kind  Kind   `json:"kind"`
	Name  string `json:"name"`
	ID    string `json:"id,omitempty"`
	Path  string `json:"path"`
	Line  int    `json:"line"`
	Value string `json:"value"` // 命中的值（键名命中时为键名），过长时截断
}

// Search 在资源的字符串值（与可选的键名）中查找 q，按文档与行号排序。正则不合法时返回 nil。
func Search(docs []*Document, q string, o SearchOptions) []SearchHit {
	match := func(s string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(q)) }
	if o.Regexp {
		re, err := regexp.Compile(q)
		if err != nil {
			return nil
		}
		match = re.MatchString
	}
	if o.Limit <= 0 {
		o.Limit = 100
	}
	var out []SearchHit
	for _, d := range docs {
		if o.Kind != "" && d.Kind() != o.Kind {
			continue
		}
		var hits []SearchHit
		add := func(p, v string) {
			hits = append(hits, SearchHit{Kind: d.Kind(), Name: d.Name(), ID: d.ID(), Path: p, Line: d.Pos(p).Line, Value: clip(v, 160)})
		}
		var walk func(v any, p string)
		walk = func(v any, p string) {
			switch x := v.(type) {
			case map[string]any:
				for k, c := range x {
					cp := p + "/" + escapePtr(k)
					if o.Keys && match(k) {
						add(cp, k)
					}
					walk(c, cp)
				}
			case []any:
				for i, c := range x {
					walk(c, p+"/"+strconv.Itoa(i))
				}
			case string:
				if match(x) {
					add(p, x)
				}
			}
		}
		walk(d.Value, "")
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].Line != hits[j].Line {
				return hits[i].Line < hits[j].Line
			}
			return hits[i].Path < hits[j].Path
		})
		out = append(out, hits...)
		if len(out) >= o.Limit {
			return out[:o.Limit]
		}
	}
	return out
}
