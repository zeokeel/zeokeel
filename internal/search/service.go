package search

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 限制（第 13.2 节）。
const (
	MaxContentBytes = 1 << 20 // search_doc.content ≤ 1 MB
	DefaultLimit    = 20
	MaxLimit        = 50
	MaxQueryRunes   = 200
	candidateFactor = 5 // 候选取 limit × 5 条记录（第 13.2.3 节第 2 步）
)

// Scope 是一个对象中当前用户可检索的字段（第 13.2.3 节第 1 步）。
type Scope struct {
	Object   string   // 对象名
	ObjectID string   // 对象稳定 ID
	Fields   []string // 字段稳定 ID：search.fields ∩ 在所有授予 read 的条目中均未被 deny 的字段（含附件字段）
}

// FieldText 是一个参与检索的文本字段的当前值。
type FieldText struct {
	FieldID string
	Text    string
}

// Document 是建索引时读取的记录当前值（系统上下文，不按用户过滤）。
type Document struct {
	ObjectID   string
	RecordID   uuid.UUID
	Title      string // titleField 的值
	OwnerID    *uuid.UUID
	RowVersion int64
	Deleted    bool        // 已软删除：只删除索引
	Fields     []FieldText // search.fields 中的文本字段（空值不建行）
	FileFields []string    // search.fields 中的 file / multifile 字段稳定 ID
}

// Visibility 由 data 实现、cmd/zeokeel 注入（第 3.3 节注入边 search → data）。
type Visibility interface {
	// Searchable 返回可检索范围：objects 为空时取全部声明了 search.fields 的对象；用户对某对象没有任何授予 read 的条目时
	// 该对象不出现在结果中（第 13.2.3 节第 1 步、第 8.8 节读规则第 4 条）。
	Searchable(ctx context.Context, app string, p *contract.Principal, objects []string) ([]Scope, error)
	// Visible 用对象的查询编译器（id IN (…) + 行级谓词，含共享）过滤 ids，返回可见记录及其 titleField 值
	// （该字段对当前用户不可读时为空串）（第 13.2.3 节第 3、4 步）。
	Visible(ctx context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error)
	// Document 以系统上下文读取记录当前值用于建索引；记录已物理删除时返回 nil。
	Document(ctx context.Context, app, objectID string, id uuid.UUID) (*Document, error)
}

// Deps 是 Service 的依赖。
type Deps struct {
	DB         store.Beginner
	Segmenter  *Segmenter
	Visibility Visibility
	Now        func() time.Time
}

// Service 维护 search_doc 并执行检索（第 13.2 节）。
type Service struct {
	d Deps
}

// New 创建 Service。
func New(d Deps) (*Service, error) {
	if d.DB == nil || d.Segmenter == nil || d.Visibility == nil {
		return nil, errors.New("search: DB、Segmenter、Visibility 必填")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}, nil
}

func (s *Service) tx(ctx context.Context, app string, user uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, sys string) error) error {
	return store.AppTx(ctx, s.d.DB, app, user, fn)
}

