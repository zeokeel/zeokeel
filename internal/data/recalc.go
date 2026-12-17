package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// Recalc 重新计算一批行的汇总与公式字段并写回（第 6.11.1 节第 2 步，迁移引擎的发布后回填）。
// 满足迁移执行器的 exec.Calculator（由 cmd/zeokeel 注入；参数只用基础类型，data 不 import schema）。
//
// tx 由执行器以 zeokeel_app_<key>_migrator 开启（回填批事务设置，row_security = off）。按 ID 升序逐行：调用对象全部汇总函数，
// 重新读取该行，在 Go 中按依赖顺序计算全部公式，以 "WHERE id = $id AND row_version = $ver" 写回公式列与 _calc_rev = calcRev。
// 影响 0 行（期间被修改）或行不存在时跳过。不递增 row_version、不更新 updated_at、不写历史、不产生事件。
// 应用模型中对象的 CalcRev 与 calcRev 不一致时重新加载一次快照，仍不一致则返回错误（实例尚未加载新快照，执行器稍后重试）。
func (s *Service) Recalc(ctx context.Context, tx pgx.Tx, app, table, objectID string, calcRev int, ids []uuid.UUID) error {
	a, o, err := s.recalcModel(ctx, app, objectID, calcRev)
	if err != nil {
		return err
	}
	sorted := slices.Clone(ids)
	slices.SortFunc(sorted, func(x, y uuid.UUID) int { return bytes.Compare(x[:], y[:]) })
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT transaction_timestamp()").Scan(&now); err != nil {
		return err
	}
	c := calc.New(s.d.Expr, a.Location())
	user := &expr.User{ID: contract.SystemUserID.String(), Roles: []string{"admin"}}
	tbl := query.Ident(a.Schema(), table)
	var formulas []string
	for _, f := range o.Fields {
		if f.Formula != "" {
			formulas = append(formulas, f.Name)
		}
	}
	for _, id := range sorted {
		for _, f := range o.Fields {
			if f.Rollup == nil {
				continue
			}
			if _, err := tx.Exec(ctx, "SELECT "+query.Ident(a.SysSchema(), f.Rollup.Function)+"($1)", id); err != nil {
				return fmt.Errorf("汇总 %s.%s: %w", o.Name, f.Name, err)
			}
		}
		var ver int64
		var raw []byte
		err := tx.QueryRow(ctx, "SELECT t.row_version, to_jsonb(t) FROM "+tbl+" t WHERE t.id = $1", id).Scan(&ver, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取 %s: %w", o.Name, err)
		}
		if s.recalcHook != nil {
			if err := s.recalcHook(ctx, tx, id); err != nil {
				return err
			}
		}
		if len(formulas) == 0 {
			if _, err := tx.Exec(ctx, "UPDATE "+tbl+" SET _calc_rev = $2 WHERE id = $1 AND row_version = $3", id, calcRev, ver); err != nil {
				return fmt.Errorf("写回 %s: %w", o.Name, err)
			}
			continue
		}
		rec, err := query.RecordJSON(o, raw)
		if err != nil {
			return err
		}
		if err := s.loadLinks(ctx, tx, a, o, id, rec); err != nil {
			return err
		}
		if _, err := c.Formulas(ctx, o, rec, user, now); err != nil {
			return err
		}
		payload, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		cols := make([]string, len(formulas))
		sel := make([]string, len(formulas))
		for i, n := range formulas {
			cols[i] = query.Ident(n)
			sel[i] = "r." + cols[i]
		}
		_, err = tx.Exec(ctx, "UPDATE "+tbl+" AS t SET ("+strings.Join(cols, ", ")+", _calc_rev) = (SELECT "+strings.Join(sel, ", ")+
			", $3::integer FROM jsonb_populate_record(NULL::"+tbl+", $2) r) WHERE t.id = $1 AND t.row_version = $4", id, payload, calcRev, ver)
		if err != nil {
			return fmt.Errorf("写回 %s: %w", o.Name, err)
		}
	}
	return nil
}

// recalcModel 返回 CalcRev 等于 calcRev 的应用模型与对象；不一致时重新加载一次。
func (s *Service) recalcModel(ctx context.Context, app, objectID string, calcRev int) (*model.App, *model.Object, error) {
	a, err := s.snapshot(ctx, app)
	if err != nil {
		return nil, nil, err
	}
	o := a.ObjectByID(objectID)
	if o == nil {
		return nil, nil, fmt.Errorf("应用 %s 的快照中没有对象 %s", app, objectID)
	}
	if o.CalcRev == calcRev {
		return a, o, nil
	}
	if s.d.Reload != nil {
		if a, err = s.d.Reload(ctx, app); err != nil {
			return nil, nil, err
		}
		if o = a.ObjectByID(objectID); o != nil && o.CalcRev == calcRev {
			return a, o, nil
		}
	}
	have := -1
	if o != nil {
		have = o.CalcRev
	}
	return nil, nil, fmt.Errorf("本实例尚未加载新快照：对象 %s 的计算字段版本为 %d，回填目标为 %d", objectID, have, calcRev)
}
