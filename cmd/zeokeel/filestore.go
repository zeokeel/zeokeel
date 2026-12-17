package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/store"
)

// openFileStore 按配置打开指定后端（local 或 s3）的附件存储；serve 使用 files.backend，files migrate 同时打开两端。
func openFileStore(cfg *config.Config, backend string) (files.Store, error) {
	var st files.Store
	var err error
	switch backend {
	case files.BackendS3:
		ak, err1 := config.ReadSecretFile(cfg.Files.S3.AccessKeyIDFile)
		sk, err2 := config.ReadSecretFile(cfg.Files.S3.SecretAccessKeyFile)
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		st, err = files.NewS3Store(files.S3Config{Endpoint: cfg.Files.S3.Endpoint, Region: cfg.Files.S3.Region, Bucket: cfg.Files.S3.Bucket,
			Prefix: cfg.Files.S3.Prefix, AccessKeyID: ak, SecretAccessKey: sk, ForcePathStyle: cfg.Files.S3.ForcePathStyle})
	case files.BackendLocal, "":
		st, err = files.NewLocalStore(cfg.Files.Local.Dir)
	default:
		return nil, fmt.Errorf("未知的附件存储后端 %q", backend)
	}
	if err != nil {
		return nil, fmt.Errorf("附件存储: %w", err)
	}
	return st, nil
}

// openConfigPools 以配置中的 runtime / migrator 连接打开连接池（doctor、files migrate、rotate-kek 使用；不使用 zeokeel_admin）。
func openConfigPools(ctx context.Context, cfg *config.Config, name string) (*store.Pools, error) {
	rpw, err := config.ReadSecretFile(cfg.Database.RuntimePasswordFile)
	if err != nil {
		return nil, err
	}
	mpw, err := config.ReadSecretFile(cfg.Database.MigratorPasswordFile)
	if err != nil {
		return nil, err
	}
	return store.OpenPools(ctx, store.PoolConfig{RuntimeURL: cfg.Database.URL, RuntimePassword: rpw,
		MigratorURL: cfg.Database.MigratorURL, MigratorPassword: mpw, InstanceID: name, NumCPU: runtime.NumCPU()})
}

// appsWithStorage 返回已建好存储的应用（active、disabled），按 key 排序。
func appsWithStorage(ctx context.Context, db store.Beginner) ([]string, error) {
	var apps []string
	err := readOnlyPlatform(ctx, db, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE status IN ('active', 'disabled') ORDER BY key`)
		if err != nil {
			return err
		}
		apps, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用列表: %w", err)
	}
	return apps, nil
}
