package data

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 跨对象取值（ADR-062，规格第 7.5 节第 10a 步）：以系统身份、不加锁、按目标对象批量读取 ref 目标记录，
// 结果缓存在一次写事务内；写入目标记录时失效。

// refCache 是 对象名 → 记录 ID → 记录（JSON 表示；nil 表示不存在或已删除）。
type refCache struct {
	m map[string]map[uuid.UUID]map[string]any
}

func (c *refCache) get(o *model.Object, id uuid.UUID) (map[string]any, bool) {
	if c == nil {
		return nil, false
	}
	r, ok := c.m[o.Name][id]
	return r, ok
}

func (c *refCache) put(o *model.Object, id uuid.UUID, r map[string]any) {
	if c.m == nil {
		c.m = map[string]map[uuid.UUID]map[string]any{}
	}
	if c.m[o.Name] == nil {
		c.m[o.Name] = map[uuid.UUID]map[string]any{}
	}
	c.m[o.Name][id] = r
}

// invalidate 使缓存中的记录失效（update、setColumns、过账写入目标记录时调用）。
func (c *refCache) invalidate(o *model.Object, id uuid.UUID) {
	if c == nil || o == nil {
		return
	}
	delete(c.m[o.Name], id)
}

// refSource 是一个需要预取的 ref：本对象中的字段与目标对象。
type refSource struct {
	field  string
	target *model.Object
}

// refSources 返回 o 的表达式（RefDeps，含 "parent"）与带值字段需要的 ref 来源（按字段名排序、去重）。
func refSources(app *model.App, o *model.Object) []refSource {
	seen := map[string]bool{}
	var out []refSource
	add := func(name string) {
		if name == model.LookupParent {
			if o.Parent == nil {
				return
			}
			name = o.Parent.FK
		}
		if seen[name] {
			return
		}
		f := o.Field(name)
		if f == nil || f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() {
			return
		}
		t := app.Object(f.Ref.Object)
		if t == nil || t.External != nil {
			return
		}
		seen[name] = true
		out = append(out, refSource{field: name, target: t})
	}
	for k := range o.RefDeps {
		add(k)
	}
	for _, f := range o.Fields {
		if f.Lookup != nil {
			add(f.Lookup.Ref)
		}
	}
	slices.SortFunc(out, func(a, b refSource) int {
		switch {
		case a.field < b.field:
			return -1
		case a.field > b.field:
			return 1
		}
		return 0
	})
	return out
}

// loadRefs 见 composite.go 文件头：为 recs 预取 ref 目标记录（每个目标对象一条查询）。
func (s *Service) loadRefs(ctx context.Context, w *wctx, o *model.Object, recs []map[string]any) error {
	srcs := refSources(w.app, o)
	if len(srcs) == 0 || len(recs) == 0 {
		return nil
	}
	want := map[*model.Object][]uuid.UUID{}
	var order []*model.Object
	for _, src := range srcs {
		for _, r := range recs {
			id, ok := refID(r[src.field])
			if !ok {
				continue
			}
			if _, hit := w.refCache.get(src.target, id); hit || slices.Contains(want[src.target], id) {
				continue
			}
			if want[src.target] == nil {
				order = append(order, src.target)
			}
			want[src.target] = append(want[src.target], id)
		}
	}
	for _, t := range order {
		if err := s.fetchRefs(ctx, w, t, want[t]); err != nil {
			return err
		}
	}
	return nil
}

// fetchRefs 以系统上下文一次读取目标对象 t 的记录 ids（未删除），写入缓存；不存在的 ID 记为 nil。
func (s *Service) fetchRefs(ctx context.Context, w *wctx, t *model.Object, ids []uuid.UUID) error {
	if w.refCache == nil {
		w.refCache = &refCache{}
	}
	if s.refFetchHook != nil {
		s.refFetchHook(t.Name, len(ids))
	}
	return s.systemContext(ctx, w, func() error {
		rows, err := w.tx.Query(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(w.app.Schema(), t.Name)+" t WHERE t.id = ANY($1) AND t.deleted_at IS NULL", ids)
		if err != nil {
			return fmt.Errorf("读取关联记录 %s: %w", t.Name, err)
		}
		defer rows.Close()
		got := map[uuid.UUID]map[string]any{}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return fmt.Errorf("读取关联记录 %s: %w", t.Name, err)
			}
			r, err := query.RecordJSON(t, raw)
			if err != nil {
				return err
			}
			if id, ok := refID(r["id"]); ok {
				got[id] = r
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("读取关联记录 %s: %w", t.Name, err)
		}
		for _, id := range ids {
			w.refCache.put(t, id, got[id])
		}
		return nil
	})
}

// refTarget 返回 ref 字段 field 在 rec 中指向的目标记录（必要时读取一次）；为空、不存在或已删除时返回 nil。
func (s *Service) refTarget(ctx context.Context, w *wctx, o *model.Object, field string, rec map[string]any) (map[string]any, error) {
	f := o.Field(field)
	if f == nil || f.Ref == nil || f.Ref.CrossApp() {
		return nil, nil
	}
	t := w.app.Object(f.Ref.Object)
	id, ok := refID(rec[field])
	if t == nil || !ok {
		return nil, nil
	}
	if r, hit := w.refCache.get(t, id); hit {
		return r, nil
	}
	if err := s.fetchRefs(ctx, w, t, []uuid.UUID{id}); err != nil {
		return nil, err
	}
	r, _ := w.refCache.get(t, id)
	return r, nil
}

// refsFor 返回 rec 的 ref 变量取值：ref 字段名 → 目标记录（只含缓存中存在的目标）。
func (s *Service) refsFor(w *wctx, o *model.Object, rec map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, src := range refSources(w.app, o) {
		id, ok := refID(rec[src.field])
		if !ok {
			continue
		}
		if r, _ := w.refCache.get(src.target, id); r != nil {
			out[src.field] = r
		}
	}
	return out
}

// loadChildren 读取父记录 id 在组成关系 rel 上的未删除明细（系统上下文，按 orderBy，最多 maxItems+1 行）。
func (s *Service) loadChildren(ctx context.Context, w *wctx, rel *model.Composition, id uuid.UUID) ([]map[string]any, error) {
	child := rel.Child
	if child == nil {
		return nil, fmt.Errorf("组成关系 %s 的明细对象未链接", rel.Name)
	}
	limit := rel.Max
	if limit <= 0 {
		limit = 1000
	}
	order := ""
	for _, n := range rel.OrderBy {
		if f := child.Field(n); f != nil && f.Type.HasColumn() {
			order += "c." + query.Ident(n) + ", "
		}
	}
	order += "c.created_at, c.id"
	var out []map[string]any
	err := s.systemContext(ctx, w, func() error {
		rows, err := w.tx.Query(ctx, "SELECT to_jsonb(c) FROM "+query.Ident(w.app.Schema(), child.Name)+" c WHERE c."+query.Ident(rel.FK)+
			" = $1 AND c.deleted_at IS NULL ORDER BY "+order+fmt.Sprintf(" LIMIT %d", limit+1), id)
		if err != nil {
			return fmt.Errorf("读取明细 %s: %w", rel.Name, err)
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			r, err := query.RecordJSON(child, raw)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// refID 把 JSON 表示中的 uuid 值解析为 uuid.UUID。
func refID(v any) (uuid.UUID, bool) {
	switch x := v.(type) {
	case string:
		id, err := uuid.Parse(x)
		return id, err == nil
	case uuid.UUID:
		return x, true
	}
	return uuid.Nil, false
}
