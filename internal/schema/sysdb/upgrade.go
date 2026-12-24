package sysdb

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed upgrade.sql
var upgradeSQL string

// UpgradeSystemTables 以应用 owner 把已存在应用的系统表补齐到当前结构（zeokeel upgrade 的 "应用系统表升级"，第 15.4 节）：
// 执行 upgrade.sql 中可重复执行的语句，预建审计与变更历史的兜底分区和当前起 3 个月的分区（ADR-525），
// 并启用审计哈希链（EnsureAuditChain）。tx 为迁移器事务，结束时角色为应用 owner。
func UpgradeSystemTables(ctx context.Context, tx pgx.Tx, key string) error {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+ident(n.OwnerRole)); err != nil {
		return fmt.Errorf("切换到 %s: %w", n.OwnerRole, err)
	}
	sql := strings.NewReplacer("{{sys}}", ident(n.SysSchema), "{{rw}}", ident(n.RWRole)).Replace(upgradeSQL)
	if _, err := tx.Exec(ctx, sql); err != nil {
		return fmt.Errorf("升级应用 %s 的系统表: %w", key, err)
	}
	if err := store.EnsureAppHashPartitions(ctx, tx, n.SysSchema); err != nil {
		return fmt.Errorf("升级应用 %s 的哈希分区: %w", key, err)
	}
	for _, p := range store.AppPartitions(n.SysSchema) {
		if err := store.EnsurePartitions(ctx, tx, p, time.Now(), p.Ahead); err != nil {
			return fmt.Errorf("升级应用 %s 的分区: %w", key, err)
		}
	}
	return execChainDDL(ctx, tx, key)
}
