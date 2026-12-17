package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	irun "github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/store"
)

// chaosV2 在 richV2 的基础上再加一个索引（CIC）与一个公式字段（发布后回填），使计划覆盖全部步骤种类。
var chaosV2 = addCustomerIndex(strings.Replace(richV2, "      phone:", "      score: {type: integer, title: 分, readOnly: true, x-zeokeel-formula: \"1\", x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E40B}\n      phone:", 1),
	"idx_01JF8Z6X3T8ZK4MNT9Q2W7E40C", "note", false)

func (a *testApp) chaosSetup() {
	a.ex.Calc = &fakeCalc{}
	a.ex.BackfillBatch = 1
	a.ex.BackfillSleep = time.Millisecond
	a.ex.InstancesLoaded = func(context.Context, string, int64) (bool, error) { return true, nil }
	a.publish(richV1)
	a.seedRich()
}

// dataDigest 返回 customer 表业务数据的规范化文本（按名称排序），用于比较中断与不中断的结果。
func (a *testApp) dataDigest() string {
	var out string
	a.rw(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT string_agg(concat_ws('|', name, phone, note, born, tags::text, vip, buddy IS NULL, score, _calc_rev,
		       _trash_t9q2w7e409), ';' ORDER BY name) FROM `+a.names.Schema+`.customer`).Scan(&out)
	})
	return out
}

// TestInterruptRecoveryAllOps：在覆盖全部步骤种类的计划中，每个步骤前、中（提交前）、后以及回填每批之后注入失败，
// 续跑后的结构、快照与数据与不中断时一致（第 17.2 节第 3 条）。
func TestInterruptRecoveryAllOps(t *testing.T) {
	ref := newTestApp(t)
	ref.chaosSetup()
	id, p := ref.prepare(chaosV2, richOpts)
	if err := ref.ex.Run(context.Background(), ref.key, id); err != nil {
		t.Fatalf("%v\n%s", err, p.Text())
	}
	ref.assertMatches()
	want, wantState := ref.dataDigest(), ref.state()
	kinds := map[string]bool{}
	for _, s := range p.Steps {
		kinds[s.Kind] = true
	}
	for _, k := range []string{plan.StepTransitionTrigger, plan.StepAddNotNull, plan.StepBackfill, plan.StepValidate, plan.StepCIC, plan.StepBackup,
		plan.StepTrashColumn, plan.StepTrashTable, plan.StepAlterType, plan.StepRename, plan.StepPublish, plan.StepBackfillCalc, plan.StepDropTrigger,
		plan.StepCheckValues, plan.StepCheckDangling, plan.StepAddForeignKey, plan.StepDropConstraint} {
		if !kinds[k] {
			t.Fatalf("计划缺少步骤种类 %s:\n%s", k, p.Text())
		}
	}
	for _, s := range p.Steps {
		for _, point := range []string{"before", "in", "after", "batch"} {
			if point == "batch" && s.Kind != plan.StepBackfill && s.Kind != plan.StepBackfillCalc {
				continue
			}
			t.Run(fmt.Sprintf("%02d_%s_%s", s.Seq, s.Kind, point), func(t *testing.T) {
				a := newTestApp(t)
				a.chaosSetup()
				id, _ := a.prepare(chaosV2, richOpts)
				fired := false
				a.ex.failpoint = func(pt string, seq int) error {
					if !fired && pt == point && seq == s.Seq {
						fired = true
						return errInjected
					}
					return nil
				}
				err := a.ex.Run(context.Background(), a.key, id)
				if !fired {
					t.Skip("该位置不适用于此步骤")
				}
				if !errors.Is(err, errInjected) {
					t.Fatalf("应返回注入的失败: %v", err)
				}
				for i := 0; i < 3; i++ { // 续跑（幂等：重复续跑无副作用）
					if err := a.ex.Run(context.Background(), a.key, id); err != nil {
						t.Fatalf("续跑: %v", err)
					}
				}
				if m := a.migration(id); m.Status != "completed" {
					t.Fatalf("续跑后迁移状态 = %s", m.Status)
				}
				if st := a.state(); st.SnapshotNo != wantState.SnapshotNo || *st.PublishedVersionNo != *wantState.PublishedVersionNo || st.OpenMigrationID != nil {
					t.Fatalf("续跑后状态 = %+v，期望 %+v", st, wantState)
				}
				a.assertMatches()
				if got := a.dataDigest(); got != want {
					t.Fatalf("数据不一致:\n%s\n期望:\n%s", got, want)
				}
			})
		}
	}
}

// TestProgressTotals：备份、回填步骤的 progress 都记录总行数 total（第 6 章迁移进度）。
func TestProgressTotals(t *testing.T) {
	a := newTestApp(t)
	a.chaosSetup()
	id, p := a.prepare(chaosV2, richOpts)
	if err := a.ex.Run(context.Background(), a.key, id); err != nil {
		t.Fatalf("%v\n%s", err, p.Text())
	}
	seen := 0
	for _, s := range a.steps(id) {
		switch s.Kind {
		case plan.StepBackfill, plan.StepBackup, plan.StepBackfillCalc:
			seen++
			var pr struct {
				Rows  int64  `json:"rows"`
				Total *int64 `json:"total"`
				Done  bool   `json:"done"`
			}
			if err := json.Unmarshal(s.Progress, &pr); err != nil || pr.Total == nil || *pr.Total < 0 || !pr.Done {
				t.Fatalf("步骤 %d %s 的进度 = %s", s.Seq, s.Kind, s.Progress)
			}
		}
	}
	if seen < 3 {
		t.Fatalf("计划中的进度步骤 = %d", seen)
	}
}

// TestConcurrentWrites：迁移过程中以每秒 200 次持续写入（旧版本运行时写入可能违反新约束的值），迁移结束后数据无丢失、
// 无不一致；写入失败率 < 0.1%（只允许重试一次后成功的 42703 类错误，第 17.2 节第 4 条、第 6.10 节第 5 条）。
func TestConcurrentWrites(t *testing.T) {
	a := newTestApp(t)
	a.chaosSetup()
	a.ex.BackfillSleep = 20 * time.Millisecond
	now := time.Now()
	for i := 0; i < 40; i++ {
		a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, tags) VALUES ($1, $2, $1, $2, $3, '{c}')`,
			now, a.actor, fmt.Sprintf("s%03d", i))
	}
	id, _ := a.prepare(chaosV2, richOpts)

	var ok, failed, retried atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	g, gctx := irun.WithContext(ctx)
	g.Go("writer", func(ctx context.Context) error {
		tick := time.NewTicker(5 * time.Millisecond) // 200 次 / 秒
		defer tick.Stop()
		for n := 0; ; n++ {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
			write := func() error {
				return store.InTx(context.Background(), a.env.Runtime, store.TxOptions{Role: a.names.RWRole, Session: store.SystemSession("t")},
					func(ctx context.Context, tx pgx.Tx) error {
						// 旧版本运行时：phone 为空、tags 含被删除的选项 c（由过渡触发器修正）；发布后（快照变化）新版本运行时写入合法值。
						var snap int64
						if err := tx.QueryRow(ctx, `SELECT snapshot_no FROM `+a.names.SysSchema+`.current_state`).Scan(&snap); err != nil {
							return err
						}
						var phone any
						tags := []string{"c", "b"}
						if snap > 1 {
							phone, tags = "w", []string{"a", "b"}
						}
						if snap > 1 {
							// 新版本运行时写入时自己计算公式字段并写当前的 _calc_rev（第 6.11.1 节），回填不会追不上。
							if n%2 == 0 {
								_, err := tx.Exec(ctx, `INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, phone, tags,
 score, _calc_rev) VALUES (now(), $1, now(), $1, $2, $3, $4, 1, 1)`, a.actor, fmt.Sprintf("w%05d", n), phone, tags)
								return err
							}
							_, err := tx.Exec(ctx, `UPDATE `+a.names.Schema+`.customer SET tags = $1, score = 1, _calc_rev = 1, updated_at = now() WHERE name = $2`,
								tags, fmt.Sprintf("s%03d", n%40))
							return err
						}
						if n%2 == 0 {
							_, err := tx.Exec(ctx, `INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, phone, tags)
VALUES (now(), $1, now(), $1, $2, $3, $4)`, a.actor, fmt.Sprintf("w%05d", n), phone, tags)
							return err
						}
						_, err := tx.Exec(ctx, `UPDATE `+a.names.Schema+`.customer SET tags = $1, updated_at = now() WHERE name = $2`, tags, fmt.Sprintf("s%03d", n%40))
						return err
					})
			}
			err := write()
			if retryable(err) {
				retried.Add(1)
				err = write()
			}
			if err != nil {
				failed.Add(1)
				t.Logf("写入失败: %v", err)
			} else {
				ok.Add(1)
			}
		}
	})
	time.Sleep(200 * time.Millisecond)
	runErr := a.ex.Run(gctx, a.key, id)
	time.Sleep(200 * time.Millisecond)
	cancel()
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	a.assertMatches()
	total := ok.Load() + failed.Load()
	if total < 50 || float64(failed.Load()) > float64(total)*0.001 {
		t.Fatalf("写入 %d 次，失败 %d 次，重试 %d 次", total, failed.Load(), retried.Load())
	}
	var rows, inserted, bad int
	a.scalar(`SELECT count(*) FROM `+a.names.Schema+`.customer`, &rows)
	a.scalar(`SELECT count(*) FROM `+a.names.Schema+`.customer WHERE name LIKE 'w%'`, &inserted)
	a.scalar(`SELECT count(*) FROM `+a.names.Schema+`.customer WHERE phone IS NULL OR 'c' = ANY (tags)`, &bad)
	if rows != 43+inserted || inserted == 0 || bad != 0 {
		t.Fatalf("行数 %d（写入 %d），不一致的行 %d", rows, inserted, bad)
	}
	t.Logf("写入 %d 次（重试 %d 次），插入 %d 行", total, retried.Load(), inserted)
}

// retryable：快照切换竞态导致的错误，重新加载后整笔重试一次（第 6.10 节第 5 条）。
func retryable(err error) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return false
	}
	switch pe.Code {
	case "42703", "42P01", "0A000", "42804":
		return true
	}
	return false
}
