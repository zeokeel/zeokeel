package main

import (
	"context"
	"fmt"
	"io"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/files"
)

// runFilesMigrate 执行 zeokeel files migrate（第 13.1.1 节）：逐个应用把附件对象从 from 复制到 to 并校验哈希，
// 成功的 files 行改为目标后端；有失败项时返回错误（可修复后重复执行，已复制的对象跳过）。完成后由运维切换 files.backend。
func runFilesMigrate(ctx context.Context, w io.Writer, cfg *config.Config, from, to string) error {
	src, err := openFileStore(cfg, from)
	if err != nil {
		return err
	}
	dst, err := openFileStore(cfg, to)
	if err != nil {
		return err
	}
	pools, err := openConfigPools(ctx, cfg, "files-migrate")
	if err != nil {
		return err
	}
	defer pools.Close()
	apps, err := appsWithStorage(ctx, pools.Runtime)
	if err != nil {
		return err
	}
	failed := 0
	for _, app := range apps {
		st, err := files.MigrateApp(ctx, pools.Runtime, src, dst, app)
		if err != nil {
			return fmt.Errorf("迁移应用 %s 的附件: %w", app, err)
		}
		fmt.Fprintf(w, "%s：复制 %d（%d 字节），跳过 %d，失败 %d\n", app, st.Copied, st.Bytes, st.Skipped, len(st.Failed))
		for _, f := range st.Failed {
			fmt.Fprintf(w, "  %s：%s\n", f.SHA256, f.Err)
		}
		failed += len(st.Failed)
	}
	if failed > 0 {
		return fmt.Errorf("%d 个对象迁移失败，修复后可重复执行", failed)
	}
	fmt.Fprintf(w, "附件迁移完成（%d 个应用）。完成后请把配置 files.backend 切换为 %s 并滚动重启各实例\n", len(apps), to)
	return nil
}
