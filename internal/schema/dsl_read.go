package schema

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 大应用的按需读取与重构（ADR-511）：读的是当前草稿，无草稿时为当前发布版本。单次结果不超过 maxReadBytes。

const maxReadBytes = 16 << 10

// OutlineInput 是 dsl.outline 的输入。
type OutlineInput struct {
	Kind   string `json:"kind"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

// OutlineResult 是 dsl.outline 的输出。
type OutlineResult struct {
	Source      string            `json:"source"` // draft | published
	ContentHash string            `json:"contentHash"`
	Total       int               `json:"total"`
	Items       []dsl.OutlineItem `json:"items"`
	NextOffset  int               `json:"nextOffset,omitempty"` // 还有下一页时为下一页的 offset
}

// ReadInput 是 dsl.read 的输入。
type ReadInput struct {
	Resource string `json:"resource"`
	Path     string `json:"path"`
	Deps     bool   `json:"deps"`
	FromLine int    `json:"fromLine"` // 资源文本过长时从第几行（资源内，1 起）继续读
}

// ReadResult 是 dsl.read 的输出。
type ReadResult struct {
	Kind      dsl.Kind        `json:"kind"`
	Name      string          `json:"name"`
	ID        string          `json:"id,omitempty"`
	Hash      string          `json:"hash"`
	Path      string          `json:"path,omitempty"`
	Text      string          `json:"text"`
	StartLine int             `json:"startLine"` // 在整份 DSL 中的行号
	EndLine   int             `json:"endLine"`
	NextLine  int             `json:"nextLine,omitempty"` // 被截断时，下一次 fromLine 的值（资源内行号）
	Deps      []dsl.Signature `json:"deps,omitempty"`
}

// SearchInput 是 dsl.search 的输入。
type SearchInput struct {
	Query  string `json:"query"`
	Kind   string `json:"kind"`
	Regexp bool   `json:"regexp"`
	Keys   bool   `json:"keys"`
	Limit  int    `json:"limit"`
}

// RefsResult 是 dsl.refs 的输出。
type RefsResult struct {
	Target string        `json:"target"`
	Sites  []dsl.RefSite `json:"sites"`
	// Mentions 是检查器不当作引用、但文本中以完整标识符出现目标名字的位置（说明、提示词、脚本注释等），供人判断。
	Mentions []dsl.SearchHit `json:"mentions"`
}

// RenameOp 是重构操作：把资源或对象字段改名，并改写全部引用处（ADR-511）。
type RenameOp struct {
	Target string `json:"target"` // "<Kind>/<name>"、稳定 ID；对象字段写 "#<字段>"
	To     string `json:"to"`
}

// current 读取基线（草稿，无草稿时为发布版本）并解析。
func (s *Service) current(ctx context.Context, tx pgx.Tx, n store.AppNames) (string, string, []*dsl.Document, error) {
	base, err := baseline(ctx, tx, n)
	if err != nil {
		return "", "", nil, err
	}
	if base == nil {
		return "", "", nil, contract.Errorf(contract.CodeNotFound, "应用还没有草稿或发布版本")
	}
	which := "published"
	if base.Status == "draft" {
		which = "draft"
	}
	docs, ds := dsl.Parse([]byte(sourceOf(base)))
	if ds.HasErrors() {
		return "", "", nil, diagError("DSL 语法错误", ds)
	}
	return which, base.ContentHash, docs, nil
}

func (s *Service) readOnly(ctx context.Context, key string, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	return s.rw(ctx, key, uuid.Nil, fn)
}

// Outline 返回资源大纲（dsl.outline）。
func (s *Service) Outline(ctx context.Context, key string, in OutlineInput) (*OutlineResult, error) {
	var out *OutlineResult
	err := s.readOnly(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		which, hash, docs, err := s.current(ctx, tx, n)
		if err != nil {
			return err
		}
		all := dsl.Outline(docs)
		if in.Kind != "" {
			all = filterOutline(all, dsl.Kind(in.Kind))
		}
		out = &OutlineResult{Source: which, ContentHash: hash, Total: len(all), Items: []dsl.OutlineItem{}}
		limit := in.Limit
		if limit <= 0 || limit > 1000 {
			limit = 1000
		}
		size := 0
		for i := max(in.Offset, 0); i < len(all) && len(out.Items) < limit; i++ {
			it := all[i]
			size += len(it.Kind) + len(it.Name) + len(it.ID) + len(it.Title) + len(it.Hash) + len(it.Summary) + 80
			if size > maxReadBytes && len(out.Items) > 0 {
				break
			}
			out.Items = append(out.Items, it)
		}
		if next := max(in.Offset, 0) + len(out.Items); next < len(all) {
			out.NextOffset = next
		}
		return nil
	})
	return out, err
}

func filterOutline(items []dsl.OutlineItem, k dsl.Kind) []dsl.OutlineItem {
	out := items[:0:0]
	for _, it := range items {
		if it.Kind == k {
			out = append(out, it)
		}
	}
	return out
}

// Read 读取一个资源或其中一个路径（dsl.read），可附带依赖资源的签名。
func (s *Service) Read(ctx context.Context, key string, in ReadInput) (*ReadResult, error) {
	var out *ReadResult
	err := s.readOnly(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, _, docs, err := s.current(ctx, tx, n)
		if err != nil {
			return err
		}
		d := dsl.FindDocument(docs, in.Resource)
		if d == nil {
			return contract.Errorf(contract.CodeNotFound, "资源 %s 不存在", in.Resource)
		}
		text, from, to, err := dsl.ReadPath(d, in.Path)
		if err != nil {
			return contract.Errorf(contract.CodeInvalidInput, "%s", err.Error())
		}
		out = &ReadResult{Kind: d.Kind(), Name: d.Name(), ID: d.ID(), Hash: dsl.ResourceHash(d), Path: in.Path, Text: text, StartLine: from, EndLine: to}
		if in.Path == "" && (in.FromLine > 1 || len(text) > maxReadBytes) {
			lines := strings.SplitAfter(text, "\n")
			start := min(max(in.FromLine, 1), len(lines)) - 1
			var b strings.Builder
			i := start
			for ; i < len(lines) && (b.Len()+len(lines[i]) <= maxReadBytes || b.Len() == 0); i++ {
				b.WriteString(lines[i])
			}
			out.Text = b.String()
			out.StartLine, out.EndLine = d.StartLine+start, d.StartLine+i-1
			if i < len(lines) && strings.TrimSpace(strings.Join(lines[i:], "")) != "" {
				out.NextLine = i + 1
			}
		}
		if in.Deps {
			r := dsl.ValidateDocuments(docs, nil, dsl.Options{AppKey: key, Features: s.options(key).Features})
			if r.App != nil {
				out.Deps = dsl.DependencySignatures(r.App, d)
			}
		}
		return nil
	})
	return out, err
}

// Search 在资源的字符串值（与可选的键名）中查找（dsl.search）。
func (s *Service) Search(ctx context.Context, key string, in SearchInput) ([]dsl.SearchHit, error) {
	if in.Query == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "query 不能为空")
	}
	var out []dsl.SearchHit
	err := s.readOnly(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, _, docs, err := s.current(ctx, tx, n)
		if err != nil {
			return err
		}
		limit := in.Limit
		if limit <= 0 || limit > 200 {
			limit = 100
		}
		out = dsl.Search(docs, in.Query, dsl.SearchOptions{Kind: dsl.Kind(in.Kind), Regexp: in.Regexp, Keys: in.Keys, Limit: limit})
		if out == nil && in.Regexp {
			return contract.Errorf(contract.CodeInvalidInput, "正则 %q 不合法或没有命中", in.Query)
		}
		return nil
	})
	if out == nil {
		out = []dsl.SearchHit{}
	}
	return out, err
}

// References 返回引用目标的全部位置（dsl.refs）：由检查器判定，见 dsl.FindReferences。
func (s *Service) References(ctx context.Context, key, target string) (*RefsResult, error) {
	var out *RefsResult
	err := s.readOnly(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, _, docs, err := s.current(ctx, tx, n)
		if err != nil {
			return err
		}
		check, err := s.checker(ctx, tx, n, key)
		if err != nil {
			return err
		}
		src := []byte(joinDocs(docs))
		sites, err := dsl.FindReferences(src, target, check)
		if err != nil {
			return contract.Errorf(contract.CodeInvalidInput, "%s", err.Error())
		}
		if sites == nil {
			sites = []dsl.RefSite{}
		}
		out = &RefsResult{Target: target, Sites: sites, Mentions: mentions(docs, target, sites)}
		return nil
	})
	return out, err
}

func joinDocs(docs []*dsl.Document) string {
	parts := make([]string, len(docs))
	for i, d := range docs {
		parts[i] = withNewline(d.Source)
	}
	return strings.Join(parts, "---\n")
}

// mentions 返回以完整标识符出现目标名字、又不是引用处（也不在引用处之内）的位置，最多 50 处。
func mentions(docs []*dsl.Document, target string, sites []dsl.RefSite) []dsl.SearchHit {
	ref, field, _ := strings.Cut(target, "#")
	name := field
	if name == "" {
		d := dsl.FindDocument(docs, ref)
		if d == nil {
			return []dsl.SearchHit{}
		}
		name = d.Name()
	}
	hits := dsl.Search(docs, `(^|[^A-Za-z0-9_])`+regexpQuote(name)+`($|[^A-Za-z0-9_])`, dsl.SearchOptions{Regexp: true, Limit: 200})
	out := []dsl.SearchHit{}
	for _, h := range hits {
		covered := false
		for _, s := range sites {
			if s.Kind == h.Kind && s.Name == h.Name && (h.Path == s.Path || strings.HasPrefix(h.Path, s.Path+"/")) {
				covered = true
				break
			}
		}
		if !covered && h.Path != "/metadata/name" && len(out) < 50 {
			out = append(out, h)
		}
	}
	return out
}

func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// checker 返回与保存草稿相同选项的校验函数（同一事务内读取的状态）。
func (s *Service) checker(ctx context.Context, tx pgx.Tx, n store.AppNames, key string) (dsl.CheckFunc, error) {
	opts, err := s.validateOptions(ctx, tx, n, key)
	if err != nil {
		return nil, err
	}
	return func(src []byte) dsl.Diagnostics {
		docs, ds := dsl.Parse(src)
		return dsl.ValidateDocuments(docs, ds, opts).Diagnostics
	}, nil
}

// applyRenames 在候选文本上依次执行重构操作。
func (s *Service) applyRenames(ctx context.Context, tx pgx.Tx, n store.AppNames, key, src string, ops []RenameOp) (string, error) {
	if len(ops) == 0 {
		return src, nil
	}
	if len(ops) > 20 {
		return "", contract.Errorf(contract.CodeInvalidInput, "一次最多 20 个改名")
	}
	check, err := s.checker(ctx, tx, n, key)
	if err != nil {
		return "", err
	}
	for _, op := range ops {
		out, _, err := dsl.Rename([]byte(src), op.Target, op.To, check)
		if err != nil {
			return "", contract.Errorf(contract.CodeInvalidInput, "改名 %s → %s：%s", op.Target, op.To, err.Error())
		}
		src = string(out)
	}
	return src, nil
}
