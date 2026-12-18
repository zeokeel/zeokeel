package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 真实 rootfs 资源视图集成测试（ADR-268～270）：沙箱内 free / nproc / df 看到的应是分配给它的资源。
//
// 需要：root、真实 rootfs（含 procps/coreutils/python3），由环境变量 ZEOKEEL_TEST_REAL_ROOTFS 指向 rootfs 根目录
// （其下唯一一个 64 位 sha256 目录为基础镜像，只作只读 lower 使用，不会写入）；未设置时 Skip。
// cgroup 用独立的测试父目录 /sys/fs/cgroup/zeokeel-it-res-<pid>（不可委派时 Skip cgroup 部分）。

type realRootfsFixture struct {
	m    *Manager
	sess Session
	base string
}

func newRealRootfsFixture(t *testing.T, mod ...func(*RuntimeConfig)) *realRootfsFixture {
	t.Helper()
	requireRoot(t)
	if testing.Short() {
		t.Skip("short 模式跳过真实 rootfs 沙箱测试")
	}
	rootfs := os.Getenv("ZEOKEEL_TEST_REAL_ROOTFS")
	if rootfs == "" {
		t.Skip("未设置 ZEOKEEL_TEST_REAL_ROOTFS（真实 rootfs 根目录），跳过资源视图真实沙箱测试")
	}
	sha := ""
	entries, err := os.ReadDir(rootfs)
	if err != nil {
		t.Skipf("读取 %s 失败: %v", rootfs, err)
	}
	for _, e := range entries {
		if baseImageRe.MatchString(e.Name()) {
			sha = e.Name()
		}
	}
	if sha == "" {
		t.Skipf("%s 下没有基础镜像目录", rootfs)
	}
	base := traversableTempDir(t)
	cfg := DefaultRuntimeConfig()
	cfg.Enabled = true
	cfg.RootfsDir = rootfs
	cfg.UsersDir = filepath.Join(base, "users")
	cfg.StagingDir = filepath.Join(cfg.UsersDir, ".staging")
	cfg.UIDRange = "100000-100010"
	cfg.Limits = Limits{CPUMillis: 1500, MemoryMB: 300, PidsLimit: 128, DiskMB: 200, ScratchMB: 120}
	cfg.DiskMode = DiskModeAuto // 与生产配置默认一致：能用磁盘镜像就用
	cgRoot := "/sys/fs/cgroup/zeokeel-it-res-" + strconv.Itoa(os.Getpid())
	if err := os.MkdirAll(cgRoot, 0o755); err != nil || ensureCgroupControllers(cgRoot, cfg.Limits) != nil {
		t.Logf("cgroup 不可委派，本用例以 DisableCgroup 运行（内存/CPU 视图仍按限额生成）")
		cfg.DisableCgroup = true
		_ = os.Remove(cgRoot)
	} else {
		cfg.CgroupRoot = cgRoot
		t.Cleanup(func() { _ = os.Remove(cgRoot) })
	}
	for _, f := range mod {
		f(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = m.ReleaseDisks(context.Background()) })
	return &realRootfsFixture{m: m, base: base, sess: Session{UserID: "user-res", RuntimeID: "rt-res", BaseImage: sha, HostUID: 100003, HostGID: 100003, Limits: cfg.Limits}}
}

