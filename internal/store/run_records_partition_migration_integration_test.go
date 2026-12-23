package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// runRecordPartitionTables 是迁移 0079_partition_run_records（ADR-530）改为按月分区的运行记录表及其分区列。
var runRecordPartitionTables = []struct{ table, key string }{
	{"notification", "created_at"},
	{"connector_call", "created_at"},
	{"sandbox_exec_result", "started_at"},
	{"user_runtime_event", "at"},
	{"agent_auto_rule_hit", "at"},
}

// 迁移 0079：已有数据的运行记录表改为按月分区，原表作为历史分区挂上（同 ADR-528），数据、权限、按 id 读写照常。
func TestRunRecordsPartitionMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "partition_run_records" })
	if idx < 0 || all[idx].Version != 79 {
		t.Fatal("缺少迁移 0079_partition_run_records")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)

	now := time.Now().UTC()
	var notes []uuid.UUID
	for _, at := range []time.Time{now.AddDate(-1, 0, 0), now} {
		id := uuid.New()
		notes = append(notes, id)
		if _, err := sdb.Exec(ctx, `INSERT INTO platform.notification (id, user_id, kind, title, created_at) VALUES ($1, $2, 'system', 't', $3)`,
			id, res.AdminUserID, at); err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(ctx, `INSERT INTO platform.connector_call (id, user_id, connector, kind, summary, ok, created_at)
VALUES ($1, $2, 'c', 'read', 's', true, $3)`, uuid.New(), res.AdminUserID, at); err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(ctx, `INSERT INTO platform.sandbox_exec_result (id, user_id, command, started_at) VALUES ($1, $2, 'ls', $3)`,
			uuid.New(), res.AdminUserID, at); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := UpgradePlatform(ctx, admin, all); err != nil {
		t.Fatalf("升级: %v", err)
	}

	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	for _, tb := range runRecordPartitionTables {
		ok, err := IsPartitioned(ctx, sdb, "platform."+tb.table)
		if err != nil || !ok {
			t.Fatalf("%s 应为分区表: %v", tb.table, err)
		}
		pt := PartitionTable{Schema: PlatformSchema, Table: tb.table, Monthly: true}
		if k, err := partitionKey(ctx, sdb, pt); err != nil || k != tb.key {
			t.Fatalf("%s 的分区列应为 %s：%s %v", tb.table, tb.key, k, err)
		}
		if !regExistsOn(t, sdb, "platform."+tb.table+"_"+nextMonth.Format("200601")) || !regExistsOn(t, sdb, "platform."+tb.table+"_default") {
			t.Fatalf("%s：应预建下月分区与兜底分区", tb.table)
		}
		var priv bool
		if err := sdb.QueryRow(ctx, `SELECT has_table_privilege($1, $2, 'SELECT, INSERT, UPDATE, DELETE')`, RolePlatformRW, "platform."+tb.table).Scan(&priv); err != nil || !priv {
			t.Fatalf("%s：运行时角色应能读写: %v", tb.table, err)
		}
		_, legacy, err := LegacyUpperBound(ctx, sdb, pt)
		if err != nil {
			t.Fatal(err)
		}
		hasRows := tb.table == "notification" || tb.table == "connector_call" || tb.table == "sandbox_exec_result"
		if legacy != hasRows {
			t.Fatalf("%s：有数据才留历史分区（有数据 %v，历史分区 %v）", tb.table, hasRows, legacy)
		}
	}
	for _, tbl := range []string{"notification", "connector_call", "sandbox_exec_result"} {
		var total int
		if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.`+tbl+`_legacy`).Scan(&total); err != nil || total != 2 {
			t.Fatalf("%s：数据应原样保留在历史分区: %d %v", tbl, total, err)
		}
	}

	// 以运行时角色：按 id 已读、按 id 去重写入通知（同一 id 不重复）、写进下月分区
	err = pgx.BeginFunc(ctx, sdb, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+RolePlatformRW); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE platform.notification SET read_at = now() WHERE id = $1`, notes[0])
		if err != nil || tag.RowsAffected() != 1 {
			t.Errorf("按 id 已读: %v %v", tag, err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, kind, title, created_at) VALUES ($1, $2, 'system', 't', $3)`,
			uuid.New(), res.AdminUserID, nextMonth.Add(time.Hour))
		return err
	})
	if err != nil {
		t.Fatalf("以运行时角色读写: %v", err)
	}
	var n int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.notification_`+nextMonth.Format("200601")).Scan(&n); err != nil || n != 1 {
		t.Fatalf("下月的通知应写进按月分区: %d %v", n, err)
	}
}
