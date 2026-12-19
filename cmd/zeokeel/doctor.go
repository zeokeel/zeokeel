package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
)

func newDoctorCmd(d *deps, g *globalFlags) *cobra.Command {
	var afterRestore bool
	c := &cobra.Command{
		Use:   "doctor",
		Short: "检查部署状态（第 15.2.1 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			checks, err := runDoctor(cmd.Context(), cfg, afterRestore)
			fmt.Fprint(d.stdout, store.FormatChecks(checks))
			if err != nil {
				return err
			}
			n := 0
			for _, c := range checks {
				if c.Status == store.StatusError {
					n++
				}
			}
			if n > 0 {
				return fmt.Errorf("doctor 发现 %d 项错误", n)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&afterRestore, "after-restore", false, "恢复后检查：files 中 ready 状态的文件在存储中都存在、助理工作区与磁盘镜像已恢复（第 15.5 节）")
	return c
}

// runDoctor 执行第 15.2.1 节的检查：数据库部分由 store.Doctor 完成，KEK、附件目录、快照、文件域名在这里检查。
func runDoctor(ctx context.Context, cfg *config.Config, afterRestore bool) ([]store.Check, error) {
	rpw, err := config.ReadSecretFile(cfg.Database.RuntimePasswordFile)
	if err != nil {
		return nil, err
	}
	mpw, err := config.ReadSecretFile(cfg.Database.MigratorPasswordFile)
	if err != nil {
		return nil, err
	}
	pools, err := store.OpenPools(ctx, store.PoolConfig{RuntimeURL: cfg.Database.URL, RuntimePassword: rpw,
		MigratorURL: cfg.Database.MigratorURL, MigratorPassword: mpw, InstanceID: "doctor", NumCPU: runtime.NumCPU()})
	if err != nil {
		return nil, err
	}
	defer pools.Close()
	checks, err := store.Doctor(ctx, pools.Runtime, store.DoctorOptions{PlatformRole: store.RolePlatformRW, APIGroup: brand.APIGroup})
	if err != nil {
		return checks, err
	}
	checks = append(checks, kekCheck(ctx, cfg, pools), filesDirCheck(cfg), snapshotsCheck(ctx, pools), filesDomainCheck(cfg),
		billingCheck(ctx, pools.Runtime, cfg.Server.Timezone), // doctor_billing.go
		appOwnerHygieneCheck(ctx, pools.Runtime))              // doctor_owner.go（ADR-227）
	checks = append(checks, robustnessChecks(ctx, cfg, pools.Runtime)...) // doctor_robust.go（ADR-474）
	if afterRestore {
		checks = append(checks, filesAfterRestoreCheck(ctx, cfg, pools))      // doctor_files.go
		checks = append(checks, workspacesAfterRestoreCheck(ctx, cfg, pools)) // doctor_workspaces.go（ADR-298）
	}
	return checks, nil
}

func readOnlyPlatform(ctx context.Context, db store.Beginner, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, db, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true}, fn)
}

// kekCheck：配置中的 KEK 能解密全部 DEK。
func kekCheck(ctx context.Context, cfg *config.Config, pools *store.Pools) store.Check {
	c := store.Check{ID: "kek", Name: "KEK 可解密全部数据密钥", Status: store.StatusOK}
	ring, err := kekRing(cfg)
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	var keys []store.DataKey
	if err := readOnlyPlatform(ctx, pools.Runtime, func(ctx context.Context, tx pgx.Tx) error {
		keys, err = store.ListDataKeys(ctx, tx)
		return err
	}); err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	for _, k := range keys {
		if _, err := ring.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion}); err != nil {
			c.Details = append(c.Details, fmt.Sprintf("%s（kek_version %d）：%v", k.ID, k.KEKVersion, err))
		}
	}
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusError, "以下数据密钥无法解密"
	}
	if miss := missingPlatformDataKeys(keys); len(miss) > 0 {
		c.Status = store.StatusError
		c.Details = append(c.Details, "platform.data_key 中缺少平台数据密钥："+strings.Join(miss, "、"))
		if c.Message == "" {
			c.Message = "缺少平台数据密钥（第 4.4 节）"
		}
	}
	return c
}

// missingPlatformDataKeys 返回缺少的平台 DEK（dek_platform_hmac、dek_platform_secrets，第 4.4 节、第 15.2.1 节）。
func missingPlatformDataKeys(keys []store.DataKey) []string {
	have := map[string]bool{}
	for _, k := range keys {
		have[k.ID] = true
	}
	var miss []string
	for _, id := range []string{crypto.PlatformHMACKeyID, dekPlatformSecrets} {
		if !have[id] {
			miss = append(miss, id)
		}
	}
	return miss
}

// filesDirCheck：本地附件目录可读写（多实例时为共享目录）。
func filesDirCheck(cfg *config.Config) store.Check {
	c := store.Check{ID: "files_dir", Name: "附件目录可读写", Status: store.StatusOK}
	if cfg.Files.Backend == "s3" {
		c.Message = "使用 S3 存储，跳过"
		return c
	}
	dir := cfg.Files.Local.Dir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err == nil {
		_, err = f.WriteString("ok")
		_ = f.Close()
		if err == nil {
			_, err = os.ReadFile(f.Name())
		}
		_ = os.Remove(f.Name())
	}
	if err != nil {
		c.Status, c.Message = store.StatusError, fmt.Sprintf("%s：%v", filepath.Clean(dir), err)
	}
	return c
}

// snapshotsCheck：各 active 应用的快照可加载（逐个应用列出失败项）。
func snapshotsCheck(ctx context.Context, pools *store.Pools) store.Check {
	c := store.Check{ID: "snapshots", Name: "应用快照可加载", Status: store.StatusOK}
	var group, deploy string
	var apps []string
	err := readOnlyPlatform(ctx, pools.Runtime, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if group, err = store.GetSettingString(ctx, tx, store.SettingAPIGroup); err != nil {
			return err
		}
		if deploy, err = store.GetSettingString(ctx, tx, store.SettingDeploymentID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE status = 'active' ORDER BY key`)
		if err != nil {
			return err
		}
		apps, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	eng := expr.NewEngine(expr.EngineOptions{})
	svc := schema.New(schema.Deps{Runtime: pools.Runtime, Migrator: pools.Migrator, APIGroup: group, Features: dslFeatures})
	compilers := append(svc.Compilers(), adapt.AuthzCompiler{Engine: eng}, adapt.DataModelCompiler{APIGroup: group, DeploymentID: deploy})
	for _, app := range apps {
		base, err := svc.Load(ctx, app)
		if err == nil {
			_, err = snapshot.Compile(ctx, base, compilers...)
		}
		if err != nil {
			c.Details = append(c.Details, fmt.Sprintf("%s：%v", app, err))
		}
	}
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusError, "以下应用的快照无法加载"
	} else {
		c.Message = fmt.Sprintf("%d 个应用", len(apps))
	}
	return c
}

// filesDomainCheck：未配置独立文件域名时提示（第 13.1.5 节）。
func filesDomainCheck(cfg *config.Config) store.Check {
	c := store.Check{ID: "files_public_url", Name: "独立文件域名 files.public_url", Status: store.StatusOK}
	if cfg.Files.PublicURL == "" {
		c.Status, c.Message = store.StatusInfo, "未配置，附件使用同源 /files/*"
	}
	return c
}
