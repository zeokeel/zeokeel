package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	platformmigrations "github.com/zeokeel/zeokeel/migrations/platform"
)

// Migration 是一个平台库结构迁移文件（migrations/platform/NNNN_name.up.sql）。
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum string // 内容的 SHA-256（十六进制）
}

// AppliedMigration 是 platform.schema_migration 中的一行。
type AppliedMigration struct {
	Version  int
	Checksum string
}

// 平台库结构版本兼容性错误（第 3.5、15.4 节）。
var (
	ErrSchemaNotInitialized = errors.New("平台库尚未初始化，请运行 zeokeel init")
	ErrSchemaTooOld         = errors.New("平台库结构版本低于二进制要求，请运行 zeokeel upgrade")
	ErrSchemaTooNew         = errors.New("平台库结构属于更高的大版本，当前二进制不能使用")
	ErrSchemaChecksum       = errors.New("已执行的平台库迁移与二进制中的文件内容不一致（迁移文件只增不改）")
)

// MigrationsPerMajor：迁移版本号的千位表示平台大版本（版本号 / 1000），
// 同一大版本内的迁移只做加法（第 15.4 节）。
const MigrationsPerMajor = 1000

// SchemaMajor 返回迁移版本所属的大版本。
func SchemaMajor(version int) int { return version / MigrationsPerMajor }

var migrationNameRe = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.up\.sql$`)

// LoadMigrations 读取 fsys 根目录下的 NNNN_name.up.sql，按版本排序；版本必须从 1 起连续且不重复。
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("读取迁移目录: %w", err)
	}
	seen := map[int]string{}
	var out []Migration
	for _, e := range entries {
		m := migrationNameRe.FindStringSubmatch(e.Name())
		if e.IsDir() || m == nil {
			continue
		}
		v, _ := strconv.Atoi(m[1])
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("迁移版本 %d 重复: %s 与 %s", v, prev, e.Name())
		}
		seen[v] = e.Name()
		raw, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("读取迁移 %s: %w", e.Name(), err)
		}
		sum := sha256.Sum256(raw)
		out = append(out, Migration{Version: v, Name: m[2], SQL: string(raw), Checksum: hex.EncodeToString(sum[:])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("迁移版本不连续：期望 %04d，得到 %04d", i+1, m.Version)
		}
	}
	return out, nil
}

// PlatformMigrations 返回二进制内嵌的平台库迁移。
func PlatformMigrations() ([]Migration, error) { return LoadMigrations(platformmigrations.FS) }

// compareSchemaVersion 按第 3.5 节第 3 步与第 15.4 节判断兼容性。
// checksumMatches 判断已登记的迁移校验和是否与当前二进制一致：允许旧项目名校验和（legacyMigrationChecksums），
// 以便已有部署在改名后原地升级；升级成功后由 normalizeLegacyChecksums 回写为新校验和。
func checksumMatches(m Migration, applied string) bool {
	return applied == m.Checksum || applied == legacyMigrationChecksums[m.Version]
}

func compareSchemaVersion(bin []Migration, applied []AppliedMigration) error {
	if len(applied) == 0 {
		return ErrSchemaNotInitialized
	}
	have := map[int]string{}
	maxDB := 0
	for _, a := range applied {
		have[a.Version] = a.Checksum
		if a.Version > maxDB {
			maxDB = a.Version
		}
	}
	maxBin := 0
	for _, m := range bin {
		sum, ok := have[m.Version]
		if !ok {
			return fmt.Errorf("%w（缺少版本 %04d）", ErrSchemaTooOld, m.Version)
		}
		if !checksumMatches(m, sum) {
			return fmt.Errorf("%w（版本 %04d）", ErrSchemaChecksum, m.Version)
		}
		maxBin = m.Version
	}
	if maxDB > maxBin && SchemaMajor(maxDB) != SchemaMajor(maxBin) {
		return fmt.Errorf("%w（库 %04d，二进制 %04d）", ErrSchemaTooNew, maxDB, maxBin)
	}
	return nil
}

// AppliedMigrations 读取 platform.schema_migration；表不存在时返回空。
func AppliedMigrations(ctx context.Context, q DBTX) ([]AppliedMigration, error) {
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('platform.schema_migration') IS NOT NULL`).Scan(&exists); err != nil {
		return nil, fmt.Errorf("检查 schema_migration: %w", err)
	}
	if !exists {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT version, checksum FROM platform.schema_migration ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("读取 schema_migration: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AppliedMigration, error) {
		var a AppliedMigration
		err := r.Scan(&a.Version, &a.Checksum)
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("读取 schema_migration: %w", err)
	}
	return out, nil
}