func (f *realRootfsFixture) sh(t *testing.T, script string) string {
	t.Helper()
	res, err := f.m.Exec(context.Background(), ExecRequest{Session: f.sess, Command: []string{"/bin/sh", "-c", script}, Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("Exec(%q): %v", script, err)
	}
	out := string(res.StdoutHead) + string(res.StderrHead)
	if len(res.Warnings) > 0 {
		t.Logf("warnings: %v", res.Warnings)
	}
	return out
}

func firstInt(t *testing.T, re *regexp.Regexp, s string) int {
	t.Helper()
	m := re.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("输出中找不到 %s：\n%s", re, s)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// TestIntegrationResourceViewRealRootfs：free -m / nproc / python os.cpu_count / getconf / df -m 等于配额。
func TestIntegrationResourceViewRealRootfs(t *testing.T) {
	f := newRealRootfsFixture(t)
	out := f.sh(t, `echo "== free -m"; free -m; echo "== nproc"; nproc; echo "== nproc --all"; nproc --all;`+
		` echo "== getconf"; getconf _NPROCESSORS_ONLN; echo "== python"; python3 -c 'import os;print("py", os.cpu_count())';`+
		` echo "== cpuinfo"; grep -c ^processor /proc/cpuinfo; echo "== stat"; grep -c '^cpu[0-9]' /proc/stat;`+
		` echo "== df -m"; df -m / /mnt/workspace; echo "== hostname"; hostname; echo "== dmesg"; dmesg 2>&1 | head -2; echo "== cgroup"; ls /sys/fs/cgroup | head -3; echo "== mounts"; cat /proc/mounts; cat /proc/loadavg /proc/uptime`)
	t.Logf("沙箱内输出：\n%s", out)

	if got := firstInt(t, regexp.MustCompile(`(?m)^(?:Mem|内存)：?:?\s+(\d+)`), out); got != 300 {
		t.Errorf("free -m 总内存 = %d，期望 300", got)
	}
	if got := firstInt(t, regexp.MustCompile(`(?m)^== nproc\n(\d+)`), out); got != 2 {
		t.Errorf("nproc = %d，期望 2（1500m → ceil 2）", got)
	}
	if got := firstInt(t, regexp.MustCompile(`(?m)^== nproc --all\n(\d+)`), out); got != 2 {
		t.Errorf("nproc --all = %d，期望 2", got)
	}
	if got := firstInt(t, regexp.MustCompile(`py (\d+)`), out); got != 2 {
		t.Errorf("python os.cpu_count = %d，期望 2", got)
	}
	if got := firstInt(t, regexp.MustCompile(`(?m)^== cpuinfo\n(\d+)`), out); got != 2 {
		t.Errorf("/proc/cpuinfo processor 数 = %d，期望 2", got)
	}
	if got := firstInt(t, regexp.MustCompile(`(?m)^== stat\n(\d+)`), out); got != 2 {
		t.Errorf("/proc/stat cpuN 行数 = %d，期望 2", got)
	}
	if strings.Contains(out, "dmesg: read kernel buffer") == false && !strings.Contains(out, "Operation not permitted") {
		t.Logf("dmesg 输出（应被拒绝）：见上")
	}
	if f.m.DiskMode() != DiskModeImage {
		t.Logf("本机不能使用磁盘镜像（%s），跳过 df 断言", f.m.DiskModeReason())
	} else {
		// df -m（ADR-462）：/ 显示会话临时空间上限（120），/mnt/workspace 显示工作区上限（200）；ext4 元数据开销已补偿，允许 ±2MB
		dfRe := regexp.MustCompile(`(?m)^\S+\s+(\d+)\s+\d+\s+\d+\s+\d+%\s+(/|/mnt/workspace)$`)
		ms := dfRe.FindAllStringSubmatch(out, -1)
		if len(ms) != 2 {
			t.Fatalf("df -m 输出应有 / 与 /mnt/workspace 两行：\n%s", out)
		}
		for _, m := range ms {
			n, _ := strconv.Atoi(m[1])
			want := 200
			if m[2] == "/" {
				want = 120
			}
			if n < want-2 || n > want+2 {
				t.Errorf("df -m %s 容量 = %d MB，期望约 %d", m[2], n, want)
			}
		}
	}
}

// TestIntegrationDiskImageENOSPCAndRemount：写超配额得到 ENOSPC；释放（模拟平台重启）后再执行，数据仍在。
func TestIntegrationDiskImageENOSPCAndRemount(t *testing.T) {
	f := newRealRootfsFixture(t, func(c *RuntimeConfig) { c.DiskMode = DiskModeImage })
	if f.m.DiskMode() != DiskModeImage {
		t.Skipf("本机不支持磁盘镜像模式：%s", f.m.DiskModeReason())
	}
	out := f.sh(t, `echo keep > /mnt/workspace/keep.txt; dd if=/dev/zero of=/mnt/workspace/big bs=1M count=400 2>&1 | grep -i "space"; df -m /mnt/workspace | tail -1`)
	t.Logf("写满输出：\n%s", out)
	if !strings.Contains(out, "No space left on device") {
		t.Fatalf("写超配额应得到 ENOSPC：\n%s", out)
	}
	// 模拟平台重启：卸载全部镜像（新 Manager 不知道旧挂载），重新执行应自动重新挂载且数据仍在。
	if err := f.m.ReleaseDisks(context.Background()); err != nil {
		t.Fatalf("ReleaseDisks: %v", err)
	}
	m2, err := New(f.m.Config())
	if err != nil {
		t.Fatal(err)
	}
	f.m = m2
	t.Cleanup(func() { _ = m2.ReleaseDisks(context.Background()) })
	out = f.sh(t, `cat /mnt/workspace/keep.txt; rm -f /mnt/workspace/big; df -m /mnt/workspace | tail -1`)
	if !strings.Contains(out, "keep") {
		t.Fatalf("重新挂载后数据应仍在：\n%s", out)
	}
}

// TestIntegrationMeminfoDynamicRealRootfs（ADR-297）：命令运行期间 /proc/meminfo 的已用量随 cgroup memory.current 刷新；
// 沙箱内不能改写 /proc/meminfo。
func TestIntegrationMeminfoDynamicRealRootfs(t *testing.T) {
	f := newRealRootfsFixture(t)
	if f.m.cfg.DisableCgroup {
		t.Skip("cgroup 不可委派：动态内存视图依赖 cgroup memory.current")
	}
	out := f.sh(t, `grep meminfo /proc/self/mountinfo; `+
		`python3 -c 'import time,re; f=lambda: int(re.search(r"MemAvailable:\s+(\d+)", open("/proc/meminfo").read()).group(1))//1024; a=f(); b=b"x"*(150*1024*1024); time.sleep(2.5); print("avail", a, f())'; `+
		`echo x > /proc/meminfo 2>/dev/null && echo "writable" || echo "readonly"`)
	t.Logf("沙箱内输出：\n%s", out)
	m := regexp.MustCompile(`avail (\d+) (\d+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("输出中找不到可用内存：\n%s", out)
	}
	before, during := firstInt(t, regexp.MustCompile(`avail (\d+)`), out), 0
	during, _ = strconv.Atoi(m[2])
	if during > before-100 {
		t.Fatalf("分配 150MB 后可用量应随之减少：before=%dMB during=%dMB", before, during)
	}
	if strings.Contains(out, "users/.staging") {
		t.Fatalf("mountinfo 不应泄露宿主 users_dir 路径：\n%s", out)
	}
	if !strings.Contains(out, "readonly") {
		t.Fatal("沙箱内不应能改写 /proc/meminfo")
	}
}
