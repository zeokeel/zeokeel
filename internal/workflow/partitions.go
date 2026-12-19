package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/store"
)

// partitionSpec 描述一张分区表的维护策略（第 4.5.5 节）。
type partitionSpec struct {
	schema, table string
	monthly       bool
	ahead         int           // 预建的未来周期数（月或天）
	keep          time.Duration // 0 表示不自动删除
	owner         string
}

const defaultAuditRetentionDays = 365

func (e *Engine) auditRetention(ctx context.Context) time.Duration {
	return e.retentionDays(ctx, "audit.retention_days", defaultAuditRetentionDays)
}

// retentionDays 读取保留天数设置（缺省、无法解析或非正数时取 def）。
func (e *Engine) retentionDays(ctx context.Context, key string, def int) time.Duration {
	days := def
	_ = e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, key)
		if err == nil && len(raw) > 0 {
			var d int
			if json.Unmarshal(raw, &d) == nil && d > 0 {
				days = d
			}
		}
		return nil
	})
	return time.Duration(days) * 24 * time.Hour
}

// maintainPartitions 创建未来分区并删除过期分区（每天 03:30，migrator 池，以表 owner 执行）。
func (e *Engine) maintainPartitions(ctx context.Context) error {
	if e.d.Migrator == nil {
		return errors.New("分区维护需要 migrator 池")
	}
	audit := e.auditRetention(ctx)
	specs := []partitionSpec{
		{schema: "platform", table: "audit", monthly: true, ahead: 3, keep: audit, owner: store.RolePlatformOwner},
		{schema: "platform", table: "call_log", ahead: 7, keep: 30 * 24 * time.Hour, owner: store.RolePlatformOwner},
		// 助理行为记录（第 21.17.2 节，ADR-476）：按月，保留 agent.activity_retention_days（默认 180 天）
		{schema: "platform", table: "agent_activity", monthly: true, ahead: 3, keep: e.retentionDays(ctx, "agent.activity_retention_days", 180), owner: store.RolePlatformOwner},
	}
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return err
	}
	var tests []store.AppNames
	for _, app := range apps {
		n, err := store.AppNamesFor(app)
		if err != nil {
			continue
		}
		specs = append(specs, appPartitionSpecs(n, audit)...)
		if n.Env.IsTest() {
			tests = append(tests, n)
		}
	}
	now := e.d.Now().UTC()
	var errs []error
	for _, n := range tests {
		if err := e.purgeInterceptedEffects(ctx, n, now); err != nil {
			e.d.Logger.Error("清理拦截记录失败", "app", n.Ref, "err", err)
			errs = append(errs, fmt.Errorf("%s.intercepted_effect: %w", n.SysSchema, err))
		}
	}
	for _, s := range specs {
		if err := e.maintainTable(ctx, s, now); err != nil {
			e.d.Logger.Error("分区维护失败", "table", s.schema+"."+s.table, "err", err)
			errs = append(errs, fmt.Errorf("%s.%s: %w", s.schema, s.table, err))
		}
	}
	return errors.Join(errs...)
}

