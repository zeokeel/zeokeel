package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// TestIntegrationCgroupPidsLimit 验证真实 cgroup v2 限额（pids.max）。
//
// 能力探测：需要 /sys/fs/cgroup 为 cgroup2、当前容器可写委派（能在其下创建目录并启用控制器）、
// 且能把进程迁入子 cgroup；否则 Skip 并说明条件。
// （本仓库开发容器 /sys/fs/cgroup 是只读挂载且父 cgroup 未启用控制器委派，内核会把子 cgroup 标为
// domain invalid 并拒绝迁入进程，因此真实限额强制在本环境无法验证；限额文件生成/清理由 cgroup_test.go 覆盖。）
func TestIntegrationCgroupPidsLimit(t *testing.T) {
	requireRoot(t)
	if testing.Short() {
		t.Skip("short 模式跳过 cgroup 集成测试")
	}
	if !isCgroup2("/sys/fs/cgroup") {
		t.Skip("本环境 /sys/fs/cgroup 不是 cgroup2 挂载，跳过真实 cgroup 限额验证")
	}
	root := "/sys/fs/cgroup/zeokeel-it-" + strconv.Itoa(os.Getpid())
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Skipf("本环境 cgroup 未委派（无法在 /sys/fs/cgroup 下创建目录：%v）；真实限额验证需容器运行时把 cgroup v2 子树委派给 root（可写 /sys/fs/cgroup 且父 cgroup 已启用 cpu/memory/pids 控制器）", err)
	}
	cleanupRoot := func() {
		_ = os.RemoveAll(filepath.Join(root, "probe"))
		_ = os.RemoveAll(filepath.Join(root, "exec-probe"))
		_ = os.Remove(root)
	}
	defer cleanupRoot()

	limits := Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 64}
	if err := ensureCgroupControllers(root, limits); err != nil {
		t.Skipf("本环境 cgroup 控制器不可委派，跳过真实限额验证: %v", err)
	}
	// 探测能否把进程迁入子 cgroup：若父 cgroup 仍有进程，子 cgroup 为 domain invalid，写入 cgroup.procs 会 EIO。
	probe := filepath.Join(root, "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Skipf("无法创建探测子 cgroup: %v", err)
	}
	child := exec.Command("sleep", "5")
	if err := child.Start(); err != nil {
		t.Skipf("无法启动探测子进程: %v", err)
	}
	writeErr := os.WriteFile(filepath.Join(probe, "cgroup.procs"), []byte(strconv.Itoa(child.Process.Pid)+"\n"), 0o600)
	_ = child.Process.Kill()
	_ = child.Wait()
	_ = os.Remove(probe)
	if writeErr != nil {
		t.Skipf("无法把进程迁入子 cgroup（父 cgroup 仍有进程 → 子 cgroup 为 domain invalid），跳过真实限额验证: %v", writeErr)
	}

	// 环境具备真实 cgroup 限额条件：运行沙箱验证 pids.max 生效。
	f := newFixture(t, func(c *RuntimeConfig) {
		c.DisableCgroup = false
		c.CgroupRoot = root
	})
	s := f.session("rt-cgroup", 100001)
	s.Limits = limits
	tok := f.nextToken()
	req := ExecRequest{
		Session: s,
		Command: []string{"/bin/helper", "tree", "40", "800", tok},
		Env:     []string{"GOMAXPROCS=1"}, // 减少 Go runtime 线程数，避免 pids 限额被解释器线程占满
		Timeout: 15 * time.Second,
	}
	res, err := f.m.Exec(context.Background(), req)
	if err != nil {
		t.Fatalf("cgroup 限额执行失败: %v", err)
	}
	out := string(res.StdoutHead)
	if !regexp.MustCompile(`spawn-err=[1-9]`).MatchString(out) {
		t.Fatalf("pids.max=%d 应阻止部分子进程派生，实际输出: %q（stderr=%q）", limits.PidsLimit, out, res.StderrHead)
	}
	// 执行级 cgroup 目录应在执行结束后被清理（cgroup2 上 rmdir）
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.Name() != "" && e.Name() != "cgroup.controllers" && e.Name() != "cgroup.subtree_control" && len(e.Name()) > 5 && e.Name()[:5] == "exec-" {
			t.Errorf("执行结束后 cgroup 目录未清理: %s", e.Name())
		}
	}
	_ = fmt.Sprint()
}
