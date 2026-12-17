package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

// 迁移预检（如唯一索引的重复值检查）在同一条 migrator 连接上、DDL 前后执行文本相同的查询；
// 列类型变化后不得出现 "cached plan must not change result type"（第 4.3 节、第 6.6 节）。
func TestMigratorPoolQueryAfterColumnTypeChange(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	c, err := buildPoolConfig(pgtest.SuperuserDSN(t), "", "inst1", PoolMigrator, 1)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`DROP TABLE IF EXISTS plan_cache_probe`)
	exec(`CREATE TABLE plan_cache_probe (v integer)`)
	defer exec(`DROP TABLE IF EXISTS plan_cache_probe`)
	exec(`INSERT INTO plan_cache_probe VALUES (1), (1)`)
	const q = `SELECT v, count(*) FROM plan_cache_probe GROUP BY v HAVING count(*) > 1`
	query := func() {
		t.Helper()
		rows, err := pool.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("预检查询: %v", err)
		}
	}
	query()
	exec(`ALTER TABLE plan_cache_probe ALTER COLUMN v TYPE numeric(24, 2)`)
	query()
}

// runtime 池（CacheDescribe）在迁移改列类型后，同一连接上同一查询沿用缓存的描述（第 4.3 节）：
// 结果列每次由服务端重新描述（ExecParams 带 Describe），不受影响；但参数类型取自缓存，
// 过滤列类型变化后参数按旧类型发送，查询报错。快照变化后 ResetDescribeCache 丢弃缓存即恢复。
func TestRuntimePoolStaleDescribeAfterColumnTypeChange(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	super := pgtest.SuperuserDSN(t)
	c, err := buildPoolConfig(super, "", "inst1", PoolRuntime, 1)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	ddl, err := pgxpool.New(ctx, super)
	if err != nil {
		t.Fatal(err)
	}
	defer ddl.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := ddl.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`DROP TABLE IF EXISTS describe_probe`)
	exec(`CREATE TABLE describe_probe (code integer, v integer)`)
	defer exec(`DROP TABLE IF EXISTS describe_probe`)
	exec(`INSERT INTO describe_probe VALUES (1, 7)`)
	const byV = `SELECT code FROM describe_probe WHERE v = $1`
	const byCode = `SELECT v FROM describe_probe WHERE code = $1`
	read := func(q string, arg any) (any, error) {
		var v any
		err := rt.QueryRow(ctx, q, arg).Scan(&v)
		return v, err
	}
	if _, err := read(byV, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := read(byCode, 1); err != nil {
		t.Fatal(err)
	}
	exec(`ALTER TABLE describe_probe ALTER COLUMN v TYPE text USING 'x' || v::text`)
	// 结果列类型变化：不受缓存影响
	if v, err := read(byCode, 1); err != nil || v != "x7" {
		t.Fatalf("结果列类型变化后：v = %#v，err = %v", v, err)
	}
	// 参数列类型变化：缓存的参数类型过期
	if _, err := read(byV, "x7"); err == nil {
		t.Fatal("预期过期的参数描述导致查询失败（若 pgx 已能自动处理，删去此断言）")
	} else {
		t.Logf("不 Reset：%v", err)
	}
	// pgx 在出错后丢弃该语句的缓存描述：同一连接上再次执行即恢复（每条连接每条语句至多失败一次）
	if v, err := read(byV, "x7"); err != nil || v != int32(1) {
		t.Fatalf("出错后重试：v = %#v，err = %v", v, err)
	}
	// 快照变化后 ResetDescribeCache（pool.Reset）丢弃全部连接的缓存：不再出现过期描述
	exec(`ALTER TABLE describe_probe ALTER COLUMN v TYPE integer USING substr(v, 2)::integer`)
	rt.Reset()
	if v, err := read(byV, 7); err != nil || v != int32(1) {
		t.Fatalf("Reset 之后：v = %#v，err = %v", v, err)
	}
}
