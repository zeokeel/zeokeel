package data

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ADR-076：离职交接的数据部分——按 500 条一批以系统身份转移负责人（逐条写历史 assign 与事件）、转移收到的分享、重跑幂等。
func TestHandoverTransfer(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	from, to := uuid.New(), uuid.New()
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`.customer (created_at, created_by, updated_at, updated_by, owner_id, name)
SELECT now(), $1, now(), $1, $1, '客户' || g FROM generate_series(1, 1200) g`, from)
		return err
	})
	o1 := e.seed(t, "opportunity", from, rec{"name": "商机 1"})
	e.seed(t, "opportunity", from, rec{"name": "商机 2"})
	gone := e.seed(t, "opportunity", from, rec{"name": "已删除"})
	other := e.seed(t, "opportunity", salesA, rec{"name": "别人的"})
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		sys := "app_" + e.key + "_sys"
		if _, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.opportunity SET deleted_at = now() WHERE id = $1`, gone); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO `+sys+`.record_share (object_id, record_id, subject_type, subject_id, level, shared_by, created_at) VALUES
 ('obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', $1, 'user', $3, 'read', $4, now()),
 ('obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', $2, 'user', $3, 'edit', $4, now()),
 ('obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', $2, 'user', $5, 'read', $4, now())`, other, o1, from, salesA, to)
		return err
	})

	recs, shares, err := e.svc.HandoverCounts(ctx, e.app, from)
	if err != nil {
		t.Fatal(err)
	}
	if recs != 1202 || shares != 2 {
		t.Fatalf("统计 records=%d shares=%d", recs, shares)
	}
	total, calls := 0, 0
	for {
		n, done, err := e.svc.TransferOwnership(ctx, e.app, from, to, 500)
		if err != nil {
			t.Fatal(err)
		}
		if n > 500 {
			t.Fatalf("一批 %d 条，超过 500", n)
		}
		total += n
		calls++
		if done {
			break
		}
		if calls > 10 {
			t.Fatal("未结束")
		}
	}
	if total != 1202 || calls < 3 {
		t.Fatalf("转移 %d 条，%d 批", total, calls)
	}
	count := func(sql string, args ...any) int {
		var n int
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&n) })
		return n
	}
	app, sys := "app_"+e.key, "app_"+e.key+"_sys"
	if n := count(`SELECT (SELECT count(*) FROM `+app+`.customer WHERE owner_id = $1) + (SELECT count(*) FROM `+app+`.opportunity WHERE owner_id = $1)`, to); n != 1202 {
		t.Fatalf("接收人负责 %d 条", n)
	}
	if count(`SELECT count(*) FROM `+app+`.opportunity WHERE id = $1 AND owner_id = $2`, gone, from) != 1 {
		t.Fatal("已删除的记录不转移")
	}
	if n := count(`SELECT count(*) FROM `+sys+`.record_history WHERE action = 'assign' AND changes->'sys:owner_id'->>1 = $1`, to.String()); n != 1202 {
		t.Fatalf("历史 assign %d 条", n)
	}
	if n := count(`SELECT count(*) FROM `+sys+`.outbox WHERE event->>'type' LIKE '%record.updated' AND event->'data'->'record'->>'owner_id' = $1`, to.String()); n != 1202 {
		t.Fatalf("事件 %d 条", n)
	}
	if n := count(`SELECT count(*) FROM `+sys+`.audit WHERE capability_id LIKE '%.handover' AND args->>'toUserId' = $1`, to.String()); n != calls {
		t.Fatalf("审计 %d 条，应每批一条（%d）", n, calls)
	}
	// 重跑幂等
	if n, done, err := e.svc.TransferOwnership(ctx, e.app, from, to, 500); err != nil || n != 0 || !done {
		t.Fatalf("重跑 %d %v %v", n, done, err)
	}

	// 分享：from 的分享改给 to；to 已有同一记录的分享时保留较高级别并删除 from 的
	moved, err := e.svc.TransferShares(ctx, e.app, from, to)
	if err != nil || moved != 2 {
		t.Fatalf("分享 %d %v", moved, err)
	}
	if count(`SELECT count(*) FROM `+sys+`.record_share WHERE subject_id = $1`, from) != 0 {
		t.Fatal("from 的分享应全部转移")
	}
	if count(`SELECT count(*) FROM `+sys+`.record_share WHERE subject_id = $1 AND record_id = $2 AND level = 'edit'`, to, o1) != 1 ||
		count(`SELECT count(*) FROM `+sys+`.record_share WHERE subject_id = $1 AND record_id = $2`, to, other) != 1 {
		t.Fatal("to 的分享不正确")
	}
	if moved, err := e.svc.TransferShares(ctx, e.app, from, to); err != nil || moved != 0 {
		t.Fatalf("重跑分享 %d %v", moved, err)
	}
}
