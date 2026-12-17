package data

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// recalc 以回填批事务的设置（zeokeel_app_<key>_migrator、row_security = off）调用 Recalc。
func (e *testEnv) recalc(t *testing.T, table, objectID string, rev int, ids ...uuid.UUID) error {
	t.Helper()
	var rerr error
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
			return err
		}
		rerr = e.svc.Recalc(ctx, tx, e.key, table, objectID, rev, ids)
		return nil
	})
	return rerr
}

// 第 6.11.1 节第 2 步：回填调用汇总函数、按依赖顺序计算公式，写回并推进 _calc_rev；
// 不递增 row_version、不更新 updated_at、不写历史。
func TestRecalcBackfillsRollupsAndFormulas(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	id := e.seed(t, "deal", salesA, rec{"name": "x"})
	other := e.seed(t, "deal", salesB, rec{"name": "y"})
	e.seed(t, "deal_line", salesA, rec{"deal": id, "subtotal": "10.00"})
	e.seed(t, "deal_line", salesB, rec{"deal": id, "subtotal": "5.50"}) // 其他人的明细同样计入
	e.seed(t, "deal_line", salesA, rec{"deal": id, "subtotal": "100.00", "deleted_at": time.Now()})
	var before time.Time
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT updated_at FROM app_`+e.key+`.deal WHERE id = $1`, id).Scan(&before)
	})
	deal.CalcRev = 2
	missing := uuid.Must(uuid.NewV7())
	if err := e.recalc(t, "deal", deal.ID, 2, missing, other, id); err != nil {
		t.Fatal(err)
	}
	var total, grand, plain string
	var count, rev, ver int64
	var upd time.Time
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT lines_total::text, lines_count, grand::text, plain, _calc_rev, row_version, updated_at
  FROM app_`+e.key+`.deal WHERE id = $1`, id).Scan(&total, &count, &grand, &plain, &rev, &ver, &upd)
	})
	if total != "15.50" || count != 2 || grand != "31.00" || plain != "x!" || rev != 2 || ver != 1 || !upd.Equal(before) {
		t.Fatalf("回填结果: total=%s count=%d grand=%s plain=%s rev=%d ver=%d upd=%v/%v", total, count, grand, plain, rev, ver, upd, before)
	}
	var otherRev int
	var hist int
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT _calc_rev FROM app_`+e.key+`.deal WHERE id = $1`, other).Scan(&otherRev); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM app_`+e.key+`_sys.record_history`).Scan(&hist)
	})
	if otherRev != 2 || hist != 0 {
		t.Fatalf("other rev=%d history=%d", otherRev, hist)
	}
}

// 模型的 CalcRev 与回填目标不一致（实例尚未加载新快照）时，Reload 一次后仍不一致则报错。
func TestRecalcRequiresLoadedSnapshot(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	id := e.seed(t, "deal", salesA, rec{"name": "x"})
	reloaded := 0
	e.svc.d.Reload = func(context.Context, string) (*model.App, error) {
		reloaded++
		return e.app, nil
	}
	err := e.recalc(t, "deal", deal.ID, 7, id)
	if err == nil || !strings.Contains(err.Error(), "快照") || reloaded != 1 {
		t.Fatalf("err=%v reloaded=%d", err, reloaded)
	}
	// Reload 后一致即可继续
	e.svc.d.Reload = func(context.Context, string) (*model.App, error) {
		deal.CalcRev = 7
		return e.app, nil
	}
	if err := e.recalc(t, "deal", deal.ID, 7, id); err != nil {
		t.Fatal(err)
	}
	// 对象不存在
	if err := e.recalc(t, "deal", "obj_nope", 7, id); err == nil {
		t.Fatal("对象不存在应报错")
	}
}

// 写回条件 row_version 不符（期间被新版本运行时修改）时跳过该行。
func TestRecalcSkipsConcurrentlyModifiedRow(t *testing.T) {
	e := newTestEnv(t)
	deal := e.app.Object("deal")
	id := e.seed(t, "deal", salesA, rec{"name": "x"})
	deal.CalcRev = 3
	e.svc.recalcHook = func(ctx context.Context, tx pgx.Tx, rid uuid.UUID) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.deal SET row_version = row_version + 1, name = 'changed' WHERE id = $1`, rid)
		return err
	}
	if err := e.recalc(t, "deal", deal.ID, 3, id); err != nil {
		t.Fatal(err)
	}
	var rev int
	var plain *string
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT _calc_rev, plain FROM app_`+e.key+`.deal WHERE id = $1`, id).Scan(&rev, &plain)
	})
	if rev != 0 || plain != nil {
		t.Fatalf("应跳过: rev=%d plain=%v", rev, plain)
	}
}
