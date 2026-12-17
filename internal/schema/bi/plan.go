package bi

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Plan 是一次发布中 BI 视图的重建计划（第 6.18 节 "重建"），在 switch 事务中执行：
//
//	ApplyDrop   —— 在本事务的表结构变更（删列、改类型、删表、移入回收站）之前；
//	ApplyCreate —— 在表结构变更之后。
//
// 视图依赖其引用的列与表，删除或改类型前必须先删视图，因此分成两段。
type Plan struct {
	Key string
	// Enable 为 true 时 ApplyCreate 先执行 store.EnableAppBI（建 schema 与登录角色，幂等）。
	Enable bool
	// Enabling 为 true 表示本次发布开始提供 BI 视图（当前没有视图、目标有视图）：迁移计划风险至少为高（第 6.18 节）。
	Enabling bool
	Drop     []string // 以 zeokeel_app_<key>_owner 执行
	Create   []string // 以 zeokeel_app_<key>_owner 执行
	// Notes 是写入迁移计划中文说明的条目：新建、删除、重建的视图及受影响的列（字段改名时提示 BI 用户调整报表）。
	Notes []string
}

// Empty 报告计划是否不需要执行任何语句。
func (p *Plan) Empty() bool { return !p.Enable && len(p.Drop) == 0 && len(p.Create) == 0 }

type colSig struct{ name, field, pgType string }

// PlanRebuild 比较当前与目标物理模型的 BIViews，生成重建计划。enabled 为目标 DSL 的 Application.spec.bi.enabled。
// 规则：目标中没有的视图 DROP；新视图 CREATE + GRANT；列集合（列名、字段稳定 ID、类型）只在末尾追加时
// CREATE OR REPLACE；来源或其他列变化时 DROP + CREATE + GRANT；关闭 BI 时目标 BIViews 为空，全部 DROP（schema 保留）。
func PlanRebuild(key string, cur, next *physical.Model, enabled bool) (*Plan, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return nil, err
	}
	p := &Plan{Key: key, Enable: enabled, Drop: []string{}, Create: []string{}, Notes: []string{}}
	curViews := map[string]*physical.View{}
	if cur != nil {
		for _, v := range cur.BIViews {
			curViews[v.Name] = v
		}
	}
	nextNames := map[string]bool{}
	if enabled {
		for _, v := range next.BIViews {
			nextNames[v.Name] = true
		}
	}
	drop := func(v *physical.View) {
		p.Drop = append(p.Drop, "DROP VIEW IF EXISTS "+ddl.Qualified(n.BISchema, v.Name))
	}
	var curList []*physical.View
	if cur != nil {
		curList = cur.BIViews
	}
	for _, v := range curList {
		if !nextNames[v.Name] {
			drop(v)
			p.Notes = append(p.Notes, fmt.Sprintf("删除 BI 视图 %s", v.Name))
		}
	}
	if !enabled {
		return p, nil
	}
	p.Enabling = len(curList) == 0 && len(next.BIViews) > 0
	for _, v := range next.BIViews {
		body, newSig, err := viewBody(n, next, v)
		if err != nil {
			return nil, err
		}
		qv := ddl.Qualified(n.BISchema, v.Name)
		grant := "GRANT SELECT ON " + qv + " TO " + ddl.Ident(n.BIRole)
		old := curViews[v.Name]
		if old == nil {
			p.Create = append(p.Create, "CREATE VIEW "+qv+" AS "+body, grant)
			p.Notes = append(p.Notes, fmt.Sprintf("新建 BI 视图 %s（%s）", v.Name, strings.Join(v.Columns, "、")))
			continue
		}
		_, oldSig, err := viewBody(n, cur, old)
		if err != nil {
			return nil, err
		}
		switch {
		case old.Source == v.Source && slices.Equal(oldSig, newSig):
			// 无变化
		case old.Source == v.Source && len(oldSig) < len(newSig) && slices.Equal(oldSig, newSig[:len(oldSig)]):
			p.Create = append(p.Create, "CREATE OR REPLACE VIEW "+qv+" AS "+body)
			p.Notes = append(p.Notes, fmt.Sprintf("BI 视图 %s 末尾新增列：%s", v.Name, strings.Join(v.Columns[len(old.Columns):], "、")))
		default:
			drop(old)
			p.Create = append(p.Create, "CREATE VIEW "+qv+" AS "+body, grant)
			p.Notes = append(p.Notes, recreateNote(v.Name, old.Columns, v.Columns))
		}
	}
	return p, nil
}

