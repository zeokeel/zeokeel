package semantic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Deps 是 Service 的依赖。
type Deps struct {
	DB       store.Beginner  // runtime 连接池（以 zeokeel_app_<key>_rw 访问）
	Search   *search.Service // 全文检索：字段范围、候选、行级过滤与摘要（第 13.2.3 节）
	Embedder Embedder        // 为空时功能关闭
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service 维护向量表并执行混合检索（第 13.3 节）。
type Service struct {
	d Deps
}

// New 创建 Service。
func New(d Deps) (*Service, error) {
	if d.DB == nil || d.Search == nil {
		return nil, errors.New("semantic: DB、Search 必填")
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}, nil
}

// Status 是应用的语义检索状态。
type Status struct {
	Extension *Extension // pgvector 扩展；未安装时为 nil
	Table     bool       // app_<key>_sys.search_vec 已建
	Enabled   bool       // 扩展可用、向量表已建且配置了嵌入接口
}

type txCtx struct {
	tx  pgx.Tx
	sys string // 已转义的 app_<key>_sys
	ext *Extension
}

func (s *Service) tx(ctx context.Context, app string, user uuid.UUID, fn func(ctx context.Context, c txCtx) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return contract.Wrap(contract.CodeNotFound, err, "应用不存在")
	}
	sess := store.SystemSession("")
	if user != uuid.Nil {
		sess = store.Session{UserID: user.String()}
	}
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: n.RWRole, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, txCtx{tx: tx, sys: ident(n.SysSchema)})
	})
}

// status 在事务中检查扩展与向量表。
func (s *Service) status(ctx context.Context, c *txCtx) (Status, error) {
	var st Status
	ext, err := Detect(ctx, c.tx)
	if err != nil {
		return st, err
	}
	st.Extension = ext
	if ext != nil && ext.Usable {
		if err := c.tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, c.sys+".search_vec").Scan(&st.Table); err != nil {
			return st, fmt.Errorf("检查向量表: %w", err)
		}
	}
	st.Enabled = st.Table && s.d.Embedder != nil
	c.ext = ext
	return st, nil
}

// Status 返回应用 app 的语义检索状态。
func (s *Service) Status(ctx context.Context, app string) (Status, error) {
	var st Status
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, c txCtx) error {
		var err error
		st, err = s.status(ctx, &c)
		return err
	})
	return st, err
}

// contentHash 是 search_doc.content 的 SHA-256（十六进制），与 search_vec.content_hash 比较判断向量是否过期。
const contentHash = `encode(sha256(convert_to(d.content, 'UTF8')), 'hex')`

type pending struct {
	obj    string
	rec    uuid.UUID
	source string
	text   string
	hash   string
}

// Sync 使记录的向量与其 search_doc 行一致：删除已不存在的行的向量，为新增或内容 / 模型变化的行生成向量。
// 在 search.index 任务中紧随 search.Service.Reindex 调用（第 13.2.2 节）。功能关闭时为空操作。
func (s *Service) Sync(ctx context.Context, app, objectID string, recordID uuid.UUID) error {
	_, err := s.sync(ctx, app, &recordKey{objectID, recordID}, 0)
	return err
}

// Backfill 为应用全部缺少向量或向量过期的 search_doc 行生成向量（每批 batch 行，嵌入请求在事务外），
// 并清理孤立的向量；用于开启语义检索、更换模型后的回填。返回生成的向量数。功能关闭时返回 0。
func (s *Service) Backfill(ctx context.Context, app string, batch int) (int, error) {
	if batch <= 0 {
		batch = 200
	}
	total := 0
	for {
		n, err := s.sync(ctx, app, nil, batch)
		total += n
		if err != nil || n < batch {
			return total, err
		}
	}
}

type recordKey struct {
	obj string
	rec uuid.UUID
}

