package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// StaleCleanup 是一次陈旧执行资源回收的结果（评审 #5：崩溃遗留的执行目录、暂存挂载与执行级 cgroup）。
type StaleCleanup struct {
	ExecDirs    []string `json:"execDirs"`    // users/<u>/sessions/<rt>/exec-*
	StagingDirs []string `json:"stagingDirs"` // <staging>/exec-*（含卸载遗留的 proc/sysfs 暂存挂载）
	Cgroups     []string `json:"cgroups"`     // <cgroup_root>/exec-*（仅空 cgroup）
	Warnings    []string `json:"warnings,omitempty"`
}

// Empty 报告是否没有回收任何对象。
func (r StaleCleanup) Empty() bool {
	return len(r.ExecDirs) == 0 && len(r.StagingDirs) == 0 && len(r.Cgroups) == 0
}

// markExecActive 登记/注销本进程在途执行（周期回收不得触碰在途执行的目录：在其它挂载命名空间中
// rmdir 挂载点会让内核把该挂载摘掉，正在运行的沙箱会失去根文件系统）。
func (m *Manager) markExecActive(execID string, active bool) {
	m.activeMu.Lock()
	defer m.activeMu.Unlock()
	if m.active == nil {
		m.active = map[string]bool{}
	}
	if active {
		m.active[execID] = true
	} else {
		delete(m.active, execID)
	}
}

func (m *Manager) execActive(name string) bool {
	id := strings.TrimPrefix(name, "exec-")
	m.activeMu.Lock()
	defer m.activeMu.Unlock()
	return m.active[id]
}

// CleanupStale 回收崩溃遗留的执行级资源：修改时间早于 olderThan 且不属于本进程在途执行的
//   - 会话目录下的 exec-* 执行目录（overlay 挂载点/workdir；upper 与 workspace 不动）；
//   - 暂存目录下的 exec-*（先 MNT_DETACH 卸载可能遗留的 proc/sysfs 暂存挂载）；
//   - cgroup 根下的 exec-*（只删除没有进程的空 cgroup；有进程的留给下一轮/人工处理）。
//
// 年龄门槛保护同宿主其它实例刚创建、尚未登记到本进程的目录；serve 启动时与周期维护任务各调用一次。
func (m *Manager) CleanupStale(ctx context.Context, olderThan time.Duration) (StaleCleanup, error) {
	var rep StaleCleanup
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	cutoff := time.Now().Add(-olderThan)
	stale := func(path string) bool {
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
		return fi.ModTime().Before(cutoff) && !m.execActive(filepath.Base(path))
	}

	execDirs, _ := filepath.Glob(filepath.Join(m.cfg.UsersDir, "*", "sessions", "*", "exec-*"))
	for _, d := range execDirs {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if !stale(d) {
			continue
		}
		if err := os.RemoveAll(d); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("删除遗留执行目录 %s 失败: %v", d, err))
			continue
		}
		rep.ExecDirs = append(rep.ExecDirs, d)
	}

	if m.cfg.StagingDir != "" {
		stages, _ := filepath.Glob(filepath.Join(m.cfg.StagingDir, "exec-*"))
		for _, d := range stages {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			if !stale(d) {
				continue
			}
			for _, sub := range []string{"proc", "sys", "view"} { // view：动态内存视图 tmpfs（ADR-297）
				if err := unix.Unmount(filepath.Join(d, sub), unix.MNT_DETACH); err != nil &&
					!errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("卸载遗留暂存挂载 %s/%s 失败: %v", d, sub, err))
				}
			}
			if err := os.RemoveAll(d); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("删除遗留暂存目录 %s 失败: %v", d, err))
				continue
			}
			rep.StagingDirs = append(rep.StagingDirs, d)
		}
	}

	if !m.cfg.DisableCgroup && m.cfg.CgroupRoot != "" {
		cgs, _ := filepath.Glob(filepath.Join(m.cfg.CgroupRoot, "exec-*"))
		for _, d := range cgs {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			if !stale(d) {
				continue
			}
			cg := &cgroup{dir: d}
			if pids, err := cg.Procs(ctx); err != nil || len(pids) > 0 {
				continue
			}
			if err := cg.Remove(ctx); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("删除遗留 cgroup %s 失败: %v", d, err))
				continue
			}
			rep.Cgroups = append(rep.Cgroups, d)
		}
	}
	return rep, nil
}