// truncate 在字符边界截断到 n 字节。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Reindex 是 search.index 任务的处理器（第 13.2.2 节）：重新读取记录当前值，在一个事务中删除该记录的全部
// search_doc 行再重建；记录已软删除或不存在时只删除。file_link 变化与文本提取完成时同样调用。
func (s *Service) Reindex(ctx context.Context, app, objectID string, recordID uuid.UUID) error {
	doc, err := s.d.Visibility.Document(ctx, app, objectID, recordID)
	if err != nil {
		return fmt.Errorf("读取记录: %w", err)
	}
	now := s.d.Now()
	return s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		if _, err := tx.Exec(ctx, `DELETE FROM `+sys+`.search_doc WHERE object_id = $1 AND record_id = $2`, objectID, recordID); err != nil {
			return fmt.Errorf("删除索引: %w", err)
		}
		if doc == nil || doc.Deleted {
			return nil
		}
		type row struct{ source, fieldID, content string }
		var rows []row
		for _, f := range doc.Fields {
			if strings.TrimSpace(f.Text) == "" {
				continue
			}
			rows = append(rows, row{"field:" + f.FieldID, f.FieldID, f.Text})
		}
		if len(doc.FileFields) > 0 {
			rs, err := tx.Query(ctx, `SELECT DISTINCT ON (f.id) f.id, l.field_id, f.extracted_text
				FROM `+sys+`.file_link l JOIN `+sys+`.files f ON f.id = l.file_id
				WHERE l.object_id = $1 AND l.record_id = $2 AND l.field_id = ANY($3)
				  AND f.status = 'ready' AND f.text_status = 'done' AND coalesce(f.extracted_text, '') <> ''
				ORDER BY f.id, l.field_id`, objectID, recordID, doc.FileFields)
			if err != nil {
				return fmt.Errorf("读取附件文本: %w", err)
			}
			for rs.Next() {
				var id uuid.UUID
				var r row
				if err := rs.Scan(&id, &r.fieldID, &r.content); err != nil {
					rs.Close()
					return fmt.Errorf("读取附件文本: %w", err)
				}
				r.source = "file:" + id.String()
				rows = append(rows, r)
			}
			rs.Close()
			if err := rs.Err(); err != nil {
				return fmt.Errorf("读取附件文本: %w", err)
			}
		}
		for _, r := range rows {
			content := truncate(r.content, MaxContentBytes)
			_, err := tx.Exec(ctx, `INSERT INTO `+sys+`.search_doc
				(object_id, record_id, source, field_id, title, content, tokens, owner_id, row_version, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, to_tsvector('simple', $7), $8, $9, $10)`,
				objectID, recordID, r.source, r.fieldID, doc.Title, content, Join(s.d.Segmenter.IndexTokens(content)), doc.OwnerID, doc.RowVersion, now)
			if err != nil {
				return fmt.Errorf("写入索引: %w", err)
			}
		}
		return nil
	})
}

// RetokenizeAll 按内容重新计算应用全部 search_doc 的 tokens（每批一个事务），返回处理的行数。
// 用于第 2.1.1 节 / 第 13.2.2 节的 PG 19 升级回填（ICU / builtin provider 且经 pg_upgrade 时必须执行；
// tokens 是存储的 tsvector，单独 REINDEX 不够）与企业自定义词典变更后的重建。
func (s *Service) RetokenizeAll(ctx context.Context, app string, batch int) (int, error) {
	if batch <= 0 {
		batch = 500
	}
	type key struct {
		obj string
		rec uuid.UUID
		src string
	}
	var last *key
	total := 0
	for {
		var n int
		err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
			q := `SELECT object_id, record_id, source, content FROM ` + sys + `.search_doc `
			args := []any{batch}
			if last != nil {
				q += `WHERE (object_id, record_id, source) > ($2, $3, $4) `
				args = append(args, last.obj, last.rec, last.src)
			}
			rows, err := tx.Query(ctx, q+`ORDER BY object_id, record_id, source LIMIT $1 FOR UPDATE`, args...)
			if err != nil {
				return fmt.Errorf("读取索引: %w", err)
			}
			type item struct {
				k       key
				content string
			}
			items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
				var it item
				return it, r.Scan(&it.k.obj, &it.k.rec, &it.k.src, &it.content)
			})
			if err != nil {
				return fmt.Errorf("读取索引: %w", err)
			}
			for _, it := range items {
				_, err := tx.Exec(ctx, `UPDATE `+sys+`.search_doc SET tokens = to_tsvector('simple', $4)
					WHERE object_id = $1 AND record_id = $2 AND source = $3`, it.k.obj, it.k.rec, it.k.src, Join(s.d.Segmenter.IndexTokens(it.content)))
				if err != nil {
					return fmt.Errorf("重算索引: %w", err)
				}
			}
			n = len(items)
			if n > 0 {
				k := items[n-1].k
				last = &k
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		total += n
		if n < batch {
			return total, nil
		}
	}
}

