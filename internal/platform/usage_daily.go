package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 永久日账本 usage_daily 与明细保留期（第 21.16.8 节，ADR-282）：由计费维护任务滚动汇总；
// 报表在整日范围内读日账本（水位之前）+ 明细（水位之后）。

//go:embed usage_daily.sql
var usageDailySQLText string

var usageDailySQL = parseNamedSQL(usageDailySQLText)

func usageDailyQ(name string) string { return namedQ(usageDailySQL, "usage_daily.sql", name) }

const (
	// SettingUsageDailyThrough 是日账本水位（YYYY-MM-DD，平台时区）：此日之前的日子已汇入日账本（只读，维护任务写）。
	SettingUsageDailyThrough = "billing.usage_daily_through"
	// SettingUsageRetentionDays 是用量明细保留天数（默认 760 天≈25 个月；0 = 永久保留）。
	SettingUsageRetentionDays = "billing.usage_retention_days"

	defaultUsageRetentionDays = 760
	// usageDailyRefreshDays 是每轮重算的水位前天数（吸收迟到的结算与超时回收）。
	usageDailyRefreshDays = 2
	maxUsageRetentionDays = 36500
	minUsageRetentionDays = 30 // 保证清理的明细早于重算窗口（水位前 2 天），日账本不会丢数据
)

// UsageDailyResult 是一次日账本汇总的结果。
type UsageDailyResult struct {
	From           string `json:"from"`           // 本轮重算的起始日
	Through        string `json:"through"`        // 新水位
	Rows           int64  `json:"rows"`           // 写入的日账本行数
	DeletedDetails int64  `json:"deletedDetails"` // 按保留期删除的明细行数
}

func validateUsageRetention(v any) string {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || (f != 0 && (f < minUsageRetentionDays || f > maxUsageRetentionDays)) {
		return "必须是 0（永久保留）或 30–36500 的整数"
	}
	return ""
}

func usageRetentionDaysTx(ctx context.Context, tx pgx.Tx) (int, error) {
	raw, err := store.GetSetting(ctx, tx, SettingUsageRetentionDays)
	if errors.Is(err, store.ErrNotFound) {
		return defaultUsageRetentionDays, nil
	}
	if err != nil {
		return 0, err
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil || n < 0 {
		return defaultUsageRetentionDays, nil
	}
	return n, nil
}

// usageDailyThroughTx 读取水位；未汇总过时 ok=false。
func usageDailyThroughTx(ctx context.Context, tx pgx.Tx) (time.Time, bool, error) {
	v, err := settingStr(ctx, tx, SettingUsageDailyThrough)
	if err != nil || v == "" {
		return time.Time{}, false, err
	}
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, false, nil
	}
	return d, true, nil
}

// RollupUsageDaily 汇总日账本并按保留期清理明细（计费维护任务每 10 分钟调用，幂等）。
// 首次运行回填全部历史；之后每轮重算 "水位前 2 天至今天"。水位推进到今天（平台时区）。
func (s *Service) RollupUsageDaily(ctx context.Context) (UsageDailyResult, error) {
	var res UsageDailyResult
	tz := s.summaryLoc()
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return res, fmt.Errorf("平台时区 %s: %w", tz, err)
	}
	n := s.d.Now().In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 多实例同时运行时串行化（同一轮只需一个实例完成）。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('platform.usage_daily'))`); err != nil {
			return err
		}
		through, ok, err := usageDailyThroughTx(ctx, tx)
		if err != nil {
			return err
		}
		from := today
		if ok {
			from = through.AddDate(0, 0, -usageDailyRefreshDays)
		} else {
			var first *time.Time
			if err := tx.QueryRow(ctx, usageDailyQ("first_day"), tz).Scan(&first); err != nil {
				return fmt.Errorf("读取最早用量: %w", err)
			}
			if first != nil && first.Before(from) {
				from = *first
			}
		}
		if from.After(today) {
			from = today
		}
		fromS := from.Format("2006-01-02")
		if _, err := tx.Exec(ctx, usageDailyQ("delete_from"), fromS); err != nil {
			return fmt.Errorf("清除待重算的日账本: %w", err)
		}
		tag, err := tx.Exec(ctx, usageDailyQ("rollup_from"), fromS, tz)
		if err != nil {
			return fmt.Errorf("汇总日账本: %w", err)
		}
		res.From, res.Through, res.Rows = fromS, today.Format("2006-01-02"), tag.RowsAffected()
		if err := store.PutSetting(ctx, tx, SettingUsageDailyThrough, res.Through, "", s.d.Now()); err != nil {
			return err
		}
		days, err := usageRetentionDaysTx(ctx, tx)
		if err != nil {
			return err
		}
		if days > 0 {
			days = max(days, minUsageRetentionDays)
			cutoff := today.AddDate(0, 0, -days).Format("2006-01-02")
			tag, err := tx.Exec(ctx, usageDailyQ("delete_expired"), cutoff, tz)
			if err != nil {
				return fmt.Errorf("清理过期用量明细: %w", err)
			}
			res.DeletedDetails = tag.RowsAffected()
		}
		return nil
	})
	return res, err
}
