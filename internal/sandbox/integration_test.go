package sandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// 集成测试说明：
//   - 需要 Linux + root（与 15.3.3 的部署前置一致）；非 root 或 testing.Short() 时 Skip；
//   - 需要 go 工具链在测试时构建 testdata/helper 静态程序作为最小 rootfs 的 /bin/helper（构建失败或 go 不在 PATH 时 Skip）；
//   - 依赖内核 userns + overlayfs in userns + pivot_root；若本机内核/容器限制导致 init 报告不支持，requireSandbox 会 Skip 并打印原因；
//   - cgroup 真实限额用例在 /sys/fs/cgroup 不可写时单独 Skip（本容器即如此），见 TestIntegrationCgroupPidsLimit。

var (
	helperOnce     sync.Once
	helperBin      string
	helperBuildErr error
	helperTempDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if helperTempDir != "" {
		_ = os.RemoveAll(helperTempDir)
	}
	os.Exit(code)
}

// helperBinary 构建并缓存静态测试 helper。
func helperBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("short 模式跳过沙箱集成测试")
	}
	helperOnce.Do(func() {
		dir, err := os.MkdirTemp("", "zeokeel-sandbox-helper-")
		if err != nil {
			helperBuildErr = err
			return
		}
		helperTempDir = dir
		bin := filepath.Join(dir, "helper")
		cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./testdata/helper")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			helperBuildErr = fmt.Errorf("go build helper 失败: %w: %s", err, strings.TrimSpace(string(out)))
			return
		}
		helperBin = bin
	})
	if helperBuildErr != nil {
		if _, lerr := exec.LookPath("go"); lerr != nil {
			t.Skipf("跳过沙箱集成测试：PATH 中没有 go 工具链，无法构建 rootfs 内的测试 helper（%v）", helperBuildErr)
		}
		// 有 go 却构建失败是真实错误（例如 helper 源码坏了），不能静默跳过成假通过。
		t.Fatalf("构建集成测试 helper 失败: %v", helperBuildErr)
	}
	return helperBin
}

func testImageDigest() string {
	h := sha256.Sum256([]byte("zeokeel-sandbox-test-rootfs-v1"))
	return hex.EncodeToString(h[:])
}

type fixture struct {
	base  string
	m     *Manager
	sha   string
	seq   atomic.Int64
	token string
}

