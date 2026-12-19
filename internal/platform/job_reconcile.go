package platform

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// 业务状态行与后台任务的对账（ADR-474）：知识库整理（platform.kb_compile）与离职交接（platform.handover）各有一行业务状态，
// 由 platform.job 推进。任务最终失败（重试用尽、租约过期回收、被取消）或被清理后，业务行会一直停在 queued / running：
// 整理请求一直合并到孤儿行、同一人无法再发起交接。维护任务定期把这些行改为 failed 并写原因，之后可以重新排队。

//go:embed job_reconcile.sql
var jobReconcileSQLText string

var jobReconcileSQL = parseNamedSQL(jobReconcileSQLText)

func jobReconcileQ(name string) string {
	return namedQ(jobReconcileSQL, "job_reconcile.sql", name)
}

// CountJobRowOrphans 返回关联任务已结束或不存在、但业务行仍为 queued / running 的行数（doctor / readyz 的队列健康检查用）。
func (s *Service) CountJobRowOrphans(ctx context.Context) (int, error) {
	var n int
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, err = CountJobRowOrphansTx(ctx, tx)
		return err
	})
	return n, err
}

// CountJobRowOrphansTx 同 CountJobRowOrphans，在调用方的事务中执行（以 zeokeel_platform_rw，doctor 使用）。
func CountJobRowOrphansTx(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, jobReconcileQ("orphan_count")).Scan(&n); err != nil {
		return 0, fmt.Errorf("统计任务对账不一致: %w", err)
	}
	return n, nil
}

// ReconcileJobRows 把孤儿业务行改为 failed（写原因），返回修正的行数（维护任务 job_row_reconcile 调用）。
func (s *Service) ReconcileJobRows(ctx context.Context) (int, error) {
	var n int64
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		for _, q := range []string{"kb_compile_fail_orphans", "handover_fail_orphans"} {
			tag, err := tx.Exec(ctx, jobReconcileQ(q), now)
			if err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
			n += tag.RowsAffected()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("任务对账: %w", err)
	}
	return int(n), nil
}