// Query 是 <app>.search 的输入（第 13.2.3 节）。
type Query struct {
	Query   string   `json:"query"`
	Objects []string `json:"objects,omitempty"`
	Limit   int      `json:"limit,omitempty"`
}

// Hit 是一条检索结果。
type Hit struct {
	Object  string    `json:"object"`
	ID      uuid.UUID `json:"id"`
	Title   string    `json:"title"`
	Snippet string    `json:"snippet"`
	Score   float64   `json:"score"`
}

// fileLinked 是 file: 来源仍关联在该记录上的条件（第 13.2.3 节第 3 步）。
const fileLinked = `(CASE WHEN d.source LIKE 'file:%%' THEN EXISTS (SELECT 1 FROM %s.file_link l
	WHERE l.file_id::text = substr(d.source, 6) AND l.object_id = d.object_id AND l.record_id = d.record_id AND l.field_id = d.field_id)
	ELSE true END)`

// Search 实现 <app>.search（第 13.2.3 节）：字段级范围 → 候选（ts_rank 取 limit × 5）→ 查询编译器行级过滤 → 摘要。
// 关键词经应用层分词后作为绑定参数传给 plainto_tsquery('simple', $1)，从不拼接进 to_tsquery。
func (s *Service) Search(ctx context.Context, app string, p *contract.Principal, in Query) ([]Hit, error) {
	pr, err := s.Prepare(ctx, app, p, in)
	if err != nil {
		return nil, err
	}
	if len(pr.Tokens) == 0 || len(pr.Allowed) == 0 {
		return []Hit{}, nil
	}
	cands, err := s.TextCandidates(ctx, app, p, pr, pr.Limit*candidateFactor)
	if err != nil {
		return nil, err
	}
	hits, err := s.FilterVisible(ctx, app, p, pr, cands, pr.Limit)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 {
		return hits, nil
	}
	if err := s.Snippets(ctx, app, p, pr, hits); err != nil {
		return nil, err
	}
	return hits, nil
}

// snippets 从每条结果得分最高的匹配行（只在允许的字段范围内）的 content 生成摘要。
func (s *Service) snippets(ctx context.Context, app string, p *contract.Principal, tsq string, tokens, allowed []string, byID map[string]Scope, hits []Hit) error {
	objName := map[string]string{}
	for id, sc := range byID {
		objName[sc.Object] = id
	}
	objs := make([]string, len(hits))
	ids := make([]uuid.UUID, len(hits))
	for i, h := range hits {
		objs[i], ids[i] = objName[h.Object], h.ID
	}
	content := map[string]string{}
	err := s.tx(ctx, app, p.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (d.object_id, d.record_id) d.object_id, d.record_id, d.content
			FROM `+sys+`.search_doc d, plainto_tsquery('simple', $1) AS q, unnest($3::text[], $4::uuid[]) AS k(o, r)
			WHERE d.object_id = k.o AND d.record_id = k.r AND d.tokens @@ q
			  AND d.object_id || '/' || d.field_id = ANY($2::text[])
			  AND `+fmt.Sprintf(fileLinked, sys)+`
			ORDER BY d.object_id, d.record_id, ts_rank(d.tokens, q) DESC, d.source`, tsq, allowed, objs, ids)
		if err != nil {
			return fmt.Errorf("读取摘要: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var o, c string
			var id uuid.UUID
			if err := rows.Scan(&o, &id, &c); err != nil {
				return fmt.Errorf("读取摘要: %w", err)
			}
			content[o+"/"+id.String()] = c
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for i := range hits {
		hits[i].Snippet = Snippet(content[objName[hits[i].Object]+"/"+hits[i].ID.String()], tokens)
	}
	return nil
}

// HasDocs 报告对象是否已有任何索引行（检索索引缺口检查：有记录却没有索引的对象需要重建，ADR-103）。
func (s *Service) HasDocs(ctx context.Context, app, objectID string) (bool, error) {
	var ok bool
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+sys+`.search_doc WHERE object_id = $1)`, objectID).Scan(&ok)
	})
	if err != nil {
		return false, fmt.Errorf("检查检索索引: %w", err)
	}
	return ok, nil
}
