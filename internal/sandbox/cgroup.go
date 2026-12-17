package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// cgroup2Magic 是 cgroup v2 文件系统的 statfs 魔数。
const cgroup2Magic = 0x63677270

// isCgroup2 判断 path 是否位于 cgroup2 挂载上。
func isCgroup2(path string) bool {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return false
	}
	return int64(st.Type) == cgroup2Magic
}

// cgroup 是一次执行的 cgroup v2 目录（位于 RuntimeConfig.CgroupRoot 之下）。
// 限额在创建时写入：cpu.max / memory.max / pids.max /（可选）io.max。
type cgroup struct {
	dir    string
	limits Limits
}

// newCgroup 创建 cgroup 目录并写入限额文件。
func newCgroup(dir string, limits Limits) (*cgroup, error) {
	if dir == "" {
		return nil, fmt.Errorf("cgroup 目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 cgroup 目录 %q 失败: %w", dir, err)
	}
	c := &cgroup{dir: dir, limits: limits}
	if err := c.writeLimits(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return c, nil
}

// memoryCurrent 读取 memory.current（字节）；nil 或读取失败返回 0（资源视图按 0 估算已用量）。
func (c *cgroup) memoryCurrent() int64 {
	if c == nil {
		return 0
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "memory.current"))
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// Dir 返回 cgroup 目录路径。
func (c *cgroup) Dir() string { return c.dir }

// cpuPeriodMicros 是 cpu.max 的调度周期（微秒）。
const cpuPeriodMicros = 100000

// cpuQuotaMicros 把毫核（1000 = 1 核）换算为每周期可用的微秒数（内核下限 1000 微秒）。
// 走查 B1 根因（ADR-363）：曾把毫核原样写成微秒，默认 1 核实际只有 1% CPU。
func cpuQuotaMicros(millis int) int64 {
	q := int64(millis) * cpuPeriodMicros / 1000
	if q < 1000 {
		q = 1000
	}
	return q
}

// writeLimits 写入 cpu.max / memory.max / pids.max / 可选 io.max。
func (c *cgroup) writeLimits() error {
	l := c.limits
	if err := writeCgroupFile(filepath.Join(c.dir, "cpu.max"), fmt.Sprintf("%d %d\n", cpuQuotaMicros(l.CPUMillis), cpuPeriodMicros)); err != nil {
		return err
	}
	if err := writeCgroupFile(filepath.Join(c.dir, "memory.max"), strconv.FormatInt(int64(l.MemoryMB)<<20, 10)+"\n"); err != nil {
		return err
	}
	if err := writeCgroupFile(filepath.Join(c.dir, "pids.max"), strconv.Itoa(l.PidsLimit)+"\n"); err != nil {
		return err
	}
	if l.IODevice != "" && l.IOMaxBytesPerSec > 0 {
		// io.max 以字节/秒限制读写带宽；磁盘容量配额（disk_mb）由平台周期测量 upper+workspace 用量强制（ADR-188），不在 cgroup 内。
		val := fmt.Sprintf("%s rbps=%d wbps=%d\n", l.IODevice, l.IOMaxBytesPerSec, l.IOMaxBytesPerSec)
		if err := writeCgroupFile(filepath.Join(c.dir, "io.max"), val); err != nil {
			return err
		}
	}
	return nil
}

// writeCgroupFile 向 cgroup 控制文件写入内容（与 shell `echo > file` 相同：O_WRONLY|O_CREATE|O_TRUNC）。
func writeCgroupFile(path, content string) error {
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写入 cgroup 文件 %q 失败: %w", path, err)
	}
	return nil
}

// AddPID 把进程加入该 cgroup（写入 cgroup.procs）。必须先于命令 fork 子进程（cgroup 委派提前）。
func (c *cgroup) AddPID(ctx context.Context, pid int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if pid <= 0 {
		return fmt.Errorf("非法 pid: %d", pid)
	}
	if err := writeCgroupFile(filepath.Join(c.dir, "cgroup.procs"), strconv.Itoa(pid)+"\n"); err != nil {
		return fmt.Errorf("把 pid %d 加入 cgroup 失败: %w", pid, err)
	}
	return nil
}