// newFixture 搭建最小 rootfs 与运行时配置（cgroup 默认关闭，真实 cgroup 用例另行开启）。
func newFixture(t *testing.T, mod ...func(*RuntimeConfig)) *fixture {
	t.Helper()
	requireRoot(t)
	bin := helperBinary(t)
	// 沙箱 init 以宿主非特权 uid 运行：测试目录的每一级祖先都必须可穿越（/root 0700 时 t.TempDir 会假失败）。
	base := traversableTempDir(t)
	sha := testImageDigest()
	rootfs := filepath.Join(base, "rootfs")
	shaDir := filepath.Join(rootfs, sha)
	for _, d := range []string{filepath.Join(shaDir, "bin"), filepath.Join(shaDir, "etc"), filepath.Join(shaDir, "opt", "empty"), filepath.Join(shaDir, "opt", "pkg")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(t, bin, filepath.Join(shaDir, "bin", "helper"), 0o755)
	writeFileT(t, filepath.Join(shaDir, "lower.txt"), "lower-v1", 0o644)
	writeFileT(t, filepath.Join(shaDir, "opt", "pkg", "f.txt"), "pkg", 0o644)
	writeFileT(t, filepath.Join(shaDir, "etc", "hostname"), "lower-host", 0o644)

	users := filepath.Join(base, "users")
	cfg := DefaultRuntimeConfig()
	cfg.Enabled = true
	cfg.RootfsDir = rootfs
	cfg.UsersDir = users
	cfg.StagingDir = filepath.Join(users, ".staging")
	cfg.DisableCgroup = true
	cfg.UIDRange = "100000-100010"
	cfg.Limits = Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 64}
	cfg.DiskMode = DiskModeMeasure // 通用夹具不挂磁盘镜像；镜像模式由 integration_diskimage_test.go 覆盖
	for _, f := range mod {
		f(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	f := &fixture{base: base, m: m, sha: sha, token: fmt.Sprintf("zeokeel-tok-%d-%d", os.Getpid(), time.Now().UnixNano())}
	t.Cleanup(func() {
		// 每个用例结束确认无残留进程/挂载（失败不覆盖原错误，仅记录）
		if t.Failed() {
			return
		}
		if pids := findProcsWithToken(f.token); len(pids) > 0 {
			t.Errorf("用例结束后仍有残留进程: %v", pids)
		}
		for _, line := range readMountInfo(t) {
			if strings.Contains(line, f.base) {
				t.Errorf("用例结束后父进程 mountinfo 仍有挂载残留: %s", line)
			}
		}
	})
	return f
}

func (f *fixture) session(runtimeID string, hostUID uint32) Session {
	return Session{
		UserID:    "user-1",
		RuntimeID: runtimeID,
		BaseImage: f.sha,
		HostUID:   hostUID,
		HostGID:   hostUID,
		// Limits 留空：回填配置默认
	}
}

func (f *fixture) nextToken() string {
	n := f.seq.Add(1)
	return fmt.Sprintf("%s-%d", f.token, n)
}

// runHelper 在沙箱内运行 /bin/helper <args...> <token>，并把 token 附在参数末尾用于残留进程扫描。
func (f *fixture) runHelper(t *testing.T, s Session, timeout time.Duration, args ...string) (*ExecResult, error) {
	t.Helper()
	token := f.nextToken()
	argv := append([]string{"/bin/helper"}, args...)
	argv = append(argv, token)
	return f.m.Exec(context.Background(), ExecRequest{Session: s, Command: argv, Timeout: timeout})
}

func TestIntegrationBasicAndFilesystem(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-basic", 100001)
	tok := f.nextToken()
	res, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "probe", tok}, Timeout: 15 * time.Second})
	if err != nil {
		t.Fatalf("Exec(probe) 失败: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d，stderr=%q", res.ExitCode, res.StderrHead)
	}
	out := string(res.StdoutHead)
	for _, want := range []string{
		"uid=0 euid=0 gid=0 egid=0 groups=[]",
		"status.CapEff:\t0000000000000000",
		"status.CapPrm:\t0000000000000000",
		"status.NoNewPrivs:\t1",
		"cwd=/mnt/workspace",
		"hostname=zeokeel-sandbox",
		"proc1root=/",
		"procselfroot=/",
		"lower=lower-v1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("probe 输出缺少 %q：\n%s", want, out)
		}
	}
	// 新 procfs 挂载属于新 pid namespace，NSpid 只显示该命名空间内的 PID（helper 为 PID 1）。
	if !regexp.MustCompile(`(?m)^status\.NSpid:\t1$`).MatchString(out) {
		t.Errorf("helper 应为新 pid namespace 的 PID 1（NSpid=1）：\n%s", out)
	}
	if res.StdoutBytes != int64(len(res.StdoutHead)) || res.StderrBytes != 0 {
		t.Errorf("短输出字节统计异常: stdout=%d stderr=%d", res.StdoutBytes, res.StderrBytes)
	}
	if !bytes.Equal(res.StdoutHead, res.StdoutTail) {
		t.Error("短输出 head 与 tail 应相同")
	}
	if res.StartedAt.IsZero() || res.EndedAt.IsZero() || res.EndedAt.Before(res.StartedAt) {
		t.Errorf("时间戳异常: started=%v ended=%v", res.StartedAt, res.EndedAt)
	}
	if res.TimedOut || res.Canceled {
		t.Errorf("正常完成不应标记超时/取消: %+v", res)
	}

	paths, err := f.m.Layout().SessionPaths(s)
	if err != nil {
		t.Fatal(err)
	}
	// workspace 持久文件：宿主侧属主应为 host_uid，而非 root
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/mnt/workspace/owned.txt", "hello-ws")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("写 workspace 失败: res=%+v err=%v", res, err)
	}
	st := statFileT(t, filepath.Join(paths.WorkspaceDir, "owned.txt"))
	if st.Uid != 100001 || st.Gid != 100001 {
		t.Errorf("workspace 文件宿主属主 = %d:%d，期望 100001:100001", st.Uid, st.Gid)
	}
	if b, _ := os.ReadFile(filepath.Join(paths.WorkspaceDir, "owned.txt")); string(b) != "hello-ws" {
		t.Errorf("workspace 文件内容 = %q", b)
	}

	// 可写 upper：写新文件落到 upper，rootfs lower 不出现
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/root-write.txt", "upper-data")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("写根目录失败: res=%+v err=%v", res, err)
	}
	up := statFileT(t, filepath.Join(paths.UpperDir, "root-write.txt"))
	if up.Uid != 100001 || up.Gid != 100001 {
		t.Errorf("upper 文件宿主属主 = %d:%d，期望 100001:100001", up.Uid, up.Gid)
	}
	if _, err := os.Stat(filepath.Join(paths.RootfsDir, "root-write.txt")); !os.IsNotExist(err) {
		t.Errorf("rootfs lower 不应出现新写入文件: %v", err)
	}

	// 根目录 / 是 overlay 根（属主 host_uid，沙箱内可见为 root）：可创建新文件/目录，落在 upper；后续执行可改写。
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/root-write.txt", "upper-data-2")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("改写在 upper 中已存在文件失败: res=%+v err=%v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(paths.UpperDir, "root-write.txt")); string(b) != "upper-data-2" {
		t.Errorf("upper 文件未更新: %q", b)
	}
	// lower 中已有文件为宿主 root 属主：按 userns 0→host_uid 映射，沙箱 root 不是其属主且无 capability，
	// 无法就地 copy-up 改写（只读 lower）。这是 20.2.2 共享 rootfs + 非特权 uid 映射的固有限制，见报告。
	res, err = f.runHelper(t, s, 10*time.Second, "trywrite", "/lower.txt", "changed-in-upper")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "write-denied") {
		t.Errorf("lower 中宿主 root 属主文件应不可就地改写（只读 lower）: res=%+v err=%v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(paths.RootfsDir, "lower.txt")); string(b) != "lower-v1" {
		t.Errorf("lower 只读文件被修改: %q", b)
	}
	if _, err := os.Stat(filepath.Join(paths.UpperDir, "lower.txt")); !os.IsNotExist(err) {
		t.Errorf("lower 文件不应被 copy-up 到 upper: %v", err)
	}
	res, err = f.runHelper(t, s, 10*time.Second, "read", "/lower.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: lower-v1") {
		t.Errorf("lower 文件应保持原内容: res=%+v err=%v", res, err)
	}
	// 新 netns 的 lo 已拉起（出网后续经 veth+代理接入）
	res, err = f.runHelper(t, s, 10*time.Second, "lo")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("lo 探测失败: res=%+v err=%v", res, err)
	}
	if !strings.Contains(string(res.StdoutHead), "iface=lo flags=up") {
		t.Errorf("lo 应为 up 状态: %q", res.StdoutHead)
	}
	// 原有目录（lower 中宿主 root 属主）在 upper 预建 host_uid 属主骨架后可写：/etc、/root 下可创建新文件（沙箱内即 root 可写）
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/etc/generated.conf", "gen")
	if err != nil || res.ExitCode != 0 {
		t.Errorf("应在 /etc 下创建新文件（upper 目录骨架）: res=%+v err=%v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(paths.UpperDir, "etc", "generated.conf")); string(b) != "gen" {
		t.Errorf("/etc/generated.conf 未落到 upper: %q", b)
	}
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/root/.cache-test", "cache")
	if err != nil || res.ExitCode != 0 {
		t.Errorf("HOME=/root 应可写: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, s, 10*time.Second, "read", "/root-write.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: upper-data-2") {
		t.Errorf("同运行时后续执行应看到 upper 新版本: res=%+v err=%v", res, err)
	}
	// exec 后只应保留 0/1/2（读取 /proc/self/fd 本身会临时占用一个 fd，允许 ≤3）
	res, err = f.runHelper(t, s, 10*time.Second, "fds")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("fds 失败: res=%+v err=%v", res, err)
	}
	fdsOut := strings.TrimSpace(string(res.StdoutHead))
	if !strings.HasPrefix(fdsOut, "fds=") {
		t.Fatalf("fds 输出异常: %q", fdsOut)
	}
	for _, fd := range strings.Split(strings.TrimPrefix(fdsOut, "fds="), ",") {
		if fd == "" {
			continue
		}
		n, perr := strconv.Atoi(fd)
		if perr != nil || n > 3 {
			t.Errorf("exec 后存在多余 fd: %q（应仅 0/1/2，及读取目录自身的临时 fd）", fdsOut)
		}
	}
}

