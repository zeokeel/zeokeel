package store

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HashPartitionTable（ADR-533）：把普通表改为 32 个哈希分区，复制数据；主键补上分区键，唯一约束、索引、外键、
// CHECK、默认值、授权照旧；已是分区表时不做任何事（可重复执行）。
func TestHashPartitionTable(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)
	if _, err := sdb.Exec(ctx, `CREATE SCHEMA zk_hp;
CREATE TABLE zk_hp.parent (id uuid PRIMARY KEY);
CREATE TABLE zk_hp.child (
  id uuid PRIMARY KEY,
  parent_id uuid NOT NULL REFERENCES zk_hp.parent(id),
  n int NOT NULL DEFAULT 7 CHECK (n > 0),
  tag text
);
CREATE UNIQUE INDEX ux_child_tag ON zk_hp.child (parent_id, tag) WHERE tag IS NOT NULL;
CREATE INDEX ix_child_n ON zk_hp.child (n);
GRANT SELECT, INSERT ON zk_hp.child TO `+RolePlatformRW+`;
GRANT USAGE ON SCHEMA zk_hp TO `+RolePlatformRW); err != nil {
		t.Fatal(err)
	}
	p := uuid.New()
	if _, err := sdb.Exec(ctx, `INSERT INTO zk_hp.parent VALUES ($1)`, p); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if _, err := sdb.Exec(ctx, `INSERT INTO zk_hp.child (id, parent_id, tag) VALUES ($1, $2, $3)`, uuid.New(), p, "t"+string(rune('a'+i%26))+string(rune('a'+i/26))); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if err := pgx.BeginFunc(ctx, sdb, func(tx pgx.Tx) error {
			return HashPartitionTable(ctx, tx, "zk_hp", "child", "parent_id")
		}); err != nil {
			t.Fatalf("第 %d 次转换: %v", i+1, err)
		}
	}
	var strategy string
	var parts, rows int
	if err := sdb.QueryRow(ctx, `SELECT pt.partstrat, (SELECT count(*) FROM pg_inherits WHERE inhparent = pt.partrelid)
FROM pg_partitioned_table pt WHERE pt.partrelid = 'zk_hp.child'::regclass`).Scan(&strategy, &parts); err != nil || strategy != "h" || parts != HashPartitions {
		t.Fatalf("应为 %d 个哈希分区: %s %d %v", HashPartitions, strategy, parts, err)
	}
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM zk_hp.child`).Scan(&rows); err != nil || rows != 40 {
		t.Fatalf("数据应全部复制: %d %v", rows, err)
	}
	if regExistsOn(t, sdb, "zk_hp.child_old") {
		t.Fatal("复制后应删掉原表")
	}
	var pk string
	if err := sdb.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = 'zk_hp.child'::regclass AND contype = 'p'`).Scan(&pk); err != nil || pk != "PRIMARY KEY (id, parent_id)" {
		t.Fatalf("主键应补上分区键: %q %v", pk, err)
	}
	for _, idx := range []string{"zk_hp.ux_child_tag", "zk_hp.ix_child_n"} {
		if !regExistsOn(t, sdb, idx) {
			t.Fatalf("应按原名重建索引 %s", idx)
		}
	}
	// 唯一索引、外键、CHECK、默认值、授权
	if _, err := sdb.Exec(ctx, `INSERT INTO zk_hp.child (id, parent_id, tag) VALUES ($1, $2, 'taa')`, uuid.New(), p); err == nil {
		t.Error("唯一索引应仍然生效")
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO zk_hp.child (id, parent_id) VALUES ($1, $2)`, uuid.New(), uuid.New()); err == nil {
		t.Error("外键应仍然生效")
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO zk_hp.child (id, parent_id, n) VALUES ($1, $2, 0)`, uuid.New(), p); err == nil {
		t.Error("CHECK 应仍然生效")
	}
	err := pgx.BeginFunc(ctx, sdb, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+RolePlatformRW); err != nil {
			return err
		}
		var n int
		return tx.QueryRow(ctx, `INSERT INTO zk_hp.child (id, parent_id) VALUES ($1, $2) RETURNING n`, uuid.New(), p).Scan(&n)
	})
	if err != nil {
		t.Fatalf("授权与默认值应照旧: %v", err)
	}
}
