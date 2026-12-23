package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

// partitionScratch 在超级用户连接上建一张临时 schema 下的按 at 分区的表（含已有的旧分区），测试结束删除。
func partitionScratch(t *testing.T) (*pgx.Conn, PartitionTable) {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	conn := mustConnect(t, pgtest.SuperuserDSN(t))
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DROP SCHEMA IF EXISTS zk_part_test CASCADE`)
		conn.Close(context.Background())
	})
	for _, s := range []string{
		`DROP SCHEMA IF EXISTS zk_part_test CASCADE`,
		`CREATE SCHEMA zk_part_test`,
		`CREATE TABLE zk_part_test.ev (id int NOT NULL, note text, at timestamptz NOT NULL, PRIMARY KEY (id, at)) PARTITION BY RANGE (at)`,
		`CREATE INDEX ix_ev_note ON zk_part_test.ev (note, at)`,
	} {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	return conn, PartitionTable{Schema: "zk_part_test", Table: "ev", Monthly: true, Ahead: 2}
}

func regExists(t *testing.T, conn *pgx.Conn, name string) bool {
	t.Helper()
	var ok bool
	if err := conn.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func countRows(t *testing.T, conn *pgx.Conn, table string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 兜底分区：EnsurePartitions 总会建 <表>_default；写入落在兜底分区的行在补建对应分区时搬进新分区，不报错、不丢行。
func TestEnsurePartitionsMovesDefaultRows(t *testing.T) {
	conn, pt := partitionScratch(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := ensureInTx(ctx, conn, pt, now.AddDate(0, -6, 0), 0); err != nil {
		t.Fatal(err)
	}
	if !regExists(t, conn, "zk_part_test.ev_default") {
		t.Fatal("应建兜底分区 ev_default")
	}
	// 维护任务长期没跑：本月与下月的行写进兜底分区
	for i, at := range []time.Time{now, now.AddDate(0, 1, 0), now.AddDate(0, 1, 3)} {
		if _, err := conn.Exec(ctx, `INSERT INTO zk_part_test.ev (id, note, at) VALUES ($1, 'x', $2)`, i, at); err != nil {
			t.Fatalf("没有对应分区时写入应落进兜底分区: %v", err)
		}
	}
	if err := ensureInTx(ctx, conn, pt, now, pt.Ahead); err != nil {
		t.Fatalf("兜底分区有落在新分区范围内的行时补建分区应成功: %v", err)
	}
	if got := countRows(t, conn, "zk_part_test.ev_default"); got != 0 {
		t.Fatalf("兜底分区的行应搬进新分区，剩 %d 行", got)
	}
	if got := countRows(t, conn, "zk_part_test.ev_202612"); got != 1 {
		t.Fatalf("ev_202612 应有 1 行，实际 %d", got)
	}
	if got := countRows(t, conn, "zk_part_test.ev_202701"); got != 2 {
		t.Fatalf("ev_202701 应有 2 行，实际 %d", got)
	}
	if !regExists(t, conn, "zk_part_test.ev_202702") {
		t.Fatal("应预建 2 个月分区")
	}
	// 搬进来的分区继承父表索引
	var idx int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = 'zk_part_test' AND tablename = 'ev_202701'`).Scan(&idx); err != nil {
		t.Fatal(err)
	}
	if idx != 2 {
		t.Fatalf("搬入的分区应有主键与 ix_ev_note 两个索引，实际 %d", idx)
	}
	// 可重复执行
	if err := ensureInTx(ctx, conn, pt, now, pt.Ahead); err != nil {
		t.Fatal(err)
	}
}