func TestIntegrationTimeoutKillsProcessGroup(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-timeout", 100001)
	tok := f.nextToken()
	start := time.Now()
	req := ExecRequest{Session: s, Command: []string{"/bin/helper", "tree", "3", "60000", tok}, Timeout: 300 * time.Millisecond}
	res, err := f.m.Exec(context.Background(), req)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("应返回 ErrTimeout，实际 %v（res=%+v）", err, res)
	}
	if res == nil {
		t.Fatal("超时应返回部分结果")
	}
	if !res.TimedOut || res.Canceled {
		t.Errorf("超时标记异常: timedOut=%v canceled=%v", res.TimedOut, res.Canceled)
	}
	if res.ExitCode == 0 {
		t.Errorf("超时后 ExitCode 不应为 0: %+v", res)
	}
	if !strings.Contains(string(res.StdoutHead), "tree-start") {
		t.Errorf("超时前输出未采集到: %q", res.StdoutHead)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("超时清理耗时过长: %v", d)
	}
	// 进程组与 PID 1 均应被清理：扫描 /proc 不应再有 token 进程
	f.assertNoTokenProcs(t, tok)
}

func TestIntegrationCancelKillsProcessGroup(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-cancel", 100001)
	tok := f.nextToken()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()
	req := ExecRequest{Session: s, Command: []string{"/bin/helper", "tree", "3", "60000", tok}, Timeout: 30 * time.Second}
	start := time.Now()
	res, err := f.m.Exec(ctx, req)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("应返回 ErrCanceled，实际 %v（res=%+v）", err, res)
	}
	if res == nil {
		t.Fatal("取消应返回部分结果")
	}
	if !res.Canceled || res.TimedOut {
		t.Errorf("取消标记异常: timedOut=%v canceled=%v", res.TimedOut, res.Canceled)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("取消清理耗时过长: %v", d)
	}
	f.assertNoTokenProcs(t, tok)
}