// CheckSchemaVersion 检查平台库结构版本与 bin 兼容（启动第 3 步、doctor）。
// q 必须能读取 platform.schema_migration（zeokeel_platform_rw 或属主）。
func CheckSchemaVersion(ctx context.Context, q DBTX, bin []Migration) error {
	applied, err := AppliedMigrations(ctx, q)
	if err != nil {
		return err
	}
	return compareSchemaVersion(bin, applied)
}

// PendingMigrations 返回尚未执行的迁移（zeokeel upgrade --dry-run）。conn 以 zeokeel_admin 连接，
// 在只读事务中切换到 zeokeel_platform_owner 读取。
func PendingMigrations(ctx context.Context, conn Beginner, bin []Migration) ([]Migration, error) {
	var out []Migration
	err := runTx(ctx, conn, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+RolePlatformOwner); err != nil {
			return fmt.Errorf("切换到 %s: %w", RolePlatformOwner, err)
		}
		applied, err := AppliedMigrations(ctx, tx)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			return ErrSchemaNotInitialized
		}
		out, err = pending(bin, applied)
		return err
	})
	return out, err
}

func pending(bin []Migration, applied []AppliedMigration) ([]Migration, error) {
	have := map[int]string{}
	for _, a := range applied {
		have[a.Version] = a.Checksum
	}
	var out []Migration
	for _, m := range bin {
		sum, ok := have[m.Version]
		switch {
		case !ok:
			out = append(out, m)
		case !checksumMatches(m, sum):
			return nil, fmt.Errorf("%w（版本 %04d）", ErrSchemaChecksum, m.Version)
		}
	}
	return out, nil
}

// normalizeLegacyChecksums 把已有库中登记的旧项目名校验和回写为当前二进制的校验和（仅当已应用版本命中旧校验和）。
func normalizeLegacyChecksums(ctx context.Context, tx pgx.Tx, bin []Migration, applied []AppliedMigration) error {
	byVersion := make(map[int]Migration, len(bin))
	for _, m := range bin {
		byVersion[m.Version] = m
	}
	for _, a := range applied {
		m, ok := byVersion[a.Version]
		if !ok || a.Checksum == m.Checksum || a.Checksum != legacyMigrationChecksums[a.Version] {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.schema_migration SET checksum = $2 WHERE version = $1`,
			a.Version, m.Checksum); err != nil {
			return fmt.Errorf("回写迁移 %04d 的校验和: %w", a.Version, err)
		}
	}
	return nil
}

// applyMigrations 在 tx 中依次执行迁移并登记；调用方已 SET LOCAL ROLE zeokeel_platform_owner。
func applyMigrations(ctx context.Context, tx pgx.Tx, ms []Migration) error {
	for _, m := range ms {
		if _, err := tx.Exec(ctx, m.SQL); err != nil {
			return fmt.Errorf("执行平台库迁移 %04d_%s: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.schema_migration (version, name, checksum) VALUES ($1, $2, $3)`,
			m.Version, m.Name, m.Checksum); err != nil {
			return fmt.Errorf("登记平台库迁移 %04d: %w", m.Version, err)
		}
	}
	return nil
}

// UpgradePlatform 执行尚未执行的平台库迁移（zeokeel upgrade）。conn 以 zeokeel_admin 连接；
// 全部迁移在一个事务中以 zeokeel_platform_owner 执行，并持有事务级 advisory lock 防止并发升级；
// 同一事务内按 PlatformPartitions 补齐兜底分区与预建分区（ADR-525）。
func UpgradePlatform(ctx context.Context, conn Beginner, bin []Migration) ([]Migration, error) {
	var done []Migration
	err := runTx(ctx, conn, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('zeokeel:platform_migrate', 0))`); err != nil {
			return fmt.Errorf("获取升级锁: %w", err)
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+RolePlatformOwner); err != nil {
			return fmt.Errorf("切换到 %s: %w", RolePlatformOwner, err)
		}
		applied, err := AppliedMigrations(ctx, tx)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			return ErrSchemaNotInitialized
		}
		if err := compareSchemaVersion(bin, applied); err != nil && !errors.Is(err, ErrSchemaTooOld) {
			return err
		}
		ms, err := pending(bin, applied)
		if err != nil {
			return err
		}
		if err := applyMigrations(ctx, tx, ms); err != nil {
			return err
		}
		if err := normalizeLegacyChecksums(ctx, tx, bin, applied); err != nil {
			return err
		}
		// 升级同时预建平台分区表的兜底分区与未来分区（ADR-525），不只依赖每日维护任务
		if err := EnsurePlatformPartitions(ctx, tx, time.Now()); err != nil {
			return err
		}
		done = ms
		return nil
	})
	if err != nil {
		return nil, err
	}
	return done, nil
}