func periodStart(t time.Time, monthly bool) time.Time {
	if monthly {
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func periodNext(t time.Time, monthly bool, k int) time.Time {
	if monthly {
		return t.AddDate(0, k, 0)
	}
	return t.AddDate(0, 0, k)
}

func partitionName(table string, start time.Time, monthly bool) string {
	if monthly {
		return table + "_" + start.Format("200601")
	}
	return table + "_" + start.Format("20060102")
}

func (e *Engine) maintainTable(ctx context.Context, s partitionSpec, now time.Time) error {
	qualified := s.schema + "." + s.table
	var expired []string
	err := store.MigratorTx(ctx, e.d.Migrator, store.MigratorTxOptions{Role: s.owner, LockTimeout: 5 * time.Second}, func(ctx context.Context, tx pgx.Tx) error {
		var partitioned bool
		if err := tx.QueryRow(ctx, cq.Q("is_partitioned"), qualified).Scan(&partitioned); err != nil {
			return err
		}
		if !partitioned {
			return nil // 表不存在或不是分区表（例如应用尚未迁移）
		}
		start := periodStart(now, s.monthly)
		for k := 0; k <= s.ahead; k++ {
			from, to := periodNext(start, s.monthly, k), periodNext(start, s.monthly, k+1)
			name := pgx.Identifier{s.schema, partitionName(s.table, from, s.monthly)}.Sanitize()
			sql := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`, name,
				pgx.Identifier{s.schema, s.table}.Sanitize(), from.Format("2006-01-02 15:04:05+00"), to.Format("2006-01-02 15:04:05+00"))
			if _, err := tx.Exec(ctx, sql); err != nil {
				return fmt.Errorf("创建分区 %s: %w", name, err)
			}
		}
		if s.keep <= 0 {
			return nil
		}
		rows, err := tx.Query(ctx, cq.Q("partitions"), qualified)
		if err != nil {
			return err
		}
		defer rows.Close()
		cutoff := now.Add(-s.keep)
		for rows.Next() {
			var name, bound string
			if err := rows.Scan(&name, &bound); err != nil {
				return err
			}
			suffix, ok := strings.CutPrefix(name, s.table+"_")
			if !ok {
				continue
			}
			layout := "20060102"
			if s.monthly {
				layout = "200601"
			}
			from, err := time.Parse(layout, suffix)
			if err != nil {
				continue
			}
			if !periodNext(from, s.monthly, 1).After(cutoff) {
				expired = append(expired, name)
			}
		}
		return rows.Err()
	})
	if err != nil || len(expired) == 0 {
		return err
	}
	pool, ok := e.d.Migrator.(*pgxpool.Pool)
	if !ok {
		return errors.New("删除过期分区需要 migrator 连接池")
	}
	// 先在独占连接上 DETACH … CONCURRENTLY（不能在事务块中执行），再删除（第 4.5.5 节、第 15.10 节）
	return store.WithExclusiveConn(ctx, pool, store.ExclusiveConnOptions{Role: s.owner, LockTimeout: 5 * time.Second}, func(ctx context.Context, conn *pgx.Conn) error {
		for _, name := range expired {
			part := pgx.Identifier{s.schema, name}.Sanitize()
			if _, err := conn.Exec(ctx, `ALTER TABLE `+pgx.Identifier{s.schema, s.table}.Sanitize()+` DETACH PARTITION `+part+` CONCURRENTLY`); err != nil {
				return fmt.Errorf("分离分区 %s: %w", name, err)
			}
			if _, err := conn.Exec(ctx, `DROP TABLE `+part); err != nil {
				return fmt.Errorf("删除分区 %s: %w", name, err)
			}
			e.d.Logger.Info("已删除过期分区", "partition", s.schema+"."+name)
		}
		return nil
	})
}

// TestEnvRetention 是测试环境审计与拦截记录的保留期（第 6.20.4 节、第 11.9 节）。
const TestEnvRetention = 30 * 24 * time.Hour

// appPartitionSpecs 返回应用审计与变更历史的分区维护规格；测试环境的审计保留 30 天（不取 audit.retention_days）。
func appPartitionSpecs(n store.AppNames, audit time.Duration) []partitionSpec {
	if n.Env.IsTest() {
		audit = TestEnvRetention
	}
	return []partitionSpec{
		{schema: n.SysSchema, table: "audit", monthly: true, ahead: 3, keep: audit, owner: n.OwnerRole},
		{schema: n.SysSchema, table: "record_history", monthly: true, ahead: 3, owner: n.OwnerRole},
	}
}

// purgeInterceptedEffects 以测试环境 owner 删除 30 天前的 intercepted_effect（运行时角色只有 SELECT、INSERT）。
func (e *Engine) purgeInterceptedEffects(ctx context.Context, n store.AppNames, now time.Time) error {
	return store.MigratorTx(ctx, e.d.Migrator, store.MigratorTxOptions{Role: n.OwnerRole, LockTimeout: 5 * time.Second},
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sqlq("intercepted_effect_purge", n), now.Add(-TestEnvRetention))
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == pgerrcode.UndefinedTable {
				return nil
			}
			return err
		})
}