func TestIntegrationOutputCapture(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-out", 100001)
	tok := f.nextToken()
	outDir := filepath.Join(f.base, "out")
	req := ExecRequest{Session: s, Command: []string{"/bin/helper", "emit2", tok}, Timeout: 15 * time.Second, OutputDir: outDir}
	res, err := f.m.Exec(context.Background(), req)
	if err != nil {
		t.Fatalf("Exec 失败: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d，stderr=%q", res.ExitCode, res.StderrHead)
	}
	outWant := patternOut(20000)
	errWant := patternErr(20000)
	if res.StdoutBytes != 20000 || res.StderrBytes != 20000 {
		t.Errorf("字节统计 = stdout %d / stderr %d，期望 20000/20000", res.StdoutBytes, res.StderrBytes)
	}
	if !bytes.Equal(res.StdoutHead, outWant[:OutputHeadBytes]) {
		t.Errorf("stdout head 不符（len=%d）", len(res.StdoutHead))
	}
	if !bytes.Equal(res.StdoutTail, outWant[len(outWant)-OutputTailBytes:]) {
		t.Errorf("stdout tail 不符（len=%d）", len(res.StdoutTail))
	}
	if !bytes.Equal(res.StderrHead, errWant[:OutputHeadBytes]) {
		t.Errorf("stderr head 不符（len=%d）", len(res.StderrHead))
	}
	if !bytes.Equal(res.StderrTail, errWant[len(errWant)-OutputTailBytes:]) {
		t.Errorf("stderr tail 不符（len=%d）", len(res.StderrTail))
	}
	if res.StdoutFile != filepath.Join(outDir, "stdout") || res.StderrFile != filepath.Join(outDir, "stderr") {
		t.Errorf("完整输出路径异常: %q / %q", res.StdoutFile, res.StderrFile)
	}
	for path, want := range map[string][]byte{res.StdoutFile: outWant, res.StderrFile: errWant} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("读取完整输出 %q 失败: %v", path, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("完整输出 %q 内容不符（got %d bytes want %d）", path, len(got), len(want))
		}
	}

	// 未指定 OutputDir：仅 head/tail 与计数，不落盘
	res2, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "emit2", tok}, Timeout: 15 * time.Second})
	if err != nil || res2.ExitCode != 0 {
		t.Fatalf("无 OutputDir 执行失败: res=%+v err=%v", res2, err)
	}
	if res2.StdoutFile != "" || res2.StderrFile != "" {
		t.Errorf("未指定 OutputDir 时不应返回完整输出路径: %q / %q", res2.StdoutFile, res2.StderrFile)
	}
	if res2.StdoutBytes != 20000 || !bytes.Equal(res2.StdoutHead, outWant[:OutputHeadBytes]) || !bytes.Equal(res2.StdoutTail, outWant[len(outWant)-OutputTailBytes:]) {
		t.Errorf("无 OutputDir 时 head/tail/计数异常")
	}
	if res2.StderrBytes != 20000 || !bytes.Equal(res2.StderrHead, errWant[:OutputHeadBytes]) {
		t.Errorf("无 OutputDir 时 stderr 异常")
	}
}

