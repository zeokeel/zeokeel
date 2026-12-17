package main

import (
	"context"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/store"
)

// filesAfterRestoreCheck：files 中 ready 状态的文件在存储（files.backend）中都存在（第 15.5 节），缺失为错误，逐个应用列出。
func filesAfterRestoreCheck(ctx context.Context, cfg *config.Config, pools *store.Pools) store.Check {
	c := store.Check{ID: "files_after_restore", Name: "附件完整性（--after-restore）", Status: store.StatusOK}
	st, err := openFileStore(cfg, cfg.Files.Backend)
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	apps, err := appsWithStorage(ctx, pools.Runtime)
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	n := 0
	for _, app := range apps {
		miss, err := files.MissingReady(ctx, pools.Runtime, st, app)
		if err != nil {
			c.Details = append(c.Details, fmt.Sprintf("%s：%v", app, err))
			continue
		}
		for _, m := range miss {
			c.Details = append(c.Details, fmt.Sprintf("%s：文件 %s（%s，sha256 %s）在存储中不存在", app, m.ID, m.Name, m.SHA256))
		}
		n += len(miss)
	}
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusError, fmt.Sprintf("%d 个 ready 文件在存储中不存在", n)
	} else {
		c.Message = fmt.Sprintf("%d 个应用", len(apps))
	}
	return c
}
