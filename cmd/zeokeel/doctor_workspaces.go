package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/store"
)

// workspacesAfterRestoreCheck（--after-restore，ADR-298）：数据库里登记过助理电脑的用户，其工作区在 runtime.users_dir 下
// 都已恢复（工作区目录 <users_dir>/<user>/workspace 或磁盘镜像 <users_dir>/.disks/<user>.img 存在其一）。
func workspacesAfterRestoreCheck(ctx context.Context, cfg *config.Config, pools *store.Pools) store.Check {
	if !cfg.Runtime.Enabled {
		return workspacesCheck(false, cfg.Runtime.UsersDir, nil)
	}
	var users []uuid.UUID
	err := readOnlyPlatform(ctx, pools.Runtime, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT user_id FROM platform.user_runtime ORDER BY user_id`)
		if err != nil {
			return err
		}
		users, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return store.Check{ID: "workspaces", Name: workspacesCheckName, Status: store.StatusError, Message: "读取助理电脑登记失败：" + err.Error()}
	}
	return workspacesCheck(true, cfg.Runtime.UsersDir, users)
}

const workspacesCheckName = "助理工作区与磁盘镜像完整（--after-restore）"

// workspacesCheck 是检查本体（便于单测）：缺失逐个列出为警告（工作区可能已按保留期回收），users_dir 不存在为错误。
func workspacesCheck(enabled bool, usersDir string, users []uuid.UUID) store.Check {
	c := store.Check{ID: "workspaces", Name: workspacesCheckName, Status: store.StatusOK}
	if !enabled {
		c.Status, c.Message = store.StatusInfo, "未启用助理电脑（runtime.enabled=false），跳过"
		return c
	}
	if fi, err := os.Stat(usersDir); err != nil || !fi.IsDir() {
		c.Status, c.Message = store.StatusError, fmt.Sprintf("工作区目录 %s 不存在：请按 docs/user/restore.md 恢复 users 卷（含 .disks）", usersDir)
		return c
	}
	for _, u := range users {
		img := filepath.Join(usersDir, ".disks", u.String()+".img")
		ws := filepath.Join(usersDir, u.String(), "workspace")
		if workspacePathExists(img) || workspacePathExists(ws) {
			continue
		}
		c.Details = append(c.Details, fmt.Sprintf("用户 %s：工作区目录与磁盘镜像都不存在（%s、%s）", u, ws, img))
	}
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusWarning, fmt.Sprintf("%d 个用户的工作区未恢复（若已按保留期回收可忽略）", len(c.Details))
	} else {
		c.Message = fmt.Sprintf("%d 个用户的工作区已就位", len(users))
	}
	return c
}

func workspacePathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}