func TestIntegrationEnvWorkdirAndBareCommand(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-env", 100001)
	tok := f.nextToken()
	// 裸命令经沙箱内 PATH 解析；Env 覆盖默认 PATH；WorkDir 指定 /tmp
	res, err := f.m.Exec(context.Background(), ExecRequest{
		Session: s,
		Command: []string{"helper", "env", "FOO", tok},
		Env:     []string{"PATH=/bin", "FOO=bar baz"},
		WorkDir: "/tmp",
		Timeout: 15 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("裸命令执行失败: res=%+v err=%v", res, err)
	}
	if !strings.Contains(string(res.StdoutHead), "FOO=bar baz") {
		t.Errorf("环境变量未生效: %q", res.StdoutHead)
	}
	// cwd 为 /tmp
	res, err = f.m.Exec(context.Background(), ExecRequest{
		Session: s,
		Command: []string{"/bin/helper", "cwd", tok},
		WorkDir: "/tmp",
		Timeout: 15 * time.Second,
	})
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "cwd=/tmp") {
		t.Errorf("WorkDir 未生效: res=%+v err=%v", res, err)
	}
	// 默认环境变量：PATH / HOME / TMPDIR
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "env", "PATH", tok}, Timeout: 15 * time.Second})
	if err != nil || !strings.Contains(string(res.StdoutHead), "/usr/bin") {
		t.Errorf("默认 PATH 异常: res=%+v err=%v", res, err)
	}
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "env", "HOME", tok}, Timeout: 15 * time.Second})
	if err != nil || !strings.Contains(string(res.StdoutHead), "HOME=/mnt/workspace/.home") {
		t.Errorf("默认 HOME 异常: res=%+v err=%v", res, err)
	}
	// ADR-226：init 自动创建 HOME（工作区内）；写入 HOME 的内容在会话销毁（重置/过期）后的新会话仍在。
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "stat", "/mnt/workspace/.home", tok}, Timeout: 15 * time.Second})
	if err != nil || res.ExitCode != 0 || strings.Contains(string(res.StdoutHead), "stat-err") {
		t.Errorf("HOME 目录应由 init 自动创建: res=%+v err=%v", res, err)
	}
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "write", "/mnt/workspace/.home/.npm-global/bin/tool", "v1", tok}, Timeout: 15 * time.Second})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("写入 HOME 失败: res=%+v err=%v", res, err)
	}
	if err := f.m.DestroySession(context.Background(), s.UserID, s.RuntimeID); err != nil {
		t.Fatalf("销毁会话失败: %v", err)
	}
	s2 := f.session("rt-env-2", 100002)
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s2, Command: []string{"/bin/helper", "read", "/mnt/workspace/.home/.npm-global/bin/tool", f.nextToken()}, Timeout: 15 * time.Second})
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: v1") {
		t.Errorf("HOME 下的安装应跨会话保留: res=%+v err=%v", res, err)
	}
	// 默认工作目录 /mnt/workspace
	res, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "cwd", tok}, Timeout: 15 * time.Second})
	if err != nil || !strings.Contains(string(res.StdoutHead), "cwd=/mnt/workspace") {
		t.Errorf("默认工作目录异常: res=%+v err=%v", res, err)
	}
}

