package introspect

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// CanonicalizePolicies 返回 expected 的副本，其中各表 RLS 策略的 USING / WITH CHECK 替换为 PostgreSQL 反解析后的
// 规范形式（pg_get_expr），使漂移检测（Compare）比较的是同一种文本，而不是生成文本与反解析文本（第 6.14 节）。
//
// 做法：在 tx 的保存点中为每张已存在的表创建同名临时表（LIKE schema.<表>，列名与类型相同，反解析时的
// 列引用与限定名也相同），在其上创建同样的策略并读回 pg_get_expr，最后回滚到保存点，不留下任何对象。
// 某张表的策略无法创建（例如引用了实际不存在的列）时保留原文，由 Compare 报告差异。
// schema 是业务表所在的 schema（正式 schema 或迁移预演的临时 schema）。tx 不能是只读事务。
func CanonicalizePolicies(ctx context.Context, tx pgx.Tx, expected *physical.Model, schema string) (*physical.Model, error) {
	out := *expected
	out.Tables = copyTables(expected.Tables)
	out.M2M = copyTables(expected.M2M)
	var tables []*physical.Table
	for _, m := range []map[string]*physical.Table{out.Tables, out.M2M} {
		for _, t := range m {
			if len(t.Policies) > 0 {
				tables = append(tables, t)
			}
		}
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
	if len(tables) == 0 {
		return &out, nil
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("规范化策略：建立保存点: %w", err)
	}
	defer func() { _ = sp.Rollback(ctx) }()
	for _, t := range tables {
		var exists bool
		if err := sp.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, pgx.Identifier{schema, t.Name}.Sanitize()).Scan(&exists); err != nil {
			return nil, fmt.Errorf("规范化策略：%w", err)
		}
		if !exists {
			continue
		}
		pols, err := canonicalTable(ctx, sp, schema, t)
		if err != nil {
			return nil, err
		}
		if pols != nil {
			t.Policies = pols
		}
	}
	return &out, nil
}

// canonicalTable 在嵌套保存点中规范化一张表的策略；无法创建时返回 (nil, nil) 表示保留原文。
func canonicalTable(ctx context.Context, sp pgx.Tx, schema string, t *physical.Table) ([]*physical.Policy, error) {
	inner, err := sp.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("规范化策略：建立保存点: %w", err)
	}
	defer func() { _ = inner.Rollback(ctx) }()
	tmp := pgx.Identifier{"pg_temp", t.Name}.Sanitize()
	if _, err := inner.Exec(ctx, `CREATE TEMP TABLE `+pgx.Identifier{t.Name}.Sanitize()+` (LIKE `+pgx.Identifier{schema, t.Name}.Sanitize()+`)`); err != nil {
		return nil, nil
	}
	out := make([]*physical.Policy, 0, len(t.Policies))
	for _, p := range t.Policies {
		stmt := `CREATE POLICY ` + pgx.Identifier{p.Name}.Sanitize() + ` ON ` + tmp
		if p.Command != "" {
			stmt += ` FOR ` + p.Command
		}
		if p.Using != "" {
			stmt += ` USING (` + p.Using + `)`
		}
		if p.WithCheck != "" {
			stmt += ` WITH CHECK (` + p.WithCheck + `)`
		}
		if _, err := inner.Exec(ctx, stmt); err != nil {
			return nil, nil
		}
		c := *p
		if err := inner.QueryRow(ctx, `SELECT coalesce(pg_get_expr(polqual, polrelid), ''), coalesce(pg_get_expr(polwithcheck, polrelid), '')
  FROM pg_policy WHERE polrelid = $1::regclass AND polname = $2`, tmp, p.Name).Scan(&c.Using, &c.WithCheck); err != nil {
			return nil, fmt.Errorf("规范化策略：读取 %s.%s: %w", t.Name, p.Name, err)
		}
		out = append(out, &c)
	}
	return out, nil
}

// copyTables 浅复制表（策略切片单独复制，规范化时替换，不影响原模型）。
func copyTables(in map[string]*physical.Table) map[string]*physical.Table {
	if in == nil {
		return nil
	}
	out := make(map[string]*physical.Table, len(in))
	for k, t := range in {
		c := *t
		c.Policies = append([]*physical.Policy(nil), t.Policies...)
		out[k] = &c
	}
	return out
}
