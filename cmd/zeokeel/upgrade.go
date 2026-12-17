package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/search/semantic"
	"github.com/zeokeel/zeokeel/internal/store"
)

func newUpgradeCmd(d *deps, g *globalFlags) *cobra.Command {
	var dryRun bool
	var admin adminConnFlags
	c := &cobra.Command{
		Use:   "upgrade",
		Short: "平台库结构升级、应用系统表升级、DSL 存储版本转换（第 15.4 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := admin.validate(); err != nil {
				return err
			}
			in := d.stdin
			if in == nil {
				in = os.Stdin
			}
			cc, err := admin.connConfig(in, bufio.NewReader(in), d.stderr, isInteractive(in))
			if err != nil {
				return err
			}
			// 配置文件只用于 search.embedding（语义检索向量表的维度）；zeokeel_admin 连接信息不在配置中。
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			conn, err := pgx.ConnectConfig(ctx, cc)
			if err != nil {
				return fmt.Errorf("以 zeokeel_admin 连接数据库: %w", err)
			}
			defer conn.Close(context.Background())
			return runUpgrade(ctx, d.stdout, conn, dryRun, semanticDims(cfg))
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "只打印将执行的变更")
	admin.register(c)
	return c
}

// runUpgrade 执行第 15.4 节的升级：平台库迁移（以 zeokeel_platform_owner）→ 每个已建系统表的应用的系统表升级
// （zeokeel_admin → zeokeel_migrator → 应用 owner，可重复执行，含审计哈希链补建）→ 更新 pg.last_major_version。
// dryRun 时只打印将执行的变更。
// 系统表升级后，把各应用已发布版本与草稿中的旧版 DSL 转换为存储版本并重新发布（schema.ConvertStoredDSL）；
// semDims > 0（配置了 search.embedding）时为每个应用执行 semantic.EnsureTable（第 13.3 节；pgvector 不可用时为空操作）。
// 新建应用在 app.provision 中建表（schema.Deps.AfterSystemTables）；serve 的每小时向量回填任务在回填前同样执行 EnsureTable。
func runUpgrade(ctx context.Context, w io.Writer, conn *pgx.Conn, dryRun bool, semDims int) error {
	bin, err := store.PlatformMigrations()
	if err != nil {
		return err
	}
	var ms []store.Migration
	if dryRun {
		ms, err = store.PendingMigrations(ctx, conn, bin)
	} else {
		ms, err = store.UpgradePlatform(ctx, conn, bin)
	}
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Fprintln(w, "平台库结构已是最新")
	}
	verb := "已执行"
	if dryRun {
		verb = "将执行"
	}
	for _, m := range ms {
		fmt.Fprintf(w, "%s平台库迁移 %04d_%s\n", verb, m.Version, m.Name)
	}

	apps, err := upgradeApps(ctx, conn)
	if err != nil {
		return err
	}
	for _, key := range apps {
		var hasSys bool
		err := store.MigratorTx(ctx, conn, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			ok, err := sysTablesExist(ctx, tx, key)
			if err != nil || !ok {
				return err
			}
			hasSys = true
			if dryRun {
				fmt.Fprintf(w, "将升级应用 %s 的系统表（可重复执行的补列与审计哈希链）\n", key)
			} else {
				if err := sysdb.UpgradeSystemTables(ctx, tx, key); err != nil {
					return err
				}
				fmt.Fprintf(w, "已升级应用 %s 的系统表\n", key)
			}
			if _, env := store.SplitAppRef(key); env.IsTest() {
				// 测试环境只补系统表：DSL 由测试环境同步从草稿得到，不单独转换存储版本（ADR-102）。
				return nil
			}
			return convertAppDSL(ctx, w, tx, key, dryRun)
		})
		if err != nil {
			return fmt.Errorf("升级应用 %s: %w", key, err)
		}
		if _, env := store.SplitAppRef(key); env.IsTest() {
			continue
		}
		if hasSys && semDims > 0 {
			if err := ensureSemanticTable(ctx, w, conn, key, semDims, dryRun); err != nil {
				return fmt.Errorf("升级应用 %s: %w", key, err)
			}
		}
	}

	if err := upgradePGMajor(ctx, w, conn, dryRun); err != nil {
		return err
	}
	if !dryRun {
		fmt.Fprintln(w, "升级完成")
	}
	return nil
}

// semanticDims 返回配置的嵌入向量维度；未配置嵌入接口时为 0（语义检索关闭）。
func semanticDims(cfg *config.Config) int {
	if !cfg.Search.Embedding.Enabled() {
		return 0
	}
	return cfg.Search.Embedding.Dimensions
}