func TestIntegrationSessionIsolationAndWorkspacePersistence(t *testing.T) {
	f := newFixture(t)
	a := f.session("rt-a", 100001)
	b := f.session("rt-b", 100002)
	c := f.session("rt-c", 100003)

	pa, err := f.m.Layout().SessionPaths(a)
	if err != nil {
		t.Fatal(err)
	}
	// A 写 workspace 与会话级文件（upper）
	res, err := f.runHelper(t, a, 10*time.Second, "write", "/mnt/workspace/shared.txt", "from-a")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("A 写 workspace 失败: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, a, 10*time.Second, "write", "/session-only.txt", "1")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("A 写会话级文件失败: res=%+v err=%v", res, err)
	}
	st := statFileT(t, filepath.Join(pa.WorkspaceDir, "shared.txt"))
	if st.Uid != 100001 {
		t.Errorf("A workspace 文件属主 = %d，期望 100001", st.Uid)
	}
	st = statFileT(t, filepath.Join(pa.UpperDir, "session-only.txt"))
	if st.Uid != 100001 {
		t.Errorf("A upper 文件属主 = %d，期望 100001", st.Uid)
	}

	// B 是同一用户的另一个会话（不同 host_uid）：看不到 A 的 upper，但能读用户级 workspace（已改属主到 100002）
	res, err = f.runHelper(t, b, 10*time.Second, "tryread", "/session-only.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-denied") {
		t.Errorf("B 不应看到 A 的会话级文件: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, b, 10*time.Second, "read", "/mnt/workspace/shared.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: from-a") {
		t.Errorf("B 应能读用户级 workspace: res=%+v err=%v", res, err)
	}
	pb, _ := f.m.Layout().SessionPaths(b)
	st = statFileT(t, filepath.Join(pb.WorkspaceDir, "shared.txt"))
	if st.Uid != 100002 {
		t.Errorf("Prepare 应把 workspace 改属主到 B 的 host_uid 100002，实际 %d", st.Uid)
	}

	// B 写自己的会话级文件；A 不应看到；A 自己的会话级文件仍保留
	res, err = f.runHelper(t, b, 10*time.Second, "write", "/session-only.txt", "2")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("B 写会话级文件失败: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, a, 10*time.Second, "read", "/session-only.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: 1") {
		t.Errorf("A 应仍看到自己的会话级文件 1: res=%+v err=%v", res, err)
	}

	// 销毁 B：upper 删除，workspace 保留；新会话 C 仍能读 workspace 且看不到 A 的会话级文件
	if err := f.m.DestroySession(context.Background(), b.UserID, b.RuntimeID); err != nil {
		t.Fatalf("DestroySession(B) 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pb.SessionDir, "upper", "session-only.txt")); !os.IsNotExist(err) {
		t.Errorf("销毁后 B 的 upper 应被删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pa.WorkspaceDir, "shared.txt")); err != nil {
		t.Errorf("销毁 B 不应影响 workspace: %v", err)
	}
	res, err = f.runHelper(t, c, 10*time.Second, "read", "/mnt/workspace/shared.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: from-a") {
		t.Errorf("C 应能读用户级 workspace: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, c, 10*time.Second, "tryread", "/session-only.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-denied") {
		t.Errorf("C 不应看到 A 的会话级文件: res=%+v err=%v", res, err)
	}
}

func TestIntegrationHardeningNegatives(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-hard", 100001)
	tok := f.nextToken()

	// 1) 身份、能力与伪文件系统
	res, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "probe", tok}, Timeout: 15 * time.Second})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("probe 失败: res=%+v err=%v", res, err)
	}
	out := string(res.StdoutHead)
	for _, want := range []string{
		"uid=0 euid=0 gid=0 egid=0 groups=[]",
		"status.CapEff:\t0000000000000000",
		"status.CapPrm:\t0000000000000000",
		"status.CapInh:\t0000000000000000",
		"status.NoNewPrivs:\t1",
		"hostname=zeokeel-sandbox",
		"proc1root=/",
		"procselfroot=/",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("隔离探针缺少 %q：\n%s", want, out)
		}
	}

	// 2) 只读/不可写路径：/proc/sys、/sys、/sys/fs/cgroup 均不可写
	for _, p := range []string{"/proc/sys/kernel/hostname", "/sys/kernel/uevent_seqnum", "/sys/fs/cgroup/x"} {
		res, err = f.runHelper(t, s, 10*time.Second, "trywrite", p, "x")
		if err != nil || res.ExitCode != 0 {
			t.Errorf("trywrite %s 执行失败: res=%+v err=%v", p, res, err)
			continue
		}
		if !strings.Contains(string(res.StdoutHead), "write-denied") {
			t.Errorf("%s 应不可写，实际输出: %q", p, res.StdoutHead)
		}
	}
	// 根文件系统来自 lower/upper，而非宿主 /：/etc/hostname 是 lower 的 lower-host
	res, err = f.runHelper(t, s, 10*time.Second, "read", "/etc/hostname")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: lower-host") {
		t.Errorf("/etc/hostname 应来自沙箱 rootfs: res=%+v err=%v", res, err)
	}
	// /proc/1/root 指向沙箱根（而非宿主）：读 /proc/1/root/etc/hostname 仍是 lower-host
	res, err = f.runHelper(t, s, 10*time.Second, "read", "/proc/1/root/etc/hostname")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: lower-host") {
		t.Errorf("/proc/1/root 应指向沙箱根: res=%+v err=%v", res, err)
	}
	// 沙箱内写 /var/lib/zeokeel/... 只会落到 overlay upper，不会写到宿主同名路径（宿主 /var/lib/zeokeel 不应出现）
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/var/lib/zeokeel/users/sentinel", "sandbox-only")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("沙箱内写 /var/lib/zeokeel 路径失败: res=%+v err=%v", res, err)
	}
	if _, herr := os.Stat("/var/lib/zeokeel/users/sentinel"); !os.IsNotExist(herr) {
		t.Errorf("沙箱写入不应出现在宿主 /var/lib/zeokeel: %v", herr)
	}
	// /proc/1/root 看到的是沙箱根：同一路径读到沙箱内的值（不是宿主文件）
	res, err = f.runHelper(t, s, 10*time.Second, "read", "/proc/1/root/var/lib/zeokeel/users/sentinel")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: sandbox-only") {
		t.Errorf("/proc/1/root 应指向沙箱根: res=%+v err=%v", res, err)
	}

	// 3) 逃逸负向：清空 capability 后无法二次 mount/overlay（无 CAP_SYS_ADMIN）
	res, err = f.runHelper(t, s, 10*time.Second, "trymount")
	if err != nil || res.ExitCode != 0 {
		t.Errorf("trymount 执行失败: res=%+v err=%v", res, err)
	}
	if !strings.Contains(string(res.StdoutHead), "mount-denied") {
		t.Errorf("沙箱内不应允许二次 mount/overlay，实际输出: %q", res.StdoutHead)
	}
}

