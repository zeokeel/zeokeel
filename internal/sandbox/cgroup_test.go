package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCgroupWritesLimits(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "exec-1")
	c, err := newCgroup(dir, Limits{CPUMillis: 500, MemoryMB: 64, PidsLimit: 16, DiskMB: 128})
	if err != nil {
		t.Fatalf("newCgroup 失败: %v", err)
	}
	if c.Dir() != dir {
		t.Fatalf("Dir = %q", c.Dir())
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		return string(b)
	}
	// CPUMillis 是毫核（1000 = 1 核）；cpu.max 是"每 100000 微秒周期内可用的微秒数"：500 毫核 = 50000。
	// 走查 B1 根因（ADR-363）：曾把毫核直接写成微秒（"500 100000" = 0.5% CPU），默认 1 核实际只有 1%，pip 安装要 3 分钟。
	if got := read("cpu.max"); got != "50000 100000\n" {
		t.Errorf("cpu.max = %q，期望 50000 100000（0.5 核）", got)
	}
	if got := read("memory.max"); got != "67108864\n" {
		t.Errorf("memory.max = %q", got)
	}
	if got := read("pids.max"); got != "16\n" {
		t.Errorf("pids.max = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "io.max")); !os.IsNotExist(err) {
		t.Errorf("未配置 IO 限速时不应写 io.max")
	}
}

// 默认 1 核 / 多核限额换算为 cpu.max 微秒配额（ADR-363）。
func TestCgroupCPUMaxQuotaFromMillicores(t *testing.T) {
	t.Parallel()
	for millis, want := range map[int]string{1000: "100000 100000\n", 1500: "150000 100000\n", 2000: "200000 100000\n", 1: "1000 100000\n"} {
		dir := filepath.Join(t.TempDir(), "exec")
		if _, err := newCgroup(dir, Limits{CPUMillis: millis, MemoryMB: 64, PidsLimit: 16, DiskMB: 128}); err != nil {
			t.Fatalf("newCgroup: %v", err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "cpu.max"))
		if string(b) != want {
			t.Errorf("CPUMillis=%d：cpu.max = %q，期望 %q", millis, b, want)
		}
	}
}

func TestCgroupIOMaxOptional(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "exec-io")
	c, err := newCgroup(dir, Limits{CPUMillis: 1000, MemoryMB: 32, PidsLimit: 8, DiskMB: 64, IODevice: "8:0", IOMaxBytesPerSec: 1048576})
	if err != nil {
		t.Fatalf("newCgroup 失败: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(c.Dir(), "io.max"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "8:0 rbps=1048576 wbps=1048576\n" {
		t.Errorf("io.max = %q", got)
	}
}

func TestCgroupAddPIDAndKill(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "exec-2")
	c, err := newCgroup(dir, Limits{CPUMillis: 1000, MemoryMB: 32, PidsLimit: 8, DiskMB: 64})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.AddPID(context.Background(), 4321); err != nil {
		t.Fatalf("AddPID 失败: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "4321\n" {
		t.Fatalf("cgroup.procs = %q", b)
	}
	// 无 cgroup.kill 文件时回退到逐个杀 procs（假目录中进程不存在，忽略 ESRCH）
	if err := c.Kill(context.Background()); err != nil {
		t.Fatalf("Kill 回退失败: %v", err)
	}
	// 有 cgroup.kill 时写入 1
	if err := os.WriteFile(filepath.Join(dir, "cgroup.kill"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.Kill(context.Background()); err != nil {
		t.Fatalf("Kill 失败: %v", err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "cgroup.kill"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "1" {
		t.Fatalf("cgroup.kill = %q", b)
	}
	if err := c.Remove(context.Background()); err != nil {
		t.Fatalf("Remove 失败: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("Remove 后目录仍存在")
	}
}

func TestCgroupEnsureControllers(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// 模拟 cgroup2 目录：cgroup.controllers 列出可用控制器
	if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpu io memory pids\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureCgroupControllers(root, Limits{CPUMillis: 1000, MemoryMB: 32, PidsLimit: 8, DiskMB: 64}); err != nil {
		t.Fatalf("ensureCgroupControllers 失败: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "cgroup.subtree_control"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, ctl := range []string{"+cpu", "+memory", "+pids"} {
		if !strings.Contains(got, ctl) {
			t.Errorf("subtree_control %q 缺少 %s", got, ctl)
		}
	}
	if strings.Contains(got, "+io") {
		t.Errorf("未配置 io 限速不应启用 io 控制器: %q", got)
	}
	// 缺少 memory 控制器应报错
	root2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(root2, "cgroup.controllers"), []byte("cpu pids\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureCgroupControllers(root2, Limits{CPUMillis: 1000, MemoryMB: 32, PidsLimit: 8, DiskMB: 64}); err == nil {
		t.Fatal("缺少 memory 控制器应报错")
	}
}

func TestCgroupPrepareRealCapability(t *testing.T) {
	t.Parallel()
	// 本机 /sys/fs/cgroup 可能是只读挂载（容器 cgroup 未委派）：只做能力探测，不视为失败。
	if !isCgroup2("/sys/fs/cgroup") {
		t.Skip("/sys/fs/cgroup 不是 cgroup2 挂载")
	}
	root := "/sys/fs/cgroup/zeokeel-capability-probe"
	err := os.MkdirAll(root, 0o755)
	if err == nil {
		err = os.Remove(root)
	}
	if err != nil {
		t.Skipf("cgroup 未委派（无法在 /sys/fs/cgroup 下创建目录）: %v", err)
	}
}
