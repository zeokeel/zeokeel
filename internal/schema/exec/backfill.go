package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 回填参数（第 6.8.1、6.11 节；配置项 migration.backfill_batch、migration.backfill_sleep）。
const (
	DefaultBackfillBatch = 500
	DefaultBackfillSleep = 50 * time.Millisecond
	BackfillLockTimeout  = time.Second
	BackfillStmtTimeout  = 30 * time.Second
	DefaultInstanceWait  = 10 * time.Second
	// maxSkippedBatches 是同一批次连续超时（被跳过）的上限，超过后步骤失败、可续跑。
	maxSkippedBatches = 100
)

// Calculator 重新计算一批行的公式与汇总字段并写回（第 6.11.1 节第 2 步）：汇总字段按 ID 升序调用汇总函数，
// 公式在 Go 中按依赖顺序计算后以 "WHERE id = $id AND row_version = $ver" 写回，同时设置 _calc_rev = calcRev；
// 不递增 row_version、不更新 updated_at、不写历史、不触发自动化。tx 以 zeokeel_app_<key>_migrator 执行（回填批事务设置）。
// app 是应用 key，table 是发布后的表名（位于 app_<key>），objectID 是对象稳定 ID，calcRev 是表的新 CalcRev，
// ids 是本批 _calc_rev 落后的行（按 ID 升序）。
// 由数据模块实现（*data.Service 的 Recalc 方法，参数只用基础类型，data 不必 import schema），cmd/zeokeel 注入
// （第 3.3 节：schema 与 data 同层，注入边 schema → data）。
type Calculator interface {
	Recalc(ctx context.Context, tx pgx.Tx, app, table, objectID string, calcRev int, ids []uuid.UUID) error
}

// progress 是 migration_step.progress（备份、回填）。Total 是表的总行数（第一批时按 pg_class.reltuples 估计，
// 表未分析过时精确计数），供迁移进度页显示 rows / total；条件回填只处理其中满足条件的行，rows 可能小于 total。
type progress struct {
	Cursor string `json:"cursor,omitempty"`
	Rows   int64  `json:"rows"`
	Total  *int64 `json:"total,omitempty"`
	Done   bool   `json:"done"`
}

