package search

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 检索步骤（第 13.2.3 节第 1–4 步）。Search 依次调用它们；混合检索（semantic 子包，第 13.3 节）复用同样的
// 字段范围、行级过滤与摘要，只替换第 2 步的候选来源。

// CandidateFactor 是第 2 步候选数相对 limit 的倍数。
const CandidateFactor = candidateFactor

// Prepared 是校验后的查询与当前用户的可检索范围（第 1 步）。
type Prepared struct {
	Text    string           // 去掉首尾空白的原始关键词
	Limit   int              // 1–MaxLimit
	Tokens  []string         // 查询分词结果（可能为空）
	TSQuery string           // 词列表用空格拼接，作为 plainto_tsquery('simple', $1) 的绑定参数
	Allowed []string         // 允许的 "对象 ID/字段 ID"；为空时不检索
	Scopes  map[string]Scope // 对象稳定 ID → 范围
}

// Candidate 是第 2 步的一个候选记录。
type Candidate struct {
	ObjectID string
	RecordID uuid.UUID
	Score    float64
}

// Prepare 校验输入并确定可检索的字段（第 1 步）。
func (s *Service) Prepare(ctx context.Context, app string, p *contract.Principal, in Query) (*Prepared, error) {
	q := strings.TrimSpace(in.Query)
	switch {
	case q == "":
		return nil, contract.Errorf(contract.CodeInvalidInput, "query 不能为空")
	case utf8.RuneCountInString(q) > MaxQueryRunes:
		return nil, contract.Errorf(contract.CodeInvalidInput, "query 不能超过 %d 个字符", MaxQueryRunes)
	case in.Limit < 0 || in.Limit > MaxLimit:
		return nil, contract.Errorf(contract.CodeInvalidInput, "limit 取值 1–%d", MaxLimit)
	}
	pr := &Prepared{Text: q, Limit: in.Limit, Scopes: map[string]Scope{}}
	if pr.Limit == 0 {
		pr.Limit = DefaultLimit
	}
	pr.Tokens = s.d.Segmenter.QueryTokens(q)
	pr.TSQuery = Join(pr.Tokens)
	scopes, err := s.d.Visibility.Searchable(ctx, app, p, in.Objects)
	if err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		pr.Scopes[sc.ObjectID] = sc
		for _, f := range sc.Fields {
			pr.Allowed = append(pr.Allowed, sc.ObjectID+"/"+f)
		}
	}
	return pr, nil
}

// FileLinkedSQL 返回 "file: 来源仍关联在该记录上" 的条件（第 13.2.3 节第 3 步）；search_doc 的别名须为 d。
func FileLinkedSQL(sys string) string { return fmt.Sprintf(fileLinked, sys) }

// TextCandidates 是全文检索的第 2 步：在允许的字段范围内按 ts_rank 取前 n 条记录（不做行级过滤）。
func (s *Service) TextCandidates(ctx context.Context, app string, p *contract.Principal, pr *Prepared, n int) ([]Candidate, error) {
	if len(pr.Tokens) == 0 || len(pr.Allowed) == 0 {
		return nil, nil
	}
	var cands []Candidate
	err := s.tx(ctx, app, p.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		rows, err := tx.Query(ctx, `SELECT d.object_id, d.record_id, max(ts_rank(d.tokens, q)) AS score
			FROM `+sys+`.search_doc d, plainto_tsquery('simple', $1) AS q
			WHERE d.tokens @@ q
			  AND d.object_id || '/' || d.field_id = ANY($2::text[])
			  AND `+FileLinkedSQL(sys)+`
			GROUP BY d.object_id, d.record_id
			ORDER BY score DESC, d.record_id
			LIMIT $3`, pr.TSQuery, pr.Allowed, n)
		if err != nil {
			return fmt.Errorf("全文检索: %w", err)
		}
		cands, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Candidate, error) {
			var c Candidate
			var score float32
			err := r.Scan(&c.ObjectID, &c.RecordID, &score)
			c.Score = float64(score)
			return c, err
		})
		return err
	})
	return cands, err
}

// FilterVisible 是第 3 步：按对象分组，用查询编译器确认可见性，按 cands 的顺序返回前 limit 条
// （Score 沿用候选分数，Title 取查询编译器投影的 titleField，Snippet 为空）。
func (s *Service) FilterVisible(ctx context.Context, app string, p *contract.Principal, pr *Prepared, cands []Candidate, limit int) ([]Hit, error) {
	groups := map[string][]uuid.UUID{}
	var order []string
	for _, c := range cands {
		if _, ok := groups[c.ObjectID]; !ok {
			order = append(order, c.ObjectID)
		}
		groups[c.ObjectID] = append(groups[c.ObjectID], c.RecordID)
	}
	titles := map[string]map[uuid.UUID]string{}
	for _, obj := range order {
		sc, ok := pr.Scopes[obj]
		if !ok {
			continue
		}
		vis, err := s.d.Visibility.Visible(ctx, app, p, sc.Object, groups[obj])
		if err != nil {
			return nil, err
		}
		titles[obj] = vis
	}
	hits := []Hit{}
	for _, c := range cands {
		title, ok := titles[c.ObjectID][c.RecordID]
		if !ok {
			continue
		}
		hits = append(hits, Hit{Object: pr.Scopes[c.ObjectID].Object, ID: c.RecordID, Title: title, Score: c.Score})
		if len(hits) == limit {
			break
		}
	}
	return hits, nil
}

// Snippets 是第 4 步：从每条结果得分最高的匹配行（只在允许的字段范围内）的 content 生成摘要。
func (s *Service) Snippets(ctx context.Context, app string, p *contract.Principal, pr *Prepared, hits []Hit) error {
	return s.snippets(ctx, app, p, pr.TSQuery, pr.Tokens, pr.Allowed, pr.Scopes, hits)
}
