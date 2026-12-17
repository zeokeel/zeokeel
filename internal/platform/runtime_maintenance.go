package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 运行时周期维护（评审 #5，ADR-189）：serve 内置定时任务，替代「只在下一次 Exec/Ensure 时惰性回收、其余靠人工
// `zeokeel runtime gc`」。每轮依次：
//  1. GC：TTL 到期/僵死运行时回收（删会话 upper、保留 workspace、释放 uid 与网络）、终态残留目录清理、
//     出网记录保留期清理、（显式配置时）workspace 保留期清理——与 `zeokeel runtime gc` 同一实现；
//  2. 崩溃遗留执行资源回收（exec-* 执行目录、暂存挂载、空 cgroup；引擎实现 RuntimeStaleCleaner 时）；
//  3. 刷新活跃运行时的磁盘用量（ADR-188 的员工/管理员可见用量与执行前配额检查）；
//  4. 工作区文件：重试待删除文件、清理孤儿临时文件（ADR-302）；
//  5. 助理草稿区 / 归档区到期清理与一次性升级整理（ADR-359～362，每小时最多一轮）。
// 任一步失败只记入结果与日志，不中断后续步骤；下一轮重试。

// RuntimeMaintenanceInterval 是 serve 内运行时维护任务的周期。
const RuntimeMaintenanceInterval = 5 * time.Minute

// RuntimeStaleExecAge 是遗留执行资源的回收年龄门槛：只回收修改时间早于此的 exec-* 目录与 cgroup，
// 保护同宿主其它实例刚创建的目录（本进程在途执行另有登记，任何年龄都不回收）。
const RuntimeStaleExecAge = time.Hour

// RuntimeStaleCleaner 是可选的引擎能力：回收崩溃遗留的执行级资源（SandboxEngine 实现）。
type RuntimeStaleCleaner interface {
	CleanupStaleExecs(ctx context.Context, olderThan time.Duration) (sandbox.StaleCleanup, error)
}

// RuntimeMaintenanceResult 是一轮维护的结果（日志用）。
type RuntimeMaintenanceResult struct {
	GC          *RuntimeGCResult
	Stale       sandbox.StaleCleanup
	DiskMeasure int
	// Files 是工作区待删除文件重试与孤儿临时文件清理（ADR-302）。
	Files WorkspaceFileCleanupResult
	// Areas 是草稿区 / 归档区清理与升级整理（ADR-359～362）。
	Areas  AgentAreaCleanupResult
	Errors []string
}

// Empty 报告本轮是否没有任何回收动作与错误。
func (r RuntimeMaintenanceResult) Empty() bool {
	return (r.GC == nil || (r.GC.Deleted == 0 && r.GC.EgressDeleted == 0)) && r.Stale.Empty() && r.Files == (WorkspaceFileCleanupResult{}) && r.Areas == (AgentAreaCleanupResult{}) && len(r.Errors) == 0
}

// RuntimeMaintenance 执行一轮运行时维护（见文件头）。未注入引擎时什么也不做。
func (s *Service) RuntimeMaintenance(ctx context.Context) RuntimeMaintenanceResult {
	var res RuntimeMaintenanceResult
	eng := s.runtimeEngine()
	if eng == nil {
		return res
	}
	if gc, err := s.RuntimeGC(ctx, false); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("回收过期运行时失败: %v", err))
	} else {
		res.GC = gc
	}
	if sc, ok := eng.(RuntimeStaleCleaner); ok {
		st, err := sc.CleanupStaleExecs(ctx, RuntimeStaleExecAge)
		res.Stale = st
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("回收遗留执行资源失败: %v", err))
		}
		res.Errors = append(res.Errors, st.Warnings...)
	}
	if n, err := s.RefreshRuntimeDiskUsage(ctx); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("刷新磁盘用量失败: %v", err))
	} else {
		res.DiskMeasure = n
	}
	if fr, err := s.cleanupWorkspaceFiles(ctx); err != nil {
		res.Files = fr
		res.Errors = append(res.Errors, fmt.Sprintf("清理工作区文件失败: %v", err))
	} else {
		res.Files = fr
	}
	ar, err := s.maybeCleanupAgentAreas(ctx)
	res.Areas = ar
	if err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("清理助理草稿区与归档区失败: %v", err))
	}
	return res
}
