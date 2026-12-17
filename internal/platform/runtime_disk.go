package platform

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 磁盘配额（评审 #3，ADR-188）：user_runtime.disk_mb 是「本会话可写系统层 upper + 用户级 workspace」的合计上限。
//
// 两种模式（ADR-269，runtime.disk.mode）：image 由每用户 ext4 镜像在文件系统层强制（用量取 statfs，不周期杀命令）；
// measure（以及 image 不可用时的退回）由平台周期测量用量：
//   - 执行前：用量（缓存不超过 runtimeDiskFreshness）已达上限 → 拒绝新的执行，业务化提示「工作区已满，请清理文件」；
//   - 执行中：每 runtimeDiskWatchInterval 测一次，超限即终止本次命令（防止一次 dd 写满平台数据卷）；
//   - 周期维护任务刷新全部活跃运行时的用量，供员工「我的运行环境」与管理员 /admin/runtime 展示（usedMb / limitMb）。
// 测量是目录遍历求普通文件大小之和（与 du --apparent-size 同口径），超限判定允许一个测量间隔的超写。

const runtimeDiskFreshness = 15 * time.Second

// runtimeDiskWatchInterval 是执行期间的用量测量间隔（变量仅供测试缩短）。
var runtimeDiskWatchInterval = 10 * time.Second

// RuntimeDiskUsage 是一个运行时的磁盘用量快照。
type RuntimeDiskUsage struct {
	UsedBytes      int64     // upper + workspace
	WorkspaceBytes int64     // 其中用户级 workspace
	LimitMB        int       // user_runtime.disk_mb
	MeasuredAt     time.Time // 测量时刻
	// Hard 表示用量来自每用户磁盘镜像的 statfs（ADR-269，文件系统强制上限）；AvailBytes 为镜像剩余可用空间。
	Hard       bool
	AvailBytes int64
}

// RuntimeDiskImages 是引擎可选的每用户磁盘镜像能力（ADR-269）：SandboxEngine 实现；未实现的引擎按 measure 处理。
type RuntimeDiskImages interface {
	// DiskMode 返回生效的磁盘配额模式（sandbox.DiskModeImage / DiskModeMeasure）与业务化说明。
	DiskMode() (mode, reason string)
	// DiskUsage 返回用户磁盘镜像的 statfs 用量；ok=false 表示该用户未使用镜像（退回目录测量）。
	DiskUsage(userID string) (sandbox.DiskUsage, bool)
}

// runtimeDiskFullAvail：镜像剩余不足 1MB 视为已满（ext4 还会为延迟分配预留少量空间，写满时 avail 不一定为 0）。
const runtimeDiskFullAvail = 1 << 20

// UsedMB 返回向上取整的已用 MB。
func (u RuntimeDiskUsage) UsedMB() int64 { return (u.UsedBytes + (1<<20 - 1)) >> 20 }

// Full 报告用量是否已达上限（LimitMB<=0 表示不限）。
func (u RuntimeDiskUsage) Full() bool {
	if u.Hard {
		return u.AvailBytes < runtimeDiskFullAvail
	}
	return u.LimitMB > 0 && u.UsedBytes >= int64(u.LimitMB)<<20
}

// runtimeDiskCache 是进程内用量缓存（按运行时 ID）；执行结束后失效，下一次执行前重新测量。
type runtimeDiskCache struct {
	mu sync.Mutex
	m  map[uuid.UUID]RuntimeDiskUsage
}

var sharedRuntimeDisk = &runtimeDiskCache{m: map[uuid.UUID]RuntimeDiskUsage{}}

func (c *runtimeDiskCache) get(id uuid.UUID) (RuntimeDiskUsage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.m[id]
	return u, ok
}

func (c *runtimeDiskCache) put(id uuid.UUID, u RuntimeDiskUsage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[id] = u
}

// retain 只保留给定运行时的缓存（周期刷新时清掉已结束运行时的条目，避免随运行时数量增长）。
func (c *runtimeDiskCache) retain(keep map[uuid.UUID]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.m {
		if !keep[id] {
			delete(c.m, id)
		}
	}
}

func (c *runtimeDiskCache) drop(id uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, id)
}

// measureRuntimeDisk 测量运行时的 upper + workspace 用量并写入缓存。
func (s *Service) measureRuntimeDisk(ctx context.Context, eng RuntimeEngine, rt *UserRuntime) (RuntimeDiskUsage, error) {
	u := RuntimeDiskUsage{LimitMB: rt.DiskMB, MeasuredAt: s.d.Now()}
	// 磁盘镜像模式（ADR-269）：statfs 即是镜像内 upper + workspace 的合计用量，毫秒级、不遍历目录。
	if di, ok := eng.(RuntimeDiskImages); ok {
		if du, ok := di.DiskUsage(rt.UserID.String()); ok {
			u.Hard, u.UsedBytes, u.AvailBytes = true, du.UsedBytes, du.AvailBytes
			if rt.WorkspaceDir != "" {
				u.WorkspaceBytes = du.UsedBytes
			}
			sharedRuntimeDisk.put(rt.ID, u)
			return u, nil
		}
	}
	if rt.UpperDir != "" {
		n, _, err := eng.PathUsage(ctx, rt.UpperDir)
		if err != nil {
			return u, fmt.Errorf("统计会话可写层用量: %w", err)
		}
		u.UsedBytes += n
	}
	if rt.WorkspaceDir != "" {
		n, _, err := eng.PathUsage(ctx, rt.WorkspaceDir)
		if err != nil {
			return u, fmt.Errorf("统计工作区用量: %w", err)
		}
		u.UsedBytes += n
		u.WorkspaceBytes = n
	}
	sharedRuntimeDisk.put(rt.ID, u)
	return u, nil
}

