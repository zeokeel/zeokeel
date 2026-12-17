package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

// TestSQLSeeder：直接写库的批量模式按业务表结构（第 4.7 节系统列 + item 字段）写入，补足差额且字段值合法。
func TestSQLSeeder(t *testing.T) {
	dsn := pgtest.NewDatabase(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE SCHEMA app_perf01;
CREATE TABLE app_perf01.item (
  id uuid PRIMARY KEY, created_at timestamptz NOT NULL, created_by uuid NOT NULL, updated_at timestamptz NOT NULL, updated_by uuid NOT NULL,
  owner_id uuid, row_version bigint NOT NULL DEFAULT 1, deleted_at timestamptz, deleted_by uuid, _calc_rev int NOT NULL DEFAULT 0,
  name text NOT NULL, code text, status text, amount numeric(18,2), qty bigint, due_date date, note text)`)
	if err != nil {
		t.Fatal(err)
	}
	actor := uuid.Must(uuid.NewV7())
	s := &SQLSeeder{Pool: pool, Actor: actor.String(), Batch: 700}
	if err := s.Seed(ctx, "perf01", 0, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.Seed(ctx, "perf01", 1000, 500); err != nil {
		t.Fatal(err)
	}
	var n, codes, badStatus, owned int
	err = pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT code), count(*) FILTER (WHERE status NOT IN ('open','doing','done','closed')),
  count(*) FILTER (WHERE owner_id = $1 AND created_by = $1) FROM app_perf01.item`, actor).Scan(&n, &codes, &badStatus, &owned)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1500 || codes != 1500 || badStatus != 0 || owned != 1500 {
		t.Fatalf("行 %d，编号 %d，非法状态 %d，负责人 %d", n, codes, badStatus, owned)
	}
	if err := s.Seed(ctx, "bad key", 0, 1); err == nil {
		t.Fatal("非法 key 应报错")
	}
}
