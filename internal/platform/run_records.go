package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

// 运行记录保留（ADR-527）：通知、已结束的待办、连接器调用、沙箱执行结果、运行时事件、定时任务运行记录、
// "总是允许" 规则命中记录超过 retention.records_days（默认 180 天；0 = 永久保留；其余不少于 30 天）后由
// 系统任务 run_records_retention 按批删除。助理对话、任务与回合记录不在此列（不自动删除）。

//go:embed run_records.sql
var runRecordsSQL string

var runRecordsQ = sqlfile.ParseWith(runRecordsSQL, sqlfile.Options{StripComments: true})

const (
	// SettingRecordsRetentionDays 是运行记录保留天数设置。
	SettingRecordsRetentionDays = "retention.records_days"
	// DefaultRecordsRetentionDays / MinRecordsRetentionDays 是默认与最短保留天数。
	DefaultRecordsRetentionDays = 180
	MinRecordsRetentionDays     = 30
	runRecordsBatch             = 5000
)

// runRecordTables 是清理的表（结果中的键）与对应的语句名，按顺序执行。
var runRecordTables = []struct{ key, query string }{
	{"notification", "purge_notification"},
	{"todo", "purge_todo"},
	{"connector_call", "purge_connector_call"},
	{"sandbox_exec_result", "purge_sandbox_exec_result"},
	{"user_runtime_event", "purge_user_runtime_event"},
	{"agent_routine_run", "purge_agent_routine_run"},
	{"agent_auto_rule_hit", "purge_agent_auto_rule_hit"},
}

// RunRecordsPurgeResult 是一次清理按表的删除行数。
type RunRecordsPurgeResult struct {
	Days    int
	Deleted map[string]int64
}

// recordsRetentionDays 读取运行记录保留天数：缺省或无法解析取默认值；0 为永久保留；1–29 按 30 天执行。
func (s *Service) recordsRetentionDays(ctx context.Context) (int, error) {
	days := DefaultRecordsRetentionDays
	err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, SettingRecordsRetentionDays)
		if errors.Is(err, store.ErrNotFound) {
			return nil // 未设置时取默认值
		}
		if err != nil {
			return err
		}
		var d int
		if json.Unmarshal(raw, &d) == nil && d >= 0 {
			days = d
		}
		return nil
	})
	if days > 0 {
		days = max(days, MinRecordsRetentionDays)
	}
	return days, err
}

// PurgeRunRecords 删除超过保留天数的运行记录；每批一个短事务，避免长时间持锁。
func (s *Service) PurgeRunRecords(ctx context.Context) (RunRecordsPurgeResult, error) {
	days, err := s.recordsRetentionDays(ctx)
	res := RunRecordsPurgeResult{Days: days, Deleted: map[string]int64{}}
	if err != nil || days == 0 {
		return res, err
	}
	cutoff := s.d.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, tb := range runRecordTables {
		q := namedQ(runRecordsQ, "run_records.sql", tb.query)
		for {
			var n int64
			if err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
				tag, err := tx.Exec(ctx, q, cutoff, runRecordsBatch)
				n = tag.RowsAffected()
				return err
			}); err != nil {
				return res, fmt.Errorf("清理运行记录 %s: %w", tb.key, err)
			}
			res.Deleted[tb.key] += n
			if n < runRecordsBatch {
				break
			}
			if err := ctx.Err(); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

// recordsRetentionError 校验运行记录保留天数：0（永久）或不小于 30 的整数。
func recordsRetentionError(v any) string {
	f, ok := v.(float64)
	if !ok || f != float64(int64(f)) || f < 0 {
		return "必须是 0（永久保留）或不小于 30 的整数"
	}
	if f != 0 && f < MinRecordsRetentionDays {
		return "不得少于 30 天"
	}
	return ""
}
