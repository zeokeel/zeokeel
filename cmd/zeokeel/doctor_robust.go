package main

// doctor 的运维健壮性检查（第 15.2.1 节，ADR-474）：沙箱基础镜像存在、数据目录磁盘剩余空间、队列健康。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

const (
	diskWarnFreeRatio   = 0.10    // 剩余低于 10% 警告
	diskWarnFreeBytes   = 5 << 30 // 或剩余低于 5 GiB 警告
	queueWarnOldestWait = 10 * time.Minute
)

// robustnessChecks 返回沙箱基础镜像、磁盘剩余空间与队列健康三项检查。
func robustnessChecks(ctx context.Context, cfg *config.Config, db store.Beginner) []store.Check {
	paths := []diskPath{{"数据目录", brand.DataDir}}
	if cfg.Files.Backend != "s3" {
		paths = append(paths, diskPath{"附件目录", cfg.Files.Local.Dir})
	}
	if cfg.Runtime.Enabled {
		paths = append(paths, diskPath{"助理工作区目录", cfg.Runtime.UsersDir})
	}
	return []store.Check{sandboxRootfsCheck(cfg.Runtime), diskSpaceCheck(paths, statfsFree), queueCheck(ctx, db)}
}

// sandboxRootfsCheck：启用用户隔离运行时时，runtime.rootfs_dir 下的基础镜像目录存在且非空。
func sandboxRootfsCheck(rc config.RuntimeConfig) store.Check {
	c := store.Check{ID: "sandbox_rootfs", Name: "沙箱基础镜像存在", Status: store.StatusOK}
	if !rc.Enabled {
		c.Status, c.Message = store.StatusInfo, "用户隔离运行时未启用，跳过"
		return c
	}
	img := rc.BaseImage
	if img == "" {
		img = autoDetectRuntimeBaseImage(rc.RootfsDir)
	}
	if img == "" {
		c.Status, c.Message = store.StatusError, fmt.Sprintf("%s 下需有且仅有一个 64 位 sha256 目录，或配置 runtime.base_image；请检查 sandbox.img 的只读 loop 挂载", rc.RootfsDir)
		return c
	}
	dir := filepath.Join(rc.RootfsDir, img)
	entries, err := os.ReadDir(dir)
	switch {
	case err != nil:
		c.Status, c.Message = store.StatusError, fmt.Sprintf("基础镜像 %s 不可读: %v", dir, err)
	case len(entries) == 0:
		c.Status, c.Message = store.StatusError, fmt.Sprintf("基础镜像目录 %s 为空（sandbox.img 未挂载）", dir)
	default:
		c.Message = "基础镜像 " + img[:12]
	}
	return c
}

type diskPath struct{ name, path string }

// statfsFree 返回 path 所在文件系统对非特权用户可用的字节数与总字节数。
func statfsFree(path string) (free, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

// diskSpaceCheck：各目录所在文件系统剩余低于 10% 或 5 GiB 时警告（同一路径只查一次，不存在的目录跳过）。
func diskSpaceCheck(paths []diskPath, stat func(string) (uint64, uint64, error)) store.Check {
	c := store.Check{ID: "disk_space", Name: "数据目录磁盘剩余空间", Status: store.StatusOK}
	seen := map[string]bool{}
	checked := 0
	for _, p := range paths {
		if p.path == "" || seen[filepath.Clean(p.path)] {
			continue
		}
		seen[filepath.Clean(p.path)] = true
		free, total, err := stat(p.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			c.Status = store.StatusWarning
			c.Details = append(c.Details, fmt.Sprintf("%s %s：%v", p.name, p.path, err))
			continue
		}
		checked++
		if total > 0 && (float64(free)/float64(total) < diskWarnFreeRatio || free < diskWarnFreeBytes) {
			c.Status = store.StatusWarning
			c.Details = append(c.Details, fmt.Sprintf("%s %s：剩余 %.1f GiB（%.1f%%）", p.name, p.path,
				float64(free)/(1<<30), float64(free)*100/float64(total)))
		}
	}
	if c.Status == store.StatusWarning {
		c.Message = "以下目录剩余空间不足（低于 10% 或 5 GiB），请清理或扩容"
	} else {
		c.Message = fmt.Sprintf("%d 个目录", checked)
	}
	return c
}

// queueCheck 读取队列健康统计与业务行对账不一致数。
func queueCheck(ctx context.Context, db store.Beginner) store.Check {
	var h queue.Health
	var orphans int
	err := readOnlyPlatform(ctx, db, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if h, err = queue.HealthStats(ctx, tx); err != nil {
			return err
		}
		orphans, err = platform.CountJobRowOrphansTx(ctx, tx)
		return err
	})
	if err != nil {
		return store.Check{ID: "queue_health", Name: "任务队列健康", Status: store.StatusError, Message: err.Error()}
	}
	return queueHealthCheck(h, orphans)
}

// queueHealthCheck：近 24 小时有最终失败的任务、最老的到期排队任务等待超过 10 分钟、业务行对账不一致时警告。
func queueHealthCheck(h queue.Health, orphans int) store.Check {
	c := store.Check{ID: "queue_health", Name: "任务队列健康", Status: store.StatusOK}
	if h.Failed24h > 0 {
		kinds := make([]string, 0, len(h.FailedByKind))
		for k := range h.FailedByKind {
			kinds = append(kinds, k)
		}
		sort.Slice(kinds, func(i, j int) bool {
			if h.FailedByKind[kinds[i]] != h.FailedByKind[kinds[j]] {
				return h.FailedByKind[kinds[i]] > h.FailedByKind[kinds[j]]
			}
			return kinds[i] < kinds[j]
		})
		if len(kinds) > 5 {
			kinds = kinds[:5]
		}
		s := ""
		for i, k := range kinds {
			if i > 0 {
				s += "、"
			}
			s += fmt.Sprintf("%s × %d", k, h.FailedByKind[k])
		}
		c.Details = append(c.Details, fmt.Sprintf("近 24 小时 %d 个任务最终失败：%s", h.Failed24h, s))
	}
	if h.OldestQueuedWait > queueWarnOldestWait {
		c.Details = append(c.Details, fmt.Sprintf("最老的到期排队任务已等待 %s（worker 可能未运行或并发不足）", h.OldestQueuedWait.Round(time.Second)))
	}
	if orphans > 0 {
		c.Details = append(c.Details, fmt.Sprintf("%d 条整理 / 交接记录的后台任务已结束但仍显示进行中（维护任务 job_row_reconcile 每 10 分钟修正）", orphans))
	}
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusWarning, "队列需要关注"
	}
	return c
}
