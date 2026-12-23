package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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

func (s partitionSpec) partition() store.PartitionTable {
	return store.PartitionTable{Schema: s.schema, Table: s.table, Monthly: s.monthly, Ahead: s.ahead}
}

const (
	defaultAuditRetentionDays = 365
	// MinNetworkLogRetentionDays 是网络日志（审计、调用日志、出网记录、助理行为记录）的最短保留天数：
	// 《网络安全法》第二十一条要求留存相关网络日志不少于六个月（ADR-525）。设置低于此值时按此值执行。
	MinNetworkLogRetentionDays = 180
	// DefaultNetworkLogRetentionDays 是调用日志、出网记录、助理行为记录的默认保留天数。
	DefaultNetworkLogRetentionDays = 180
)

func (e *Engine) auditRetention(ctx context.Context) time.Duration {
	return e.networkLogRetention(ctx, "audit.retention_days", defaultAuditRetentionDays)
}

// networkLogRetention 读取网络日志的保留天数设置：缺省或无法解析时取 def；0 表示永久保留（返回 0）；
// 其他值不低于 MinNetworkLogRetentionDays（ADR-525）。
func (e *Engine) networkLogRetention(ctx context.Context, key string, def int) time.Duration {
	days := def
	_ = e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, key)
		if err == nil && len(raw) > 0 {
			var d int
			if json.Unmarshal(raw, &d) == nil && d >= 0 {
				days = d
			}
		}
		return nil
	})
	if days == 0 {
		return 0
	}
	return clampNetworkLog(time.Duration(days) * 24 * time.Hour)
}

func clampNetworkLog(d time.Duration) time.Duration {
	return max(d, MinNetworkLogRetentionDays*24*time.Hour)
}

// platformKeep 返回平台分区表的保留期（ADR-525）：审计取 audit.retention_days（默认 365），
// 调用日志取 call_log.retention_days、助理行为记录取 agent.activity_retention_days（默认 180），
// 出网记录取配置 runtime.egress.retention_days（默认 180）；都不低于 180 天。
func (e *Engine) platformKeep(ctx context.Context, table string, audit time.Duration) time.Duration {
	switch table {
	case "audit":
		return audit
	case "call_log":
		return e.networkLogRetention(ctx, "call_log.retention_days", DefaultNetworkLogRetentionDays)
	case "agent_activity":
		return e.networkLogRetention(ctx, "agent.activity_retention_days", DefaultNetworkLogRetentionDays)
	case "sandbox_egress":
		days := e.d.EgressRetentionDays
		if days <= 0 {
			days = DefaultNetworkLogRetentionDays
		}
		return clampNetworkLog(time.Duration(days) * 24 * time.Hour)
	}
	return 0
}

// partitionSpecs 返回平台（store.PlatformPartitions，ADR-525）与全部 active 应用的分区维护规格，以及测试环境应用。
func (e *Engine) partitionSpecs(ctx context.Context) ([]partitionSpec, []store.AppNames, error) {
	audit := e.auditRetention(ctx)
	var specs []partitionSpec
	for _, p := range store.PlatformPartitions {
		specs = append(specs, partitionSpec{schema: p.Schema, table: p.Table, monthly: p.Monthly, ahead: p.Ahead,
			keep: e.platformKeep(ctx, p.Table, audit), owner: store.RolePlatformOwner})
	}
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return nil, nil, err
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
	return specs, tests, nil
}

// EnsurePartitions 只补建全部分区表的兜底分区与预建分区，不删除过期分区（启动时执行，ADR-525）。
func (e *Engine) EnsurePartitions(ctx context.Context) error {
	if e.d.Migrator == nil {
		return errors.New("分区维护需要 migrator 池")
	}
	specs, _, err := e.partitionSpecs(ctx)
	if err != nil {
		return err
	}
	now := e.d.Now().UTC()
	var errs []error
	for _, s := range specs {
		s.keep = 0
		if err := e.maintainTable(ctx, s, now); err != nil {
			errs = append(errs, fmt.Errorf("%s.%s: %w", s.schema, s.table, err))
		}
	}
	return errors.Join(errs...)
}

// maintainPartitions 为全部分区表预建分区、删除过期分区（每天 03:30，migrator 池，以表 owner 执行）。
func (e *Engine) maintainPartitions(ctx context.Context) error {
	if e.d.Migrator == nil {
		return errors.New("分区维护需要 migrator 池")
	}
	specs, tests, err := e.partitionSpecs(ctx)
	if err != nil {
		return err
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

// maintainTable 预建分区，再逐个删除过期分区（每个分区一个短事务，lock_timeout 5 秒，拿不到锁的下次再删），
// 最后分批删除兜底分区中的过期行。
func (e *Engine) maintainTable(ctx context.Context, s partitionSpec, now time.Time) error {
	pt := s.partition()
	opts := store.MigratorTxOptions{Role: s.owner, LockTimeout: 5 * time.Second}
	var expired []string
	var present bool
	err := store.MigratorTx(ctx, e.d.Migrator, opts, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := store.IsPartitioned(ctx, tx, pt.Qualified())
		if err != nil || !ok {
			return err // 表不存在或不是分区表（例如应用尚未迁移）
		}
		present = true
		if err := store.EnsurePartitions(ctx, tx, pt, now, pt.Ahead); err != nil {
			return err
		}
		if s.keep <= 0 {
			return nil
		}
		expired, err = store.ExpiredPartitions(ctx, tx, pt, now.Add(-s.keep))
		return err
	})
	if err != nil || !present || s.keep <= 0 {
		return err
	}
	var errs []error
	for _, name := range expired {
		err := store.MigratorTx(ctx, e.d.Migrator, opts, func(ctx context.Context, tx pgx.Tx) error {
			return store.DropPartition(ctx, tx, pt, name)
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		e.d.Logger.Info("已删除过期分区", "partition", s.schema+"."+name)
	}
	err = store.MigratorTx(ctx, e.d.Migrator, opts, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.PurgeDefaultPartition(ctx, tx, pt, now.Add(-s.keep), 10000)
		return err
	})
	return errors.Join(append(errs, err)...)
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
