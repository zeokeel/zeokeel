package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data/history"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// maxRollupDepth 是汇总向上重算的最多层数（第 7.7 节）。
const maxRollupDepth = 3

func jsonEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// rollupTriggered 报告子记录的变化是否影响汇总 r：新建、删除 / 恢复（deleted_at）、关系字段、被汇总字段、
// 过滤条件引用的字段变化（第 7.7 节）。
func rollupTriggered(r *model.Rollup, old, cur map[string]any) bool {
	if old == nil || cur == nil {
		return true
	}
	keys := append([]string{"deleted_at", r.ChildRef, r.Field}, r.FilterFields...)
	for _, k := range keys {
		if k != "" && !jsonEqual(old[k], cur[k]) {
			return true
		}
	}
	return false
}

// rollups 执行第 13 步：子记录 o 由 old 变为 cur（新建时 old 为 nil）后，重算受影响的父记录上的汇总字段与依赖它们的公式，
// 按父记录 ID 升序、在系统上下文中执行；父记录变化后继续向上（最多 3 层）。
func (s *Service) rollups(ctx context.Context, w *wctx, o *model.Object, old, cur map[string]any, depth int) error {
	if depth >= maxRollupDepth {
		return nil
	}
	targets := map[*model.Object]map[uuid.UUID][]*model.Field{}
	for _, rr := range w.app.RollupsOver(o.Name) {
		r := rr.Field.Rollup
		if !rollupTriggered(r, old, cur) {
			continue
		}
		for _, rec := range []map[string]any{old, cur} {
			if rec == nil {
				continue
			}
			s, _ := rec[r.ChildRef].(string)
			id, err := uuid.Parse(s)
			if err != nil {
				continue
			}
			if w.composed.covers(rr.Object, id) { // 组成写：延迟到明细写完后一次刷新（ADR-061）
				if !w.composed.drop {
					w.composed.deferred[rr.Field] = true
				}
				continue
			}
			if targets[rr.Object] == nil {
				targets[rr.Object] = map[uuid.UUID][]*model.Field{}
			}
			if !slices.Contains(targets[rr.Object][id], rr.Field) {
				targets[rr.Object][id] = append(targets[rr.Object][id], rr.Field)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	if depth == 0 && w.deferRollups(targets) { // 过账 / 转换期间延迟，结束后按父记录 ID 顺序一次刷新（posting.go）
		return nil
	}
	return s.systemContext(ctx, w, func() error {
		for _, p := range w.app.Objects {
			byID := targets[p]
			ids := make([]uuid.UUID, 0, len(byID))
			for id := range byID {
				ids = append(ids, id)
			}
			slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
			for _, id := range ids {
				if err := s.recalcParent(ctx, w, p, id, byID[id], depth); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// recalcParent 调用汇总函数并重算依赖汇总的公式（不递增 row_version、不更新 updated_at），
// 有变化时写 recalc 历史与 record.updated 事件，并继续向上重算。调用方已切换到系统上下文。
func (s *Service) recalcParent(ctx context.Context, w *wctx, p *model.Object, id uuid.UUID, fields []*model.Field, depth int) error {
	tbl := query.Ident(w.app.Schema(), p.Name)
	read := func(lock bool) (map[string]any, error) {
		sqlText := "SELECT to_jsonb(t) FROM " + tbl + " t WHERE t.id = $1"
		if lock {
			sqlText += " FOR NO KEY UPDATE" // 与子记录外键检查的 KEY SHARE 相容，避免并发死锁
		}
		var raw []byte
		if err := w.tx.QueryRow(ctx, sqlText, id).Scan(&raw); err != nil {
			return nil, err
		}
		return query.RecordJSON(p, raw)
	}
	before, err := read(true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取父记录 %s: %w", p.Name, err)
	}
	for _, f := range fields {
		if _, err := w.tx.Exec(ctx, "SELECT "+query.Ident(w.app.SysSchema(), f.Rollup.Function)+"($1)", id); err != nil {
			return fmt.Errorf("汇总 %s.%s: %w", p.Name, f.Name, err)
		}
	}
	after, err := read(false)
	if err != nil {
		return fmt.Errorf("重新读取父记录 %s: %w", p.Name, err)
	}
	var changed []string
	for _, f := range fields {
		if !jsonEqual(before[f.Name], after[f.Name]) {
			changed = append(changed, f.Name)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	recomputed, _, err := w.calc.FormulasDependingOn(ctx, p, after, changed, w.euser, w.now)
	if err != nil {
		return err
	}
	if len(recomputed) > 0 {
		if err := s.setColumns(ctx, w, p, id, after, recomputed); err != nil {
			return err
		}
	}
	if err := s.loadLinks(ctx, w.tx, w.app, p, id, before); err != nil {
		return err
	}
	carryLinks(p, before, after)
	w.refCache.invalidate(p, id)
	// 汇总改变父记录后重跑父对象的约束（ADR-063），失败整体回滚
	if err := s.constraints(ctx, w, p, before, after); err != nil {
		return err
	}
	ch := history.Changes(p, before, after, !s.d.ShowSensitiveHistory)
	if err := s.record(ctx, w, p, evt{action: "recalc", event: "updated", id: id, old: before, cur: after, actor: w.actor, changes: ch}); err != nil {
		return err
	}
	return s.rollups(ctx, w, p, before, after, depth+1)
}

// setColumns 写回计算字段：不递增 row_version、不更新 updated_at（第 7.7 节）。
func (s *Service) setColumns(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, rec map[string]any, names []string) error {
	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tbl := query.Ident(w.app.Schema(), o.Name)
	cols := make([]string, len(names))
	sel := make([]string, len(names))
	for i, n := range names {
		cols[i] = query.Ident(n)
		sel[i] = "r." + cols[i]
	}
	_, err = w.tx.Exec(ctx, "UPDATE "+tbl+" AS t SET ("+strings.Join(cols, ", ")+") = (SELECT "+strings.Join(sel, ", ")+
		" FROM jsonb_populate_record(NULL::"+tbl+", $2) r) WHERE t.id = $1", id, payload)
	if err != nil {
		return fmt.Errorf("写回公式 %s: %w", o.Name, err)
	}
	w.refCache.invalidate(o, id)
	return nil
}