func TestIntegrationExitCodesAndExecErrors(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-exit", 100001)
	tok := f.nextToken()
	res, err := f.runHelper(t, s, 10*time.Second, "exit", "7")
	if err != nil {
		t.Fatalf("非零退出不应作为执行错误返回: %v", err)
	}
	if res.ExitCode != 7 {
		t.Errorf("ExitCode = %d，期望 7", res.ExitCode)
	}
	if res.TimedOut || res.Canceled {
		t.Errorf("非零退出不应标记超时/取消: %+v", res)
	}

	// 命令不存在：init 报告 exec 失败，父进程返回错误
	_, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/does-not-exist", tok}, Timeout: 10 * time.Second})
	if err == nil {
		t.Fatal("不存在的命令应返回错误")
	}
	if errors.Is(err, ErrTimeout) || errors.Is(err, ErrCanceled) {
		t.Errorf("exec 失败不应被归类为超时/取消: %v", err)
	}
	// 裸命令不存在
	_, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"definitely-not-a-command", tok}, Timeout: 10 * time.Second})
	if err == nil {
		t.Fatal("不存在的裸命令应返回错误")
	}
	// 工作目录不存在
	_, err = f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "cwd", tok}, WorkDir: "/no/such/dir", Timeout: 10 * time.Second})
	if err == nil {
		t.Fatal("不存在的工作目录应返回错误")
	}
	// 校验失败（空命令）不应启动任何进程
	_, err = f.m.Exec(context.Background(), ExecRequest{Session: s})
	if err == nil {
		t.Fatal("空命令应返回错误")
	}
}