// Procs 读取 cgroup.procs 中的进程列表；文件不存在时返回空。
func (c *cgroup) Procs(ctx context.Context) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "cgroup.procs"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 cgroup.procs 失败: %w", err)
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		if err != nil || pid <= 0 {
			continue
		}
		out = append(out, pid)
	}
	return out, nil
}

// Kill 杀掉 cgroup 中全部进程：优先写 cgroup.kill=1（cgroup v2 原子杀）；旧内核无该文件时回退逐个 SIGKILL。
func (c *cgroup) Kill(ctx context.Context) error {
	killPath := filepath.Join(c.dir, "cgroup.kill")
	err := writeCgroupFile(killPath, "1")
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("写 cgroup.kill 失败: %w", err)
	}
	pids, perr := c.Procs(ctx)
	if perr != nil {
		return perr
	}
	for _, pid := range pids {
		if kerr := unix.Kill(pid, unix.SIGKILL); kerr != nil && !errors.Is(kerr, unix.ESRCH) {
			return fmt.Errorf("杀 cgroup 进程 %d 失败: %w", pid, kerr)
		}
	}
	return nil
}

// Remove 删除 cgroup 目录：cgroup2 上只能 rmdir（不能删除控制文件），进程未退出时会 EBUSY/ENOTEMPTY，短暂重试；
// 普通目录（测试用假 cgroup）走 RemoveAll。重试等待可被 ctx 取消。
func (c *cgroup) Remove(ctx context.Context) error {
	if !isCgroup2(c.dir) {
		if err := os.RemoveAll(c.dir); err != nil {
			return fmt.Errorf("删除 cgroup 目录 %q 失败: %w", c.dir, err)
		}
		return nil
	}
	var err error
	for i := 0; i < 40; i++ {
		if err = unix.Rmdir(c.dir); err == nil {
			return nil
		}
		if !errors.Is(err, unix.EBUSY) && !errors.Is(err, unix.ENOTEMPTY) {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("删除 cgroup 目录 %q 被取消: %w", c.dir, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	return fmt.Errorf("删除 cgroup 目录 %q 失败: %w", c.dir, err)
}

// ensureCgroupControllers 在 cgroup 父目录启用本次限额需要的控制器（写 cgroup.subtree_control），
// 并在控制器不可用时给出明确错误。要求父目录当前无进程（zeokeel 父目录只放子 cgroup，不放进程）。
func ensureCgroupControllers(root string, limits Limits) error {
	availRaw, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if err != nil {
		return fmt.Errorf("读取 cgroup.controllers 失败（%q 不是已委派的 cgroup v2 目录？）: %w", root, err)
	}
	avail := map[string]bool{}
	for _, f := range strings.Fields(string(availRaw)) {
		avail[f] = true
	}
	required := []string{"cpu", "memory", "pids"}
	if limits.IODevice != "" && limits.IOMaxBytesPerSec > 0 {
		required = append(required, "io")
	}
	var missing []string
	for _, ctl := range required {
		if !avail[ctl] {
			missing = append(missing, ctl)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("cgroup 控制器不可用：缺少 %s（%q 的 cgroup.controllers=%q）", strings.Join(missing, "、"), root, strings.TrimSpace(string(availRaw)))
	}
	var b strings.Builder
	for _, ctl := range required {
		b.WriteString("+" + ctl + " ")
	}
	b.WriteString("\n")
	if err := writeCgroupFile(filepath.Join(root, "cgroup.subtree_control"), b.String()); err != nil {
		return fmt.Errorf("启用 cgroup 控制器失败（父 cgroup 可能仍有进程，需由容器运行时委派）: %w", err)
	}
	return nil
}