// ensureSemanticTable 为应用建语义检索向量表（可重复执行；pgvector 不可用时为空操作）。
func ensureSemanticTable(ctx context.Context, w io.Writer, conn *pgx.Conn, key string, dims int, dryRun bool) error {
	if dryRun {
		fmt.Fprintf(w, "将检查应用 %s 的语义检索向量表（维度 %d）\n", key, dims)
		return nil
	}
	if err := semantic.EnsureTable(ctx, conn, key, dims); err != nil {
		return fmt.Errorf("建语义检索向量表: %w", err)
	}
	fmt.Fprintf(w, "已检查应用 %s 的语义检索向量表（维度 %d）\n", key, dims)
	return nil
}

// convertAppDSL 执行应用的 DSL 存储版本转换（第 5.2.2、15.4 节）并打印结果。
func convertAppDSL(ctx context.Context, w io.Writer, tx pgx.Tx, key string, dryRun bool) error {
	res, err := schema.ConvertStoredDSL(ctx, tx, key, dryRun, time.Now())
	if err != nil {
		return fmt.Errorf("转换 DSL 存储版本: %w", err)
	}
	switch {
	case !res.Published && !res.Draft:
	case res.Skipped != "":
		fmt.Fprintf(w, "跳过应用 %s 的 DSL 存储版本转换：%s（迁移结束后重新执行 upgrade）\n", key, res.Skipped)
	case dryRun:
		fmt.Fprintf(w, "将把应用 %s 的 DSL 转换为存储版本 %s 并重新发布\n", key, dsl.StorageVersion)
	case res.Published:
		fmt.Fprintf(w, "已把应用 %s 的 DSL 转换为存储版本 %s 并发布为版本 %d\n", key, dsl.StorageVersion, res.VersionNo)
	default:
		fmt.Fprintf(w, "已把应用 %s 的 DSL 草稿转换为存储版本 %s\n", key, dsl.StorageVersion)
	}
	return nil
}

// sysTablesExist 报告应用是否已建系统表（按系统目录判断：迁移器对应用 schema 没有 USAGE，不能用 to_regclass）。
func sysTablesExist(ctx context.Context, tx pgx.Tx, key string) (bool, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return false, err
	}
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace s ON s.oid = c.relnamespace
WHERE s.nspname = $1 AND c.relname = 'current_state')`, n.SysSchema).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("检查应用 %s 的系统表: %w", key, err)
	}
	return ok, nil
}

// upgradeApps 列出未删除的应用的引用：正式版 "<key>"；有测试环境（test_env_status 不为 none）时紧随其后列出 "<key>@test"
// （测试环境的系统表与正式版一样需要补齐，ADR-102）。系统表尚未建好的环境由调用方按系统目录跳过。
func upgradeApps(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	var keys []string
	err := platformOwnerTx(ctx, conn, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT ref FROM (
  SELECT key AS ref, key, 0 AS ord FROM platform.app WHERE status <> 'deleted'
  UNION ALL
  SELECT key || '@test', key, 1 FROM platform.app WHERE status <> 'deleted' AND test_env_status <> 'none'
) r ORDER BY key, ord`)
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return keys, err
}

// upgradePGMajor 把 pg.last_major_version 更新为当前 PG 大版本（第 15.4 节）。
// 第 15.4 节要求跨越需要重建 search_doc 的大版本时先入队重建（第 2.1.1 节）。平台只支持 PG 19（第 2.1 节；
// init 记录 19，启动时检查版本 ≥ 19.0），目前不存在需要重建的受支持跨越，因此这里只更新记录；
// 出现下一个受支持的大版本时在此加入重建判断。
func upgradePGMajor(ctx context.Context, w io.Writer, conn *pgx.Conn, dryRun bool) error {
	return platformOwnerTx(ctx, conn, func(ctx context.Context, tx pgx.Tx) error {
		var cur int
		if err := tx.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&cur); err != nil {
			return fmt.Errorf("读取 PG 大版本: %w", err)
		}
		raw, err := store.GetSetting(ctx, tx, store.SettingPGMajor)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		prev := 0
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &prev)
		}
		if prev == cur {
			return nil
		}
		if dryRun {
			fmt.Fprintf(w, "将更新 %s：%s → %d\n", store.SettingPGMajor, strconv.Itoa(prev), cur)
			return nil
		}
		if err := store.PutSetting(ctx, tx, store.SettingPGMajor, cur, "", time.Now()); err != nil {
			return err
		}
		fmt.Fprintf(w, "已更新 %s：%d → %d\n", store.SettingPGMajor, prev, cur)
		return nil
	})
}

func platformOwnerTx(ctx context.Context, conn *pgx.Conn, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(ctx, conn, store.MigratorTxOptions{Role: store.RolePlatformOwner}, fn)
}