func TestIntegrationDestroySessionAfterExec(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-destroy", 100001)
	res, err := f.runHelper(t, s, 10*time.Second, "write", "/mnt/workspace/keep.txt", "keep")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("写 workspace 失败: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, s, 10*time.Second, "write", "/upper-only.txt", "u")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("写 upper 失败: res=%+v err=%v", res, err)
	}
	paths, _ := f.m.Layout().SessionPaths(s)
	if err := f.m.DestroySession(context.Background(), s.UserID, s.RuntimeID); err != nil {
		t.Fatalf("DestroySession 失败: %v", err)
	}
	if _, err := os.Stat(paths.SessionDir); !os.IsNotExist(err) {
		t.Errorf("会话目录应删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.WorkspaceDir, "keep.txt")); err != nil {
		t.Errorf("workspace 应保留: %v", err)
	}
	// 同用户、新会话：看不到被销毁会话的 upper，但 workspace 仍在
	s2 := f.session("rt-destroy-2", 100002)
	res, err = f.runHelper(t, s2, 10*time.Second, "tryread", "/upper-only.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-denied") {
		t.Errorf("新会话不应看到已销毁会话的 upper: res=%+v err=%v", res, err)
	}
	res, err = f.runHelper(t, s2, 10*time.Second, "read", "/mnt/workspace/keep.txt")
	if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "read-ok: keep") {
		t.Errorf("新会话应能读 workspace: res=%+v err=%v", res, err)
	}
}

func TestIntegrationProbe(t *testing.T) {
	f := newFixture(t)
	rep := f.m.Probe(context.Background())
	names := map[string]Check{}
	for _, c := range rep.Checks {
		names[c.Name] = c
	}
	for _, want := range []string{"linux", "root", "userns", "rootfs", "users", "staging-mounts"} {
		if _, ok := names[want]; !ok {
			t.Errorf("Probe 缺少检查项 %q: %+v", want, rep.Checks)
		}
	}
	if !rep.Supported {
		t.Errorf("当前测试环境应探测为支持沙箱（除非 init 报告不支持）: %+v", rep.Checks)
	}
}

// assertNoTokenProcs 轮询 /proc 直到不存在包含 token 的进程。
func (f *fixture) assertNoTokenProcs(t *testing.T, token string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		pids := findProcsWithToken(token)
		if len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("存在残留进程（token=%s）: %v", token, pids)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func findProcsWithToken(token string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var pids []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		if bytes.Contains(b, []byte(token)) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func readMountInfo(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatalf("读取 mountinfo 失败: %v", err)
	}
	return strings.Split(string(b), "\n")
}

func statFileT(t *testing.T, path string) *syscall.Stat_t {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s 失败: %v", path, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("无法取得 %s 的 stat", path)
	}
	return st
}

func copyFile(t *testing.T, src, dst string, mode os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", src, err)
	}
	if err := os.WriteFile(dst, b, mode); err != nil {
		t.Fatalf("写入 %s 失败: %v", dst, err)
	}
}

func writeFileT(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("写入 %s 失败: %v", path, err)
	}
}

func patternOut(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('A' + i%26)
	}
	return b
}

func patternErr(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return b
}
