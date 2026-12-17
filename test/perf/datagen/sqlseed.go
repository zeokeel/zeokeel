package main

import (
	"context"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SQLSeeder 直接向业务表 app_<key>.item 批量写入（INSERT … SELECT generate_series），用于千万行级的大表数据
// （第 1.5 节 "单表 5000 万行"）。需要超级用户或应用 owner 的连接（绕过 RLS）。
// 注意：绕过写入管道，不产生历史、审计与全文索引；只用于读取类场景的数据量，写入类场景的数据由 HTTPSeeder 产生。
type SQLSeeder struct {
	Pool  *pgxpool.Pool
	Actor string // created_by / updated_by / owner_id（uuid）
	Batch int    // 每个事务写入的行数（默认 50000）
}

var reKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Seed 实现 Seeder：写入第 existing+1 … existing+n 条记录（与 ItemRecord 的值域一致）。
func (s *SQLSeeder) Seed(ctx context.Context, key string, existing, n int) error {
	if !reKey.MatchString(key) {
		return fmt.Errorf("应用 key 不合法：%q", key)
	}
	batch := s.Batch
	if batch <= 0 {
		batch = 50000
	}
	table := pgx.Identifier{"app_" + key, PerfObject}.Sanitize()
	q := `INSERT INTO ` + table + ` (id, created_at, created_by, updated_at, updated_by, owner_id, name, code, status, amount, qty, due_date, note)
SELECT uuidv7(), now(), $3, now(), $3, $3, '工单 ' || lpad(g::text, 7, '0'), 'C' || lpad(g::text, 7, '0'),
       (ARRAY['open','doing','done','closed'])[1 + (hashint4(g) & 3)],
       ((hashint4(g) & 16777215) / 100.0)::numeric(18,2), hashint4(g + 1) & 1023,
       DATE '2026-01-01' + (hashint4(g + 2) & 511), repeat('压测备注 ', 1 + (hashint4(g + 3) & 7))
  FROM generate_series($1::int, $2::int) g`
	for from := existing + 1; from <= existing+n; from += batch {
		to := min(from+batch-1, existing+n)
		if _, err := s.Pool.Exec(ctx, q, from, to, s.Actor); err != nil {
			return fmt.Errorf("写入 %s 第 %d–%d 行：%w", table, from, to, err)
		}
	}
	return nil
}