// runtimeDiskUsage 返回不旧于 maxAge 的用量（缓存命中则不测量）。
func (s *Service) runtimeDiskUsage(ctx context.Context, eng RuntimeEngine, rt *UserRuntime, maxAge time.Duration) (RuntimeDiskUsage, error) {
	if u, ok := sharedRuntimeDisk.get(rt.ID); ok && s.d.Now().Sub(u.MeasuredAt) <= maxAge {
		u.LimitMB = rt.DiskMB
		return u, nil
	}
	return s.measureRuntimeDisk(ctx, eng, rt)
}

// cachedRuntimeDisk 返回缓存中的用量（不测量；没有测量过返回 false）。
func cachedRuntimeDisk(id uuid.UUID) (RuntimeDiskUsage, bool) { return sharedRuntimeDisk.get(id) }

// runtimeDiskFullError 是工作区已满时的业务化错误（员工与 Agent 都能看懂并知道怎么处理）。
func runtimeDiskFullError(u RuntimeDiskUsage) *contract.Error {
	e := contract.Errorf(contract.CodeConflict,
		"工作区已满（已用 %d MB / 上限 %d MB），请清理文件后重试", u.UsedMB(), u.LimitMB)
	e.Hint = "删除工作区中不再需要的文件（如下载包、构建产物、日志）后重试；仍不够用请联系管理员调整磁盘上限"
	return e
}

// checkRuntimeDiskBeforeExec 执行前检查：已满则拒绝。测量失败不阻断执行（只少一道保护，记日志）。
func (s *Service) checkRuntimeDiskBeforeExec(ctx context.Context, eng RuntimeEngine, rt *UserRuntime) error {
	if rt.DiskMB <= 0 {
		return nil
	}
	u, err := s.runtimeDiskUsage(ctx, eng, rt, runtimeDiskFreshness)
	if err != nil {
		s.logRuntimeWarn("执行前测量工作区用量失败（本次不做磁盘配额检查）", "runtime_id", rt.ID.String(), "err", err)
		return nil
	}
	if u.Full() {
		return runtimeDiskFullError(u)
	}
	return nil
}

// watchRuntimeDisk 在执行期间周期测量用量，超限时调用 onFull（终止本次命令）。返回停止函数。
func (s *Service) watchRuntimeDisk(ctx context.Context, eng RuntimeEngine, rt *UserRuntime, interval time.Duration, onFull func(RuntimeDiskUsage)) func() {
	if rt.DiskMB <= 0 || interval <= 0 {
		return func() {}
	}
	// 磁盘镜像模式由文件系统强制上限（写满返回 ENOSPC），无需执行中测量与终止命令。
	if di, ok := eng.(RuntimeDiskImages); ok {
		if _, hard := di.DiskUsage(rt.UserID.String()); hard {
			return func() {}
		}
	}
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	run.Go(wctx, "runtime-disk-watch-"+rt.ID.String(), func(ctx context.Context) error {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				u, err := s.measureRuntimeDisk(ctx, eng, rt)
				if err != nil {
					continue
				}
				if u.Full() {
					onFull(u)
					return nil
				}
			}
		}
	}, nil)
	return func() {
		cancel()
		<-done
	}
}

// RefreshRuntimeDiskUsage 刷新全部活跃运行时的用量缓存（周期维护任务调用），返回测量的运行时数。
func (s *Service) RefreshRuntimeDiskUsage(ctx context.Context) (int, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return 0, nil
	}
	var rows []*UserRuntime
	if err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		rows, e = s.runtimeActiveRowsTx(ctx, tx, false)
		return e
	}); err != nil {
		return 0, err
	}
	keep := make(map[uuid.UUID]bool, len(rows))
	for _, rt := range rows {
		keep[rt.ID] = true
	}
	sharedRuntimeDisk.retain(keep)
	n := 0
	for _, rt := range rows {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if _, err := s.measureRuntimeDisk(ctx, eng, rt); err != nil {
			s.logRuntimeWarn("周期测量运行时磁盘用量失败", "runtime_id", rt.ID.String(), "err", err)
			continue
		}
		n++
	}
	return n, nil
}

// runtimeDiskENOSPCWarning 在镜像模式下命令因空间不足失败（或执行后已写满）时返回业务化提示；否则返回空串。
func (s *Service) runtimeDiskENOSPCWarning(ctx context.Context, eng RuntimeEngine, rt *UserRuntime, res *sandbox.ExecResult) string {
	di, ok := eng.(RuntimeDiskImages)
	if !ok || res == nil {
		return ""
	}
	if _, hard := di.DiskUsage(rt.UserID.String()); !hard {
		return ""
	}
	u, err := s.measureRuntimeDisk(ctx, eng, rt)
	if err != nil {
		return ""
	}
	nospace := false
	for _, b := range [][]byte{res.StderrHead, res.StderrTail, res.StdoutTail} {
		if strings.Contains(string(b), "No space left on device") {
			nospace = true
		}
	}
	if !nospace && !u.Full() {
		return ""
	}
	return fmt.Sprintf("工作区已满（已用 %d MB / 上限 %d MB）：写入因磁盘空间不足失败，请删除不需要的文件（下载包、构建产物、日志）后重试；仍不够用请联系管理员调整磁盘上限", u.UsedMB(), u.LimitMB)
}

// logRuntimeWarn 记录运行时告警日志（Logger 由 Deps 回填默认值）。
func (s *Service) logRuntimeWarn(msg string, args ...any) {
	if s.d.Logger != nil {
		s.d.Logger.Warn(msg, args...)
	}
}