// 有兜底分区时也能删除过期分区（DETACH … CONCURRENTLY 不允许用于有兜底分区的表）；兜底分区里过去周期的行
// 先由补建分区搬进对应分区，过期的随分区一起删除。
func TestExpirePartitionsWithDefault(t *testing.T) {
	conn, pt := partitionScratch(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := ensureInTx(ctx, conn, pt, now.AddDate(0, -8, 0), 8+pt.Ahead); err != nil {
		t.Fatal(err)
	}
	// 早于全部分区的行落在兜底分区
	if _, err := conn.Exec(ctx, `INSERT INTO zk_part_test.ev (id, at) SELECT g, $1::timestamptz FROM generate_series(1, 25) g`, now.AddDate(-2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO zk_part_test.ev (id, at) VALUES (100, $1)`, now); err != nil {
		t.Fatal(err)
	}
	if err := ensureInTx(ctx, conn, pt, now, pt.Ahead); err != nil {
		t.Fatal(err)
	}
	if countRows(t, conn, "zk_part_test.ev_default") != 0 || countRows(t, conn, "zk_part_test.ev_202412") != 25 {
		t.Fatal("兜底分区里两年前的行应搬进 ev_202412")
	}
	cutoff := now.AddDate(0, 0, -180) // 2026-06-27：2026-05 及以前整月过期
	expired, err := ExpiredPartitions(ctx, conn, pt, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"ev_202412": true, "ev_202604": true, "ev_202605": true}
	if len(expired) != len(want) {
		t.Fatalf("过期分区应为 %v，实际 %v", want, expired)
	}
	for _, name := range expired {
		if !want[name] {
			t.Fatalf("不应过期: %s（%v）", name, expired)
		}
		if err := DropPartition(ctx, conn, pt, name); err != nil {
			t.Fatalf("有兜底分区时删除过期分区: %v", err)
		}
	}
	if regExists(t, conn, "zk_part_test.ev_202605") || !regExists(t, conn, "zk_part_test.ev_202606") {
		t.Fatal("应只删除整月早于保留期的分区")
	}
	if countRows(t, conn, "zk_part_test.ev") != 1 {
		t.Fatal("未过期的行应保留")
	}
}

// 已有表改成分区表后，原表作为历史分区 <表>_legacy 覆盖到某月初（ADR-528）：补建分区跳过它已覆盖的周期，不报重叠。
func TestEnsurePartitionsSkipsLegacy(t *testing.T) {
	conn, pt := partitionScratch(t)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `CREATE TABLE zk_part_test.ev_legacy PARTITION OF zk_part_test.ev FOR VALUES FROM (MINVALUE) TO ('2027-01-01 00:00:00+00')`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := ensureInTx(ctx, conn, pt, now, pt.Ahead); err != nil {
		t.Fatalf("历史分区覆盖的周期应跳过: %v", err)
	}
	if regExists(t, conn, "zk_part_test.ev_202612") {
		t.Fatal("本月已由历史分区覆盖，不应再建 ev_202612")
	}
	if !regExists(t, conn, "zk_part_test.ev_202701") || !regExists(t, conn, "zk_part_test.ev_202702") {
		t.Fatal("历史分区之后的周期应照常预建")
	}
	upper, ok, err := LegacyUpperBound(ctx, conn, pt)
	if err != nil || !ok || !upper.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("历史分区上界 = %v %v %v", upper, ok, err)
	}
	// 历史分区不参与按名称的过期判断
	expired, err := ExpiredPartitions(ctx, conn, pt, now.AddDate(5, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range expired {
		if n == "ev_legacy" {
			t.Fatal("历史分区不应按名称过期")
		}
	}
}

// 维护停摆期间落进兜底分区的过去周期的行，也补建对应分区搬过去（评审：否则 doctor 一直提示兜底分区有数据）。
func TestEnsurePartitionsMovesPastStrayRows(t *testing.T) {
	conn, pt := partitionScratch(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	if err := ensureInTx(ctx, conn, pt, now, 0); err != nil {
		t.Fatal(err)
	}
	for i, at := range []time.Time{now.AddDate(0, -2, 0), now.AddDate(0, -2, 1), now.AddDate(0, -1, 0)} {
		if _, err := conn.Exec(ctx, `INSERT INTO zk_part_test.ev (id, at) VALUES ($1, $2)`, i, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureInTx(ctx, conn, pt, now, 0); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, conn, "zk_part_test.ev_default"); got != 0 {
		t.Fatalf("兜底分区里过去周期的行应搬进对应分区，剩 %d 行", got)
	}
	if countRows(t, conn, "zk_part_test.ev_202610") != 2 || countRows(t, conn, "zk_part_test.ev_202611") != 1 {
		t.Fatal("过去周期的分区应补建并收到对应的行")
	}
}

// ensureInTx 在事务中执行 EnsurePartitions（生产调用方都在事务中调用）。
func ensureInTx(ctx context.Context, conn *pgx.Conn, pt PartitionTable, now time.Time, ahead int) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return EnsurePartitions(ctx, tx, pt, now, ahead) })
}