// sync 处理一条记录（rk 非空）或全应用的一批（limit 行）。返回写入的向量数。
func (s *Service) sync(ctx context.Context, app string, rk *recordKey, limit int) (int, error) {
	if s.d.Embedder == nil {
		return 0, nil
	}
	model := s.d.Embedder.Model()
	var todo []pending
	enabled := false
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, c txCtx) error {
		st, err := s.status(ctx, &c)
		if err != nil || !st.Enabled {
			return err
		}
		enabled = true
		filter, args := "true", []any{model}
		if rk != nil {
			filter, args = "d.object_id = $2 AND d.record_id = $3", append(args, rk.obj, rk.rec)
		}
		// 孤立向量：对应的 search_doc 行已删除。
		vf := "true"
		if rk != nil {
			vf = "v.object_id = $1 AND v.record_id = $2"
		}
		del := `DELETE FROM ` + c.sys + `.search_vec v WHERE ` + vf + ` AND NOT EXISTS (SELECT 1 FROM ` + c.sys + `.search_doc d
			WHERE d.object_id = v.object_id AND d.record_id = v.record_id AND d.source = v.source)`
		if _, err := c.tx.Exec(ctx, del, args[1:]...); err != nil {
			return fmt.Errorf("清理向量: %w", err)
		}
		q := `SELECT d.object_id, d.record_id, d.source, d.content, ` + contentHash + `
			FROM ` + c.sys + `.search_doc d LEFT JOIN ` + c.sys + `.search_vec v
			  ON v.object_id = d.object_id AND v.record_id = d.record_id AND v.source = d.source
			WHERE ` + filter + ` AND (v.object_id IS NULL OR v.model <> $1 OR v.content_hash <> ` + contentHash + `)
			ORDER BY d.object_id, d.record_id, d.source`
		if rk == nil {
			q += fmt.Sprintf(" LIMIT %d", limit)
		}
		rows, err := c.tx.Query(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("读取待生成向量的行: %w", err)
		}
		todo, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (pending, error) {
			var p pending
			return p, r.Scan(&p.obj, &p.rec, &p.source, &p.text, &p.hash)
		})
		return err
	})
	if err != nil || !enabled || len(todo) == 0 {
		return 0, err
	}
	texts := make([]string, len(todo))
	for i, p := range todo {
		texts[i] = p.text
	}
	vecs, err := s.d.Embedder.Embed(ctx, texts)
	if err != nil {
		return 0, fmt.Errorf("生成向量: %w", err)
	}
	now := s.d.Now()
	err = s.tx(ctx, app, uuid.Nil, func(ctx context.Context, c txCtx) error {
		if _, err := s.status(ctx, &c); err != nil {
			return err
		}
		x := ident(c.ext.Schema)
		for i, p := range todo {
			// 只在 search_doc 内容仍与生成向量时一致时写入（嵌入期间记录可能已被重建）。
			_, err := c.tx.Exec(ctx, `INSERT INTO `+c.sys+`.search_vec (object_id, record_id, source, model, content_hash, embedding, updated_at)
				SELECT d.object_id, d.record_id, d.source, $4, $5, $6::`+x+`.vector, $7 FROM `+c.sys+`.search_doc d
				WHERE d.object_id = $1 AND d.record_id = $2 AND d.source = $3 AND `+contentHash+` = $5
				ON CONFLICT (object_id, record_id, source) DO UPDATE
				SET model = EXCLUDED.model, content_hash = EXCLUDED.content_hash, embedding = EXCLUDED.embedding, updated_at = EXCLUDED.updated_at`,
				p.obj, p.rec, p.source, model, p.hash, FormatVector(vecs[i]), now)
			if err != nil {
				return fmt.Errorf("写入向量: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(todo), nil
}

// Search 实现语义检索开启时的 <app>.search（第 13.3 节）：全文候选与向量候选（各 limit × 5）用 RRF 合并，
// 再经第 13.2.3 节第 3 步的行级过滤；两路候选都只在第 1 步允许的字段范围内产生。
// 功能关闭、未配置嵌入接口或嵌入接口出错时退回全文检索。
func (s *Service) Search(ctx context.Context, app string, p *contract.Principal, in search.Query) ([]search.Hit, error) {
	pr, err := s.d.Search.Prepare(ctx, app, p, in)
	if err != nil {
		return nil, err
	}
	if len(pr.Allowed) == 0 {
		return []search.Hit{}, nil
	}
	if s.d.Embedder == nil {
		return s.d.Search.Search(ctx, app, p, in)
	}
	st, err := s.Status(ctx, app)
	if err != nil {
		return nil, err
	}
	if !st.Enabled {
		return s.d.Search.Search(ctx, app, p, in)
	}
	qv, err := s.d.Embedder.Embed(ctx, []string{pr.Text})
	if err != nil {
		s.d.Logger.WarnContext(ctx, "语义检索：生成查询向量失败，退回全文检索", "app", app, "error", err)
		return s.d.Search.Search(ctx, app, p, in)
	}
	n := pr.Limit * search.CandidateFactor
	text, err := s.d.Search.TextCandidates(ctx, app, p, pr, n)
	if err != nil {
		return nil, err
	}
	vec, err := s.vectorCandidates(ctx, app, p, pr, qv[0], n)
	if err != nil {
		return nil, err
	}
	hits, err := s.d.Search.FilterVisible(ctx, app, p, pr, FuseRRF(RRFK, text, vec), pr.Limit)
	if err != nil || len(hits) == 0 {
		return hits, err
	}
	if err := s.snippets(ctx, app, p, pr, qv[0], text, hits); err != nil {
		return nil, err
	}
	return hits, nil
}

// vectorCandidates 按余弦距离取前 n 条记录（每条记录取其最近的行），只在允许的字段范围内。
func (s *Service) vectorCandidates(ctx context.Context, app string, p *contract.Principal, pr *search.Prepared, qv []float32, n int) ([]search.Candidate, error) {
	var out []search.Candidate
	err := s.tx(ctx, app, p.UserID, func(ctx context.Context, c txCtx) error {
		if _, err := s.status(ctx, &c); err != nil {
			return err
		}
		x := ident(c.ext.Schema)
		// 带过滤条件的 HNSW 扫描：迭代扫描保证过滤后仍有足够的行（pgvector ≥ 0.8）。
		if _, err := c.tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
			return fmt.Errorf("设置 hnsw.iterative_scan: %w", err)
		}
		rows, err := c.tx.Query(ctx, `SELECT object_id, record_id, min(dist) AS dist FROM (
			SELECT d.object_id, d.record_id, v.embedding OPERATOR(`+x+`.<=>) $1::`+x+`.vector AS dist
			  FROM `+c.sys+`.search_vec v JOIN `+c.sys+`.search_doc d
			    ON d.object_id = v.object_id AND d.record_id = v.record_id AND d.source = v.source
			 WHERE v.model = $4
			   AND d.object_id || '/' || d.field_id = ANY($2::text[])
			   AND `+search.FileLinkedSQL(c.sys)+`
			 ORDER BY dist
			 LIMIT $3 * 3) x
			GROUP BY object_id, record_id
			ORDER BY dist, record_id
			LIMIT $3`, FormatVector(qv), pr.Allowed, n, s.d.Embedder.Model())
		if err != nil {
			return fmt.Errorf("向量检索: %w", err)
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (search.Candidate, error) {
			var c search.Candidate
			var dist float64
			err := r.Scan(&c.ObjectID, &c.RecordID, &dist)
			c.Score = 1 - dist
			return c, err
		})
		return err
	})
	return out, err
}

// snippets：全文命中的记录按第 13.2.3 节第 4 步生成摘要；只由向量命中的记录取允许字段中距离最近的行的 content。
func (s *Service) snippets(ctx context.Context, app string, p *contract.Principal, pr *search.Prepared, qv []float32, text []search.Candidate, hits []search.Hit) error {
	matched := map[uuid.UUID]bool{}
	for _, c := range text {
		matched[c.RecordID] = true
	}
	var ftsHits []search.Hit
	var objs []string
	var ids []uuid.UUID
	objID := map[string]string{}
	for id, sc := range pr.Scopes {
		objID[sc.Object] = id
	}
	for _, h := range hits {
		if matched[h.ID] {
			ftsHits = append(ftsHits, h)
		} else {
			objs, ids = append(objs, objID[h.Object]), append(ids, h.ID)
		}
	}
	if len(ftsHits) > 0 {
		if err := s.d.Search.Snippets(ctx, app, p, pr, ftsHits); err != nil {
			return err
		}
	}
	snip := map[string]string{}
	for _, h := range ftsHits {
		snip[h.Object+"/"+h.ID.String()] = h.Snippet
	}
	if len(ids) > 0 {
		err := s.tx(ctx, app, p.UserID, func(ctx context.Context, c txCtx) error {
			if _, err := s.status(ctx, &c); err != nil {
				return err
			}
			x := ident(c.ext.Schema)
			rows, err := c.tx.Query(ctx, `SELECT DISTINCT ON (d.object_id, d.record_id) d.object_id, d.record_id, d.content
				FROM `+c.sys+`.search_vec v JOIN `+c.sys+`.search_doc d
				  ON d.object_id = v.object_id AND d.record_id = v.record_id AND d.source = v.source,
				  unnest($3::text[], $4::uuid[]) AS k(o, r)
				WHERE d.object_id = k.o AND d.record_id = k.r AND v.model = $5
				  AND d.object_id || '/' || d.field_id = ANY($2::text[])
				  AND `+search.FileLinkedSQL(c.sys)+`
				ORDER BY d.object_id, d.record_id, v.embedding OPERATOR(`+x+`.<=>) $1::`+x+`.vector, d.source`,
				FormatVector(qv), pr.Allowed, objs, ids, s.d.Embedder.Model())
			if err != nil {
				return fmt.Errorf("读取摘要: %w", err)
			}
			defer rows.Close()
			for rows.Next() {
				var o, content string
				var id uuid.UUID
				if err := rows.Scan(&o, &id, &content); err != nil {
					return fmt.Errorf("读取摘要: %w", err)
				}
				snip[pr.Scopes[o].Object+"/"+id.String()] = search.Snippet(content, pr.Tokens)
			}
			return rows.Err()
		})
		if err != nil {
			return err
		}
	}
	for i := range hits {
		hits[i].Snippet = snip[hits[i].Object+"/"+hits[i].ID.String()]
	}
	return nil
}

// Spec 返回语义检索开启时的 <app>.search：ID、输入输出 schema、授权与审计与全文检索相同（第 10.4.2 节），
// 处理器为混合检索（功能关闭时自动退回全文检索）。
func (s *Service) Spec(app string) contract.CapabilitySpec {
	spec := s.d.Search.Spec(app)
	spec.Description += "启用语义检索时同时按语义相近度匹配。"
	spec.Handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		var q search.Query
		if err := json.Unmarshal(c.Args, &q); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
		}
		hits, err := s.Search(ctx, app, c.Principal, q)
		if err != nil {
			return nil, err
		}
		return &contract.Result{Value: &search.Result{Results: hits}}, nil
	}
	return spec
}
