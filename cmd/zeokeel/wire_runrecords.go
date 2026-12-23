package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// taskRunRecords 是运行记录保留的系统定时任务（ADR-527）：每天删除超过 retention.records_days 的运行记录。
const (
	taskRunRecords = "run_records_retention"
	cronRunRecords = "50 4 * * *"
)

// runRecordsPurger 由 *platform.Service 实现。
type runRecordsPurger interface {
	PurgeRunRecords(ctx context.Context) (platform.RunRecordsPurgeResult, error)
}

// runRecordsHook 返回运行记录清理任务；重复执行无副作用。
func runRecordsHook(p runRecordsPurger, log *slog.Logger) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if p == nil {
			return nil
		}
		res, err := p.PurgeRunRecords(ctx)
		if err != nil {
			return fmt.Errorf("运行记录清理: %w", err)
		}
		var total int64
		for _, n := range res.Deleted {
			total += n
		}
		if log != nil && total > 0 {
			log.Info("运行记录清理完成", "days", res.Days, "deleted", res.Deleted)
		}
		return nil
	}
}
