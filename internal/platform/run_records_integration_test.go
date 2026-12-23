package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 运行记录保留（ADR-527）：通知、已结束的待办、连接器调用、沙箱执行结果超过 retention.records_days（默认 180 天）后删除；
// 未到期的、仍未完成的待办保留；设为 0 表示永久保留。
func TestPurgeRunRecords(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingRecordsRetentionDays)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rr_u"))
	now := time.Now().UTC()
	old, recent := now.AddDate(0, 0, -200), now.AddDate(0, 0, -100)
	// 当月的行（各分区的第一行 ctid 相同）：分区表上按 ctid 删除必须限定在过期行内，不能误删（ADR-530）
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, kind, title, created_at) VALUES ($1, $2, 'system', 'rr', $3)`,
			uuid.Must(uuid.NewV7()), user, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.connector_call (id, user_id, connector, kind, summary, ok, created_at) VALUES ($1, $2, 'rr', 'read', 'rr', true, $3)`,
			uuid.Must(uuid.NewV7()), user, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.sandbox_exec_result (id, user_id, command, started_at) VALUES ($1, $2, 'rr', $3)`,
			uuid.Must(uuid.NewV7()), user, now)
		return err
	})
	seed := func() {
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			for _, at := range []time.Time{old, recent} {
				if _, err := tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, kind, title, created_at) VALUES ($1, $2, 'system', 'rr', $3)`,
					uuid.Must(uuid.NewV7()), user, at); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO platform.connector_call (id, user_id, connector, kind, summary, ok, created_at) VALUES ($1, $2, 'rr', 'read', 'rr', true, $3)`,
					uuid.Must(uuid.NewV7()), user, at); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO platform.sandbox_exec_result (id, user_id, command, started_at) VALUES ($1, $2, 'rr', $3)`,
					uuid.Must(uuid.NewV7()), user, at); err != nil {
					return err
				}
				for _, st := range []string{"done", "open"} {
					var done any
					if st == "done" {
						done = at
					}
					if _, err := tx.Exec(ctx, `INSERT INTO platform.todo (id, user_id, source, system, env, ref_id, title, status, created_at, updated_at, done_at)
VALUES ($1, $2, 'external', 'rr', 'prod', $3, 'rr', $4, $5, $5, $6)`, uuid.Must(uuid.NewV7()), user, uuid.NewString(), st, at, done); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}
	count := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			for name, q := range map[string]string{
				"notification": `SELECT count(*) FROM platform.notification WHERE user_id = $1`,
				"connector":    `SELECT count(*) FROM platform.connector_call WHERE user_id = $1`,
				"exec":         `SELECT count(*) FROM platform.sandbox_exec_result WHERE user_id = $1`,
				"todo_done":    `SELECT count(*) FROM platform.todo WHERE user_id = $1 AND status = 'done'`,
				"todo_open":    `SELECT count(*) FROM platform.todo WHERE user_id = $1 AND status = 'open'`,
			} {
				var n int
				if err := tx.QueryRow(ctx, q, user).Scan(&n); err != nil {
					return err
				}
				out[name] = n
			}
			return nil
		})
		return out
	}
	seed()
	res, err := e.svc.PurgeRunRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := count()
	want := map[string]int{"notification": 2, "connector": 2, "exec": 2, "todo_done": 1, "todo_open": 2}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("默认 180 天：%s 剩 %d 行，应为 %d", k, got[k], v)
		}
	}
	if res.Deleted["notification"] < 1 || res.Deleted["todo"] < 1 {
		t.Errorf("结果应按表给出删除行数: %+v", res)
	}

	// 0 = 永久保留
	e.putSetting(t, SettingRecordsRetentionDays, 0)
	seed()
	if _, err := e.svc.PurgeRunRecords(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(); got["notification"] != 4 || got["todo_done"] != 3 {
		t.Errorf("保留天数为 0 时不应删除: %v", got)
	}
	// 改为 30 天：100 天前的也删除
	e.putSetting(t, SettingRecordsRetentionDays, 30)
	if _, err := e.svc.PurgeRunRecords(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(); got["notification"] != 1 || got["connector"] != 1 || got["exec"] != 1 || got["todo_done"] != 0 || got["todo_open"] != 4 {
		t.Errorf("30 天：应删除全部到期记录，未完成的待办保留: %v", got)
	}
}

func (e *testEnv) putSetting(t *testing.T, key string, value any) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, key, value, "", time.Now())
	})
}