// withTotal 在 p.Total 为空时估计表 table（位于 app_<key>）的总行数。
func (r *run) withTotal(ctx context.Context, tx pgx.Tx, table string, p *progress) error {
	if p.Total != nil || table == "" {
		return nil
	}
	qual := pgx.Identifier{r.names.Schema, table}.Sanitize()
	var n int64
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT CASE WHEN reltuples >= 0 THEN reltuples::bigint ELSE -1 END
  FROM pg_class WHERE oid = to_regclass($1)), -1)`, qual).Scan(&n); err != nil {
		return fmt.Errorf("估计表行数: %w", err)
	}
	if n < 0 {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+qual).Scan(&n); err != nil {
			return fmt.Errorf("统计表行数: %w", err)
		}
	}
	p.Total = &n
	return nil
}

func parseProgress(b []byte) progress {
	var p progress
	if len(b) > 0 {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

func (r *run) saveProgress(ctx context.Context, tx pgx.Tx, seq int, p progress) error {
	b, _ := json.Marshal(p)
	_, err := tx.Exec(ctx, `UPDATE `+r.tbl("migration_step")+` SET progress = $3 WHERE migration_id = $1 AND seq = $2`, r.id, seq, b)
	return err
}

func (r *run) batchTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: r.names.MigratorRole, LockTimeout: BackfillLockTimeout,
		StatementTimeout: BackfillStmtTimeout}, fn)
}

func (r *run) batchSize() int {
	if r.e.BackfillBatch > 0 {
		return r.e.BackfillBatch
	}
	return DefaultBackfillBatch
}

func (r *run) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		d = DefaultBackfillSleep
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// isBatchTimeout：回填批次获取锁或执行超时（第 6.8.1 节：超时的批次跳过，下一轮再处理）。
func isBatchTimeout(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "55P03" || pe.Code == "57014")
}

// backfill 执行发布前回填（第 6.11.2 节）：Statements[0] 以游标 $1 与批大小 $2 取一批 ID，Statements[1] 按 ID 数组 $1 更新。
// 过渡触发器已保证新写入满足要求，一轮扫描即可；进度与批次在同一事务中写入，续跑从游标继续。
func (r *run) backfill(ctx context.Context, s sysdb.Step) error {
	prog := parseProgress(s.Progress)
	if prog.Done {
		return nil
	}
	table := r.planStep(s.Seq).Table
	skipped := 0
	for !prog.Done {
		next := prog
		err := r.batchTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			next = prog
			if err := r.withTotal(ctx, tx, table, &next); err != nil {
				return err
			}
			cursor := uuid.Nil
			if prog.Cursor != "" {
				cursor = uuid.MustParse(prog.Cursor)
			}
			rows, err := tx.Query(ctx, s.Statements[0], cursor, r.batchSize())
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				next.Done = true
			} else {
				tag, err := tx.Exec(ctx, s.Statements[1], ids)
				if err != nil {
					return err
				}
				next.Cursor, next.Rows = ids[len(ids)-1].String(), prog.Rows+tag.RowsAffected()
			}
			return r.saveProgress(ctx, tx, s.Seq, next)
		})
		switch {
		case isBatchTimeout(err) && skipped < maxSkippedBatches:
			skipped++
		case err != nil:
			return err
		default:
			prog, skipped = next, 0
			if err := r.e.fp("batch", s.Seq); err != nil {
				return err
			}
		}
		if !prog.Done {
			if err := r.sleep(ctx, r.e.BackfillSleep); err != nil {
				return err
			}
		}
	}
	return nil
}

// backup 备份小表（第 6.16 节）：以 owner 建表并清空（续跑时重新复制），再以 migrator（BYPASSRLS）复制数据并登记回收站，
// 进度与复制在同一事务中提交。
func (r *run) backup(ctx context.Context, s sysdb.Step) error {
	if parseProgress(s.Progress).Done {
		return nil
	}
	return store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: r.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		k := len(s.Statements) - 2
		for _, stmt := range s.Statements[:k] {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{r.names.MigratorRole}.Sanitize()); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, s.Statements[k])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, s.Statements[k+1]); err != nil {
			return err
		}
		rows := tag.RowsAffected()
		return r.saveProgress(ctx, tx, s.Seq, progress{Rows: rows, Total: &rows, Done: true})
	})
}

// backfillCalc 执行计算字段的发布后回填（第 6.11.1 节）：按主键 keyset 分页扫描 _calc_rev 落后的行，交给 Calculator；
// 一轮扫描后确认所有存活实例都已加载新快照，再扫一轮没有剩余行时把列的 Transition 改为 active（写入新快照，不发布 DSL）。
func (r *run) backfillCalc(ctx context.Context, s sysdb.Step, ps plan.Step) error {
	prog := parseProgress(s.Progress)
	if prog.Done {
		return nil
	}
	if r.e.Calc == nil {
		return errors.New("未配置计算字段回填器（Calculator），无法执行发布后回填")
	}
	sel := fmt.Sprintf(`SELECT "id" FROM %s WHERE "_calc_rev" < $1 AND "id" > $2 ORDER BY "id" LIMIT $3`,
		pgx.Identifier{r.names.Schema, ps.Table}.Sanitize())
	for {
		passRows := 0
		skipped := 0
		for {
			var n int
			next := prog
			err := r.batchTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
				next = prog
				if err := r.withTotal(ctx, tx, ps.Table, &next); err != nil {
					return err
				}
				cursor := uuid.Nil
				if prog.Cursor != "" {
					cursor = uuid.MustParse(prog.Cursor)
				}
				rows, err := tx.Query(ctx, sel, ps.CalcRev, cursor, r.batchSize())
				if err != nil {
					return err
				}
				ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
				if err != nil {
					return err
				}
				n = len(ids)
				if n == 0 {
					next.Cursor = ""
				} else {
					if err := r.e.Calc.Recalc(ctx, tx, r.key, ps.Table, ps.ObjectID, ps.CalcRev, ids); err != nil {
						return err
					}
					next.Cursor, next.Rows = ids[n-1].String(), prog.Rows+int64(n)
				}
				return r.saveProgress(ctx, tx, s.Seq, next)
			})
			if isBatchTimeout(err) && skipped < maxSkippedBatches {
				skipped++
				n = 1 // 跳过的批次下一轮再处理
			} else if err != nil {
				return err
			} else {
				prog = next
			}
			passRows += n
			if n == 0 {
				break
			}
			if err := r.e.fp("batch", s.Seq); err != nil {
				return err
			}
			if err := r.sleep(ctx, r.e.BackfillSleep); err != nil {
				return err
			}
		}
		loaded, err := r.instancesLoaded(ctx)
		if err != nil {
			return err
		}
		if loaded && passRows == 0 {
			return r.finishCalc(ctx, s, ps, prog)
		}
		if !loaded {
			wait := r.e.InstanceWait
			if wait == 0 {
				wait = DefaultInstanceWait
			}
			if err := r.sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
}

// instancesLoaded 检查所有 last_seen 在 30 秒内的实例的 loaded[app] ≥ 当前快照号（第 6.11.1 节第 3 步）。
func (r *run) instancesLoaded(ctx context.Context) (bool, error) {
	var snap int64
	err := r.ownerTx(ctx, 0, 0, func(ctx context.Context, tx pgx.Tx) error {
		st, err := sysdb.GetState(ctx, tx, r.names)
		if err == nil {
			snap = st.SnapshotNo
		}
		return err
	})
	if err != nil {
		return false, err
	}
	if r.e.InstancesLoaded != nil {
		return r.e.InstancesLoaded(ctx, r.key, snap)
	}
	var ok bool
	err = store.MigratorTx(ctx, r.e.Pool, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM platform.instance
 WHERE last_seen > now() - interval '30 seconds' AND coalesce((loaded ->> $1)::bigint, -1) < $2)`, r.key, snap).Scan(&ok)
	})
	return ok, err
}