func recreateNote(name string, oldCols, newCols []string) string {
	var removed, added []string
	for _, c := range oldCols {
		if !slices.Contains(newCols, c) {
			removed = append(removed, c)
		}
	}
	for _, c := range newCols {
		if !slices.Contains(oldCols, c) {
			added = append(added, c)
		}
	}
	s := fmt.Sprintf("BI 视图 %s 重建", name)
	if len(removed) > 0 {
		s += "；移除或改名的列：" + strings.Join(removed, "、")
	}
	if len(added) > 0 {
		s += "；新增或改名后的列：" + strings.Join(added, "、")
	}
	return s + "；请 BI 用户检查引用该视图的报表"
}

// viewBody 生成视图的 SELECT 语句与列签名。
func viewBody(n store.AppNames, m *physical.Model, v *physical.View) (string, []colSig, error) {
	if t := m.Tables[v.Source]; t != nil {
		sig := make([]colSig, 0, len(v.Columns))
		cols := make([]string, 0, len(v.Columns))
		for _, c := range v.Columns {
			col := t.Column(c)
			if col == nil {
				return "", nil, fmt.Errorf("BI 视图 %s 的列 %s 不在表 %s 中", v.Name, c, t.Name)
			}
			sig = append(sig, colSig{col.Name, col.FieldID, col.PGType})
			cols = append(cols, ddl.Ident(col.Name))
		}
		return "SELECT " + strings.Join(cols, ", ") + " FROM " + ddl.Qualified(n.Schema, t.Name) + " WHERE deleted_at IS NULL", sig, nil
	}
	if t := m.M2M[v.Source]; t != nil {
		var src, dst string
		for _, fk := range t.ForeignKeys {
			switch {
			case slices.Equal(fk.Columns, []string{"source_id"}):
				src = fk.RefTable
			case slices.Equal(fk.Columns, []string{"target_id"}):
				dst = fk.RefTable
			}
		}
		if src == "" || dst == "" {
			return "", nil, fmt.Errorf("中间表 %s 缺少源或目标外键", t.Name)
		}
		body := "SELECT m.source_id, m.target_id FROM " + ddl.Qualified(n.Schema, t.Name) + " m" +
			" WHERE EXISTS (SELECT 1 FROM " + ddl.Qualified(n.Schema, src) + " s WHERE s.id = m.source_id AND s.deleted_at IS NULL)" +
			" AND EXISTS (SELECT 1 FROM " + ddl.Qualified(n.Schema, dst) + " t WHERE t.id = m.target_id AND t.deleted_at IS NULL)"
		// 中间表视图的签名包含来源与目标表名：任一对象重建（表 OID 变化）时视图需要重建。
		return body, []colSig{{"source_id", src, "uuid"}, {"target_id", dst, "uuid"}}, nil
	}
	return "", nil, fmt.Errorf("BI 视图 %s 的来源 %s 不在物理模型中", v.Name, v.Source)
}

// ApplyDrop 在 switch 事务 tx 中（会话角色为 zeokeel_migrator）以属主执行 p.Drop；结束时恢复为 zeokeel_migrator。
func (p *Plan) ApplyDrop(ctx context.Context, tx pgx.Tx) error {
	return p.asOwner(ctx, tx, p.Drop)
}

// ApplyCreate 在 switch 事务 tx 中执行：Enable 时先 store.EnableAppBI，再以属主执行 p.Create；结束时恢复为 zeokeel_migrator。
func (p *Plan) ApplyCreate(ctx context.Context, tx pgx.Tx) error {
	if p.Enable {
		if err := store.EnableAppBI(ctx, tx, p.Key); err != nil {
			return err
		}
	}
	return p.asOwner(ctx, tx, p.Create)
}

func (p *Plan) asOwner(ctx context.Context, tx pgx.Tx, stmts []string) error {
	if len(stmts) == 0 {
		return nil
	}
	n, err := store.AppNamesFor(p.Key)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ddl.Ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到属主角色: %w", err)
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s); err != nil {
			return fmt.Errorf("BI 视图（%s）: %w", s, err)
		}
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE NONE"); err != nil {
		return fmt.Errorf("恢复会话角色: %w", err)
	}
	return nil
}