// finishCalc 把表上 backfilling 的列改为 active，写入新快照（reason = backfill_done，快照号 + 1，不发布 DSL）并通知各实例。
func (r *run) finishCalc(ctx context.Context, s sysdb.Step, ps plan.Step, prog progress) error {
	return r.ownerTx(ctx, DDLLockTimeout, DDLStatementTimeout, func(ctx context.Context, tx pgx.Tx) error {
		if err := r.checkFence(ctx, tx); err != nil {
			return err
		}
		st, err := sysdb.LockState(ctx, tx, r.names)
		if err != nil {
			return err
		}
		snap, err := sysdb.GetSnapshot(ctx, tx, r.names, st.SnapshotNo)
		if err != nil {
			return err
		}
		m, err := physical.Unmarshal(snap.Model)
		if err != nil {
			return err
		}
		if t := m.Tables[ps.ObjectID]; t != nil && t.CalcRev == ps.CalcRev {
			for _, c := range t.Columns {
				if c.Transition == physical.TransitionBackfilling {
					c.Transition = physical.TransitionActive
				}
			}
		}
		if err := r.writeSnapshot(ctx, tx, st, m, "backfill_done"); err != nil {
			return err
		}
		prog.Done = true
		return r.saveProgress(ctx, tx, s.Seq, prog)
	})
}

// writeSnapshot 写入只改快照、不发布 DSL 的新快照（回填完成、漂移接受），并发送 snapshot_changed（第 6.10 节第 1 步）。
func (r *run) writeSnapshot(ctx context.Context, tx pgx.Tx, st *sysdb.State, m *physical.Model, reason string) error {
	return WriteSnapshot(ctx, tx, r.names, r.key, st, m, reason, &r.id, r.e.now())
}

// WriteSnapshot 在 tx 中写入新快照（快照号 + 1，dsl_version_no 沿用当前发布版本）、更新 current_state 并 NOTIFY snapshot_changed。
// 以应用 owner 执行。migrationID 可为空（漂移接受）。
func WriteSnapshot(ctx context.Context, tx pgx.Tx, names store.AppNames, key string, st *sysdb.State, m *physical.Model, reason string,
	migrationID *string, now time.Time) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	no := st.SnapshotNo + 1
	if err := sysdb.InsertSnapshot(ctx, tx, names, &sysdb.Snapshot{No: no, DSLVersionNo: st.PublishedVersionNo, MigrationID: migrationID,
		Reason: reason, Model: b, CreatedAt: now}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{names.SysSchema, "current_state"}.Sanitize()+` SET snapshot_no = $1, updated_at = $2`, no, now); err != nil {
		return err
	}
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventSnapshotChanged, App: key, Snapshot: no})
}
