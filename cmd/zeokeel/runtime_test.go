package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/sandbox"
	"github.com/zeokeel/zeokeel/internal/store"
)

func TestRuntimeSettingsFromConfig(t *testing.T) {
	cfg := config.Defaults()
	inst := uuid.Must(uuid.NewV7())
	st, err := runtimeSettingsFromConfig(&cfg, inst)
	require.NoError(t, err)
	assert.False(t, st.Enabled, "runtime.enabled 默认 false")
	assert.Equal(t, uint32(100000), st.UIDBounds.Min)
	assert.Equal(t, uint32(2147483647), st.UIDBounds.Max)
	assert.Equal(t, "/var/lib/zeokeel/rootfs", st.RootfsDir)
	assert.Equal(t, "/var/lib/zeokeel/users", st.UsersDir)
	assert.Equal(t, "/sys/fs/cgroup/zeokeel", st.CgroupRoot)
	assert.Equal(t, "proxy", st.EgressMode)
	assert.Equal(t, 60*time.Second, st.EgressFlushInterval)
	assert.Equal(t, 180, st.EgressRetentionDays)
	assert.Equal(t, inst, st.OwnerInstance)
	assert.Equal(t, platform.RuntimeSessionTTL, st.SessionTTL)
	assert.Equal(t, 30*time.Minute, st.IdleTimeout, "runtime.idle_timeout 默认 30 分钟（ADR-316）")
	assert.Equal(t, 7*24*time.Hour, st.ScratchRetention, "助理草稿区默认保留 7 天（ADR-359）")
	assert.Equal(t, 30*24*time.Hour, st.RunRetention, "助理归档区默认保留 30 天（ADR-360）")
	// 默认 rootfs_dir 下是否已导入镜像取决于宿主（本机可能已 import 真实 rootfs），只断言其为自动识别结果。
	assert.Equal(t, autoDetectRuntimeBaseImage("/var/lib/zeokeel/rootfs"), st.BaseImage)
	assert.Equal(t, "", st.EgressProxyURL, "默认不注入 HTTP(S)_PROXY")
	assert.Equal(t, "", st.EgressNoProxy)
	assert.Equal(t, "auto", st.EgressNetworkMode, "默认 runtime.egress.network=auto（默认 Exec 尝试 veth/nft，失败回退环回+告警）")

	// 基础镜像自动发现：rootfs 下唯一一个 64 位 sha256 目录。
	dir := t.TempDir()
	sha := strings.Repeat("ab", 32)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, sha), 0o755))
	cfg.Runtime.RootfsDir = dir
	cfg.Runtime.Enabled = true
	cfg.Runtime.UIDRange = "200000-200099"
	cfg.Runtime.Egress.FlushInterval = 30 * time.Second
	cfg.Runtime.Egress.RetentionDays = 7
	cfg.Runtime.Egress.ProxyURL = "http://10.200.0.1:3128"
	cfg.Runtime.Egress.NoProxy = "localhost,10.0.0.0/8"
	cfg.Runtime.Egress.Network = "off"
	cfg.Runtime.Egress.Subnet = "10.201.0.0/16"
	cfg.Runtime.Egress.PortRange = "31000-31999"
	st, err = runtimeSettingsFromConfig(&cfg, uuid.Nil)
	require.NoError(t, err)
	assert.True(t, st.Enabled)
	assert.Equal(t, "http://10.200.0.1:3128", st.EgressProxyURL, "runtime.egress.proxy_url 应映射到平台设置")
	assert.Equal(t, "localhost,10.0.0.0/8", st.EgressNoProxy, "runtime.egress.no_proxy 应映射到平台设置")
	assert.Equal(t, "off", st.EgressNetworkMode, "runtime.egress.network 应映射到平台设置")
	assert.Equal(t, "10.201.0.0/16", st.EgressSubnet, "runtime.egress.subnet 应映射到平台设置（ADR-249）")
	assert.Equal(t, "31000-31999", st.EgressPortRange, "runtime.egress.port_range 应映射到平台设置")
	assert.Equal(t, uint32(200000), st.UIDBounds.Min)
	assert.Equal(t, uint32(200099), st.UIDBounds.Max)
	assert.Equal(t, sha, st.BaseImage, "应自动发现唯一基础镜像")
	assert.Equal(t, 30*time.Second, st.EgressFlushInterval)
	assert.Equal(t, 7, st.EgressRetentionDays)

	// 显式 base_image 优先于自动发现；多个镜像且未显式指定时留空（由 doctor 报错/serve 自动禁用）。
	other := strings.Repeat("cd", 32)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, other), 0o755))
	st, err = runtimeSettingsFromConfig(&cfg, uuid.Nil)
	require.NoError(t, err)
	assert.Equal(t, "", st.BaseImage, "多个基础镜像且未配置 runtime.base_image 时应留空")
	cfg.Runtime.BaseImage = other
	st, err = runtimeSettingsFromConfig(&cfg, uuid.Nil)
	require.NoError(t, err)
	assert.Equal(t, other, st.BaseImage, "显式 base_image 应优先")

	// 非法 uid 区间报错（配置层校验兜底；直接调用也要失败）。
	cfg.Runtime.UIDRange = "not-a-range"
	_, err = runtimeSettingsFromConfig(&cfg, uuid.Nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "uid_range")
}

func TestRuntimeDevMode(t *testing.T) {
	assert.True(t, runtimeDevMode([]string{"ZEOKEEL_DEV=1"}))
	assert.True(t, runtimeDevMode([]string{"PATH=/usr/bin", "ZEOKEEL_DEV=1"}))
	for _, env := range [][]string{nil, {}, {"ZEOKEEL_DEV=0"}, {"ZEOKEEL_DEV=true"}, {"ZEOKEEL_DEV="}, {"XZEOKEEL_DEV=1"}} {
		assert.False(t, runtimeDevMode(env), "只有显式 ZEOKEEL_DEV=1 才允许开发降级: %v", env)
	}
}

func TestRunRuntimeDoctor(t *testing.T) {
	cfg := config.Defaults()
	okProbe := func(ctx context.Context, cfg *config.Config) []runtimeDoctorCheck {
		return []runtimeDoctorCheck{
			{Name: "linux", State: "ok", Detail: "Linux 宿主"},
			{Name: "cgroup", State: "ok", Detail: "cgroup v2 可委派"},
			{Name: "egress-network", State: "warn", Detail: "veth/nftables 未接线"},
		}
	}
	var out bytes.Buffer
	require.NoError(t, runRuntimeDoctor(context.Background(), &out, &cfg, okProbe))
	text := out.String()
	assert.Contains(t, text, "runtime.enabled=false")
	assert.Contains(t, text, "[OK]")
	assert.Contains(t, text, "[WARN]")
	assert.Contains(t, text, "egress-network")
	assert.Contains(t, text, "必需检查全部通过，1 项告警")
	// 仅 warn 不影响退出码；有 error 时必须失败并输出 [ERROR] 与失败计数。
	cfg.Runtime.Enabled = true
	out.Reset()
	errProbe := func(ctx context.Context, cfg *config.Config) []runtimeDoctorCheck {
		return []runtimeDoctorCheck{
			{Name: "linux", State: "ok", Detail: "Linux 宿主"},
			{Name: "cgroup", State: "error", Detail: "cgroup v2 不可写"},
			{Name: "base-image", State: "error", Detail: "未找到基础镜像"},
		}
	}
	err := runRuntimeDoctor(context.Background(), &out, &cfg, errProbe)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 项必需检查失败")
	text = out.String()
	assert.Contains(t, text, "runtime.enabled=true")
	assert.Contains(t, text, "[ERROR]")
	assert.Contains(t, text, "cgroup")
	assert.Contains(t, text, "base-image")
}

func TestProbeRuntimeEnvironmentChecks(t *testing.T) {
	base := t.TempDir()
	sha := strings.Repeat("ef", 32)
	rootfs := filepath.Join(base, "rootfs")
	require.NoError(t, os.MkdirAll(filepath.Join(rootfs, sha), 0o755))
	users := filepath.Join(base, "users")
	cgroup := filepath.Join(base, "cgroup")
	cfg := config.Defaults()
	cfg.Runtime.Enabled = true
	cfg.Runtime.RootfsDir = rootfs
	cfg.Runtime.UsersDir = users
	cfg.Runtime.CgroupRoot = cgroup
	cfg.Runtime.UIDRange = "100000-100010"

	checks := probeRuntimeEnvironment(context.Background(), &cfg)
	byName := map[string]runtimeDoctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	for _, name := range []string{"runtime", "linux", "root", "userns", "cgroup", "rootfs", "users", "staging-mounts", "base-image", "subuid", "capabilities", "egress", "egress-network"} {
		_, ok := byName[name]
		assert.True(t, ok, "自检应包含 %s 检查；实际 %v", name, namesOf(checks))
	}
	assert.Equal(t, "ok", byName["base-image"].State, "rootfs 下存在唯一 sha256 目录 → base-image 通过")
	assert.Equal(t, "ok", byName["egress"].State, "出网配置与环回监听应可用")
	// task-20：egress-network 从"未接线告警"升级为实际校验（root/CAP_NET_ADMIN/ip/nft）。
	// 本机具备前置 → ok（强制重定向可用）；不具备 → error（运行期回退环回模式+告警，不能声称强制出网）。
	if ok, _, _ := sandbox.NetworkProbe(context.Background()); ok {
		assert.Equal(t, "ok", byName["egress-network"].State, "宿主具备网络接入前置时 egress-network 应通过")
		assert.Contains(t, byName["egress-network"].Detail, "veth/nft")
		assert.Contains(t, byName["egress-network"].Detail, "回退环回模式")
		assert.Contains(t, byName["egress-network"].Detail, "仅当配置与实际接入均成功时强制经代理")
	} else {
		assert.Equal(t, "error", byName["egress-network"].State, "宿主缺少网络接入前置时 egress-network 应报错（运行期将回退环回模式）")
		assert.Contains(t, byName["egress-network"].Detail, "不能声称")
	}
	assert.Contains(t, byName["base-image"].Detail, sha)

	// ZEOKEEL_DEV=1 时 cgroup 降级为告警并带 dev-mode 告警（仅限开发/测试）。
	t.Setenv("ZEOKEEL_DEV", "1")
	checks = probeRuntimeEnvironment(context.Background(), &cfg)
	byName = map[string]runtimeDoctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	assert.Equal(t, "warn", byName["dev-mode"].State)
	assert.Contains(t, byName["dev-mode"].Detail, "不得用于生产")
	assert.Equal(t, "warn", byName["cgroup"].State, "ZEOKEEL_DEV=1 时 cgroup 必须降级为告警（不得静默）")
	assert.Contains(t, byName["cgroup"].Detail, "ZEOKEEL_DEV=1")
}

func namesOf(cs []runtimeDoctorCheck) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestSubIDCoverageParsing(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "subuid")
	require.NoError(t, os.WriteFile(full, []byte("# comment\nroot:0:1\nzeokeel:100000:65536\n"), 0o644))
	ok, err := fileCoversRange(full, 100000, 165535)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = fileCoversRange(full, 100000, 165536)
	require.NoError(t, err)
	assert.False(t, ok, "超出 count 范围不应通过")
	short := filepath.Join(dir, "short")
	require.NoError(t, os.WriteFile(short, []byte("zeokeel:100000:100\n"), 0o644))
	ok, err = fileCoversRange(short, 100000, 100050)
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = fileCoversRange(filepath.Join(dir, "missing"), 100000, 100050)
	require.Error(t, err)
}

func TestCheckRuntimeCapabilities(t *testing.T) {
	missing, detail := checkRuntimeCapabilities()
	assert.NotEmpty(t, detail)
	// 本测试环境以 root 运行（集成测试需要 userns），应具备 CAP_SYS_ADMIN；若在受限环境运行则跳过该断言。
	if os.Geteuid() == 0 {
		assert.NotContains(t, missing, "CAP_SYS_ADMIN", "root 集成测试环境应具备 CAP_SYS_ADMIN: %v", detail)
	}
}

type fakeRuntimeGC struct {
	res  *platform.RuntimeGCResult
	err  error
	last bool // 最近一次 dryRun 参数
}

func (f *fakeRuntimeGC) RuntimeGC(ctx context.Context, dryRun bool) (*platform.RuntimeGCResult, error) {
	f.last = dryRun
	return f.res, f.err
}

func TestRunRuntimeGC(t *testing.T) {
	res := &platform.RuntimeGCResult{Deleted: 2, FreedBytes: 12345, Paths: []string{"/users/u/sessions/r", "/users/u/workspace"}, EgressDeleted: 5}
	var out bytes.Buffer
	svc := &fakeRuntimeGC{res: res}
	require.NoError(t, runRuntimeGC(context.Background(), &out, svc, true))
	assert.True(t, svc.last)
	text := out.String()
	assert.Contains(t, text, "dry-run（只统计，不删除）")
	assert.Contains(t, text, "将删除 /users/u/sessions/r")
	assert.Contains(t, text, "将删除 /users/u/workspace")
	assert.Contains(t, text, "deleted=2，freedBytes=12345")
	assert.Contains(t, text, "过期出网记录（sandbox_egress）将删除 5 行")

	out.Reset()
	require.NoError(t, runRuntimeGC(context.Background(), &out, svc, false))
	assert.False(t, svc.last)
	text = out.String()
	assert.Contains(t, text, "实际回收")
	assert.Contains(t, text, "已删除 /users/u/sessions/r")
	assert.Contains(t, text, "已删除 5 行")

	// 错误透传。
	out.Reset()
	errSvc := &fakeRuntimeGC{err: errors.New("数据库不可用")}
	err := runRuntimeGC(context.Background(), &out, errSvc, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "数据库不可用")
	assert.Empty(t, out.String(), "错误时不应输出伪成功结果")
}

func TestRuntimeCommandTree(t *testing.T) {
	root := newRootCmd(&deps{})
	rt := findCmd(t, root, "runtime")
	assert.NotNil(t, rt)
	doctor := findCmd(t, root, "runtime doctor")
	assert.NotNil(t, doctor)
	gc := findCmd(t, root, "runtime gc")
	assert.NotNil(t, gc)
	flag := gc.Flags().Lookup("dry-run")
	require.NotNil(t, flag, "runtime gc 应有 --dry-run 参数")
	assert.Equal(t, "false", flag.DefValue)

	// 位置参数被拒绝（中文错误）。
	_, err := runCmd(t, cliDeps(), "runtime", "doctor", "extra")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不接受参数")
	_, err = runCmd(t, cliDeps(), "runtime", "gc", "extra")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不接受参数")
}

// TestRuntimeDoctorCommand 端到端运行 `zeokeel runtime doctor`（不依赖数据库）：环境前置不满足时输出可读检查结果并非零退出。
func TestRuntimeDoctorCommand(t *testing.T) {
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	users := filepath.Join(base, "users")
	require.NoError(t, os.MkdirAll(rootfs, 0o755))
	// 无基础镜像 + 本环境 cgroup 未委派：至少 base-image 与 cgroup 报错 → 非零退出；egress-network 告警必须在输出中。
	cfgPath := filepath.Join(base, "runtime.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(`server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  enabled: true
  rootfs_dir: `+rootfs+`
  users_dir: `+users+`
  cgroup_root: `+filepath.Join(base, "cgroup")+`
`), 0o600))
	out, err := runCmd(t, cliDeps(), "runtime", "doctor", "--config", cfgPath)
	require.Error(t, err, "必需检查失败时 doctor 必须非零退出；输出：\n%s", out)
	assert.Contains(t, out, "用户隔离运行时环境自检（runtime.enabled=true")
	assert.Contains(t, out, "[ERROR]")
	assert.Contains(t, out, "base-image")
	assert.Contains(t, out, "egress-network")
	assert.Contains(t, out, "veth")
	if ok, _, _ := sandbox.NetworkProbe(context.Background()); ok {
		assert.Contains(t, out, "强制出网网络接入可用", "具备前置时 doctor 应实际校验通过并说明默认接入")
	} else {
		assert.Contains(t, out, "不能声称", "缺少网络接入前置时应明确不能声称强制出网")
	}

	// 写入唯一基础镜像目录后 base-image 转 ok（其余环境前置仍可能失败；仅验证该检查项行为）。
	sha := strings.Repeat("77", 32)
	require.NoError(t, os.MkdirAll(filepath.Join(rootfs, sha), 0o755))
	out, _ = runCmd(t, cliDeps(), "runtime", "doctor", "--config", cfgPath)
	assert.Contains(t, out, "base-image")
	assert.Contains(t, out, "基础镜像 "+sha)

	// 配置非法（runtime.uid_range）→ 直接报错（启动/命令都不得静默）。
	badPath := filepath.Join(base, "bad.yaml")
	require.NoError(t, os.WriteFile(badPath, []byte(`server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  enabled: true
  uid_range: "10-5"
`), 0o600))
	_, err = runCmd(t, cliDeps(), "runtime", "doctor", "--config", badPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.uid_range")
}

// TestRuntimeGCEndToEnd 端到端验证 `zeokeel runtime gc`（真实 DB + 真实目录）：--dry-run 只统计不改动；
// 实际回收删除已停止运行时残留的会话 upper（保留 workspace）；再次运行幂等。
func TestRuntimeGCEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	d := sharedDeploy(t)
	ctx := context.Background()
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	users := filepath.Join(base, "users")
	require.NoError(t, os.MkdirAll(rootfs, 0o755))
	// 在测试部署配置基础上追加 runtime 段（GC 不依赖 runtime.enabled；以关闭状态清理遗留目录）。
	raw, err := os.ReadFile(d.configPath)
	require.NoError(t, err)
	cfgPath := filepath.Join(d.dir, "runtime-gc.yaml")
	require.NoError(t, os.WriteFile(cfgPath, append(raw, []byte("\nruntime:\n  enabled: false\n  rootfs_dir: "+rootfs+"\n  users_dir: "+users+"\n  cgroup_root: "+filepath.Join(base, "cgroup")+"\n")...), 0o600))
	cfg, err := config.Load(config.Options{File: cfgPath, Environ: []string{}})
	require.NoError(t, err)
	pools, err := openConfigPools(ctx, cfg, "runtime-gc-e2e")
	require.NoError(t, err)
	defer pools.Close()

	// 种子：现有用户 + 一个 stopped 运行时（upper 目录残留，workspace 较新应保留）。
	var userID uuid.UUID
	require.NoError(t, store.InTx(ctx, pools.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.users ORDER BY created_at LIMIT 1`).Scan(&userID)
	}))
	rtID := uuid.Must(uuid.NewV7())
	uidBase := 400000 + int(time.Now().UnixNano()%1000)
	upper := filepath.Join(users, userID.String(), "sessions", rtID.String(), "upper")
	ws := filepath.Join(users, userID.String(), "workspace")
	require.NoError(t, os.MkdirAll(filepath.Join(upper, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(upper, "etc", "leftover.conf"), []byte("hello-gc"), 0o644))
	require.NoError(t, os.MkdirAll(ws, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("user-data"), 0o644))
	require.NoError(t, store.InTx(ctx, pools.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_runtime
(id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image, cpu_millis, memory_mb, disk_mb, pids_limit, last_active_at, session_started_at, expires_at, created_at, updated_at)
VALUES ($1,$2,$3,'stopped',$4,$5,$6,$7,$7,$8,1000,1024,2048,256,now(),now(),now()+interval '8 hours',now(),now())`,
			rtID, userID, uuid.Must(uuid.NewV7()), rootfs, upper, ws, uidBase, strings.Repeat("aa", 32))
		return err
	}))
	t.Cleanup(func() {
		_ = store.InTx(context.Background(), pools.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM platform.user_runtime WHERE id = $1`, rtID)
			return err
		})
		_ = os.RemoveAll(filepath.Join(users, userID.String()))
	})

	// 1) --dry-run：只统计、不删除、不改 DB。
	out, err := runCmd(t, cliDeps(), "runtime", "gc", "--config", cfgPath, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "dry-run（只统计，不删除）")
	assert.Contains(t, out, "将删除 "+filepath.Join(users, userID.String(), "sessions", rtID.String()))
	assert.Contains(t, out, "deleted=1")
	assert.NotContains(t, out, "keep.txt", "workspace 未超保留期不得被回收")
	_, statErr := os.Stat(filepath.Join(upper, "etc", "leftover.conf"))
	require.NoError(t, statErr, "dry-run 不得删除文件")
	assert.Equal(t, 1, countRuntimeRow(t, ctx, pools, rtID), "dry-run 不得改 DB")

	// 2) 真实回收：删除会话 upper（保留 workspace）。
	out, err = runCmd(t, cliDeps(), "runtime", "gc", "--config", cfgPath)
	require.NoError(t, err, out)
	assert.Contains(t, out, "实际回收")
	assert.Contains(t, out, "已删除 "+filepath.Join(users, userID.String(), "sessions", rtID.String()))
	assert.Contains(t, out, "deleted=1")
	_, statErr = os.Stat(upper)
	assert.True(t, os.IsNotExist(statErr), "GC 应删除 stopped 运行时残留的会话 upper: %v", statErr)
	_, statErr = os.Stat(filepath.Join(ws, "keep.txt"))
	require.NoError(t, statErr, "GC 不得删除未超保留期的 workspace")
	assert.Equal(t, 1, countRuntimeRow(t, ctx, pools, rtID), "GC 清理目录不删除运行时行（state 保持 stopped）")

	// 3) 再次运行：幂等（无删除）。
	out, err = runCmd(t, cliDeps(), "runtime", "gc", "--config", cfgPath)
	require.NoError(t, err, out)
	assert.Contains(t, out, "deleted=0")
}

func countRuntimeRow(t *testing.T, ctx context.Context, pools *store.Pools, id uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, store.InTx(ctx, pools.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.user_runtime WHERE id = $1`, id).Scan(&n)
	}))
	return n
}

// TestSetupRuntimeExplicitDisableAndDevMode 验证 serve 接线 setupRuntime 的显式降级行为（20.2.5）：
//   - runtime.enabled=false：不注入引擎，runtime.* 返回 unavailable（未启用），不静默；
//   - runtime.enabled=true 且非开发模式、cgroup 不可用（本环境 /sys/fs/cgroup 只读未委派）：Probe 失败 →
//     引擎保持注册但 SetEnabled(false, 原因)，runtime.* 返回 unavailable 且带「已禁用」与失败项，启动日志记录自动禁用；
//   - 仅显式 ZEOKEEL_DEV=1 时允许 cgroup 降级：自检通过 → 引擎启用、runtime.* 可用，且启动日志明确告警
//     cgroup 未强制与 veth/nftables/HTTP_PROXY 未接线（不能声称强制出网）。
func TestSetupRuntimeExplicitDisableAndDevMode(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	d := sharedDeploy(t)
	ctx := context.Background()
	base := t.TempDir()
	require.NoError(t, os.Chmod(filepath.Dir(base), 0o755))
	require.NoError(t, os.Chmod(base, 0o755))
	sha := strings.Repeat("5a", 32)
	rootfs := filepath.Join(base, "rootfs")
	require.NoError(t, os.MkdirAll(filepath.Join(rootfs, sha), 0o755))
	users := filepath.Join(base, "users")
	cgroupRoot := filepath.Join(base, "cgroup")
	// 桥 socket 目录/代理地址环境变量（生产默认 /run/zeokeel；测试用临时目录避免污染宿主）。
	t.Setenv("ZEOKEEL_RUNTIME_BRIDGE_DIR", filepath.Join(base, "bridge"))
	t.Setenv("ZEOKEEL_RUNTIME_EGRESS_PROXY_URL", "http://10.200.0.1:3128")

	// 复用测试部署配置并追加 runtime 段（enabled 可按用例替换）。
	raw, err := os.ReadFile(d.configPath)
	require.NoError(t, err)
	writeCfg := func(name string, enabled bool) (*config.Config, string) {
		p := filepath.Join(d.dir, name)
		content := string(raw) + "\nruntime:\n  enabled: " + map[bool]string{true: "true", false: "false"}[enabled] +
			"\n  rootfs_dir: " + rootfs + "\n  users_dir: " + users + "\n  cgroup_root: " + cgroupRoot + "\n"
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		cfg, err := config.Load(config.Options{File: p, Environ: []string{}})
		require.NoError(t, err)
		return cfg, p
	}
	pools, err := openConfigPools(ctx, func() *config.Config { c, _ := writeCfg("rt-wiring.yaml", false); return c }(), "runtime-wiring")
	require.NoError(t, err)
	defer pools.Close()

	// 平台管理员 principal（sharedDeploy 已初始化 admin 角色绑定）。
	var adminID uuid.UUID
	require.NoError(t, store.InTx(ctx, pools.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT subject_id FROM platform.role_binding WHERE role = 'platform_admin' AND subject_type = 'user' LIMIT 1`).Scan(&adminID)
	}))
	adminP := &contract.Principal{UserID: adminID, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now()}
	newWiring := func(cfg *config.Config, logBuf *bytes.Buffer) (*wiring, *[]func(context.Context) error) {
		svc, err := platform.New(platform.Deps{DB: pools.Runtime, Logger: slog.New(slog.NewTextHandler(logBuf, nil))})
		require.NoError(t, err)
		spawned := &[]func(context.Context) error{}
		env := &serveEnv{cfg: cfg, log: slog.New(slog.NewTextHandler(logBuf, nil)), spawn: func(name string, fn func(ctx context.Context) error) {
			*spawned = append(*spawned, fn)
		}}
		return &wiring{env: env, instanceID: uuid.Must(uuid.NewV7()), platform: svc}, spawned
	}
	invokeList := func(svc *platform.Service) error {
		sp, ok := svc.Spec("platform.runtime.list")
		require.True(t, ok, "platform.runtime.list 应已接入 specs.go")
		_, err := sp.Handler(ctx, &contract.Call{CapabilityID: sp.ID, Principal: adminP, Args: json.RawMessage(`{}`)})
		return err
	}

	// 用例 1：runtime.enabled=false → unavailable「未启用」，不注入引擎、不启动后台任务。
	t.Setenv("ZEOKEEL_DEV", "")
	cfgOff, _ := writeCfg("rt-off.yaml", false)
	var logOff bytes.Buffer
	wOff, spawnedOff := newWiring(cfgOff, &logOff)
	offCtx, offCancel := context.WithCancel(ctx)
	require.NoError(t, wOff.setupRuntime(offCtx, wOff.env))
	offCancel()
	for _, fn := range *spawnedOff {
		require.NoError(t, fn(offCtx))
	}
	err = invokeList(wOff.platform)
	ce := runtimeAsErr(t, err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "未启用")
	assert.Empty(t, *spawnedOff, "未启用时不应启动运行时后台任务")
	assert.Contains(t, logOff.String(), "runtime.enabled=false")

	// 用例 2：enabled=true、非 ZEOKEEL_DEV、cgroup 不可用（本环境未委派）→ 自动禁用并带具体原因；
	// 若当前环境本身支持 cgroup 委派（CI 特权环境）则跳过该断言（由用例 3 的 DEV 路径与 doctor 覆盖）。
	cfgOn, _ := writeCfg("rt-on.yaml", true)
	var logOn bytes.Buffer
	wOn, spawnedOn := newWiring(cfgOn, &logOn)
	onCtx, onCancel := context.WithCancel(ctx)
	require.NoError(t, wOn.setupRuntime(onCtx, wOn.env))
	onCancel()
	for _, fn := range *spawnedOn {
		require.NoError(t, fn(onCtx))
	}
	err = invokeList(wOn.platform)
	if err != nil {
		ce = runtimeAsErr(t, err)
		assert.Equal(t, contract.CodeUnavailable, ce.Code)
		assert.Contains(t, ce.Message, "已禁用")
		assert.Contains(t, ce.Message, "cgroup", "自动禁用原因应指向 cgroup 检查失败（本环境 /sys/fs/cgroup 只读）")
		assert.NotEmpty(t, ce.Hint)
		assert.Contains(t, logOn.String(), "自动禁用", "启动日志必须显式记录自动禁用")
		assert.Empty(t, *spawnedOn)
	} else {
		t.Log("当前环境 cgroup 可委派：跳过严格模式下自动禁用断言")
	}

	// 用例 3：显式 ZEOKEEL_DEV=1 才允许 cgroup 降级：自检通过 → 启用 + 启动日志明确告警。
	t.Setenv("ZEOKEEL_DEV", "1")
	cfgDev, _ := writeCfg("rt-dev.yaml", true)
	var logDev bytes.Buffer
	wDev, spawnedDev := newWiring(cfgDev, &logDev)
	devCtx, devCancel := context.WithCancel(ctx)
	// 启动时孤儿网络清理（task-20 安全复核）：具备前置时先造默认前缀的崩溃残留 veth/nft（zeokeel-h00fe/zeokeel_00fe），
	// setupRuntime 应清理并记录日志；无前置（无 CAP_NET_ADMIN/ip/nft）则跳过该断言。
	orphanVeth, orphanPeer, orphanTable := "zeokeel-h00fe", "zeokeel-g00fe", "zeokeel_00fe"
	orphanReady := false
	if ok, _, _ := sandbox.NetworkProbe(context.Background()); ok {
		_ = exec.Command("ip", "link", "del", orphanVeth).Run()
		_ = exec.Command("nft", "delete", "table", "inet", orphanTable).Run()
		if err := exec.Command("ip", "link", "add", orphanVeth, "type", "veth", "peer", "name", orphanPeer).Run(); err == nil {
			if err2 := exec.Command("nft", "add", "table", "inet", orphanTable).Run(); err2 == nil {
				orphanReady = true
			}
		}
		t.Cleanup(func() {
			_ = exec.Command("ip", "link", "del", orphanVeth).Run()
			_ = exec.Command("nft", "delete", "table", "inet", orphanTable).Run()
		})
	}
	require.NoError(t, wDev.setupRuntime(devCtx, wDev.env))
	if orphanReady {
		// 启动清理为 best-effort：本机前置齐全应成功；若因并发/权限异常未清理，明确失败以暴露问题。
		assert.Contains(t, logDev.String(), "启动时已清理孤儿网络对象", "启动时应清理默认前缀孤儿 veth/nft 并记录日志")
		if out, _ := exec.Command("ip", "-o", "link", "show", "type", "veth").Output(); strings.Contains(string(out), orphanVeth) {
			t.Errorf("启动清理后仍残留孤儿 veth %s:\n%s", orphanVeth, out)
		}
		if out, _ := exec.Command("nft", "list", "tables").Output(); strings.Contains(string(out), "table inet "+orphanTable) {
			t.Errorf("启动清理后仍残留孤儿 nft 表 %s:\n%s", orphanTable, out)
		}
	}
	err = invokeList(wDev.platform)
	if err != nil {
		ce = runtimeAsErr(t, err)
		if ce.Code == contract.CodeUnavailable && strings.Contains(ce.Message, "已禁用") {
			// 非 cgroup 的环境前置不满足（如嵌套容器不允许 staging 挂载）：跳过启用路径断言，但日志仍应体现显式禁用。
			t.Skipf("当前环境其它前置不满足，无法验证 ZEOKEEL_DEV=1 启用路径：%v", ce.Message)
		}
		t.Fatalf("ZEOKEEL_DEV=1 且自检通过时 runtime.list 应可用: %v", err)
	}
	assert.NotEmpty(t, *spawnedDev, "启用后应注册 runtime-close 后台收尾任务")
	logText := logDev.String()
	assert.Contains(t, logText, "ZEOKEEL_DEV=1", "启动日志必须明确告警 ZEOKEEL_DEV=1 降级")
	assert.Contains(t, logText, "不得用于生产")
	// task-20：网络接入可用 → 明确"默认接入+失败回退告警+未验证不声称"；不可用 → 回退环回模式并"不能声称强制代理"。
	if ok, _, _ := sandbox.NetworkProbe(context.Background()); ok {
		assert.Contains(t, logText, "强制出网网络接入已启用", "具备前置时启动日志应说明默认接入 veth/nft 强制重定向")
		assert.Contains(t, logText, "veth", "启动日志应说明 veth/nft 接线")
		assert.Contains(t, logText, "nft REDIRECT", "启动日志应说明 nft REDIRECT")
		assert.Contains(t, logText, "HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>", "启动日志应说明 HTTP_PROXY 指向每会话网关")
		assert.Contains(t, logText, "回退环回代理模式", "启动日志应说明运行期失败自动回退并告警")
		assert.Contains(t, logText, "不得声称已强制出网", "启动日志应保留未验证时不得声称强制出网")
	} else {
		assert.Contains(t, logText, "强制出网网络接入不可用", "缺少前置时启动日志应明确回退环回模式")
		assert.Contains(t, logText, "回退环回代理模式", "启动日志应说明回退")
		assert.Contains(t, logText, "不能声称强制经代理", "无网络强制重定向时不得声称强制代理")
	}
	assert.Contains(t, logText, "zeokeel-call 桥已启用", "启用后应创建并注入 zeokeel-call 桥")
	assert.Contains(t, logText, "ZEOKEEL_RUNTIME_EGRESS_PROXY_URL", "启动日志应说明 HTTP_PROXY 注入来源")
	assert.Contains(t, logText, "10.200.0.1:3128", "启动日志应记录注入的代理地址")
	assert.Contains(t, logText, "不构成强制代理", "仅 env 注入不足以声称强制代理")
	// 收尾：取消 serve ctx 并执行 spawn 的关闭钩子（Close / 最终 flush；生产由 serve 把 serve ctx 传给钩子）。
	devCancel()
	for _, fn := range *spawnedDev {
		require.NoError(t, fn(devCtx))
	}
}

// runtimeAsErr 断言错误为 *contract.Error 并返回（cmd 测试无 platform 的 asErr 帮助函数）。
func runtimeAsErr(t *testing.T, err error) *contract.Error {
	t.Helper()
	if err == nil {
		t.Fatal("应返回错误")
	}
	ce, ok := err.(*contract.Error)
	if !ok {
		t.Fatalf("错误不是 *contract.Error: %T %v", err, err)
	}
	return ce
}

// TestProbeRuntimeEnvironmentEgressProxy 覆盖 doctor 对 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL 的展示与非法值报错：
// 配置合法时 egress 检查列出注入地址并注明"仅注入、未接 veth 不构成强制代理"；非法时单列 egress-proxy 错误。
func TestProbeRuntimeEnvironmentEgressProxy(t *testing.T) {
	base := t.TempDir()
	sha := strings.Repeat("9c", 32)
	rootfs := filepath.Join(base, "rootfs")
	require.NoError(t, os.MkdirAll(filepath.Join(rootfs, sha), 0o755))
	cfg := config.Defaults()
	cfg.Runtime.Enabled = true
	cfg.Runtime.RootfsDir = rootfs
	cfg.Runtime.UsersDir = filepath.Join(base, "users")
	cfg.Runtime.CgroupRoot = filepath.Join(base, "cgroup")
	cfg.Runtime.UIDRange = "100000-100010"
	byName := func(cs []runtimeDoctorCheck) map[string]runtimeDoctorCheck {
		m := map[string]runtimeDoctorCheck{}
		for _, c := range cs {
			m[c.Name] = c
		}
		return m
	}

	// 1) 配置为空：回退环境变量 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL（dev/测试覆盖）。
	t.Setenv("ZEOKEEL_RUNTIME_EGRESS_PROXY_URL", "http://10.200.0.1:3128")
	m := byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "ok", m["egress"].State)
	assert.Contains(t, m["egress"].Detail, "http://10.200.0.1:3128")
	assert.Contains(t, m["egress"].Detail, "ZEOKEEL_RUNTIME_EGRESS_PROXY_URL")
	assert.Contains(t, m["egress"].Detail, "仅注入")
	assert.Contains(t, m["egress"].Detail, "不构成强制代理")
	if ok, _, _ := sandbox.NetworkProbe(context.Background()); ok {
		assert.Equal(t, "ok", m["egress-network"].State, "本机具备网络前置时 egress-network 实际校验通过")
		assert.Contains(t, m["egress-network"].Detail, "强制出网网络接入可用")
	} else {
		assert.Equal(t, "error", m["egress-network"].State)
		assert.Contains(t, m["egress-network"].Detail, "不能声称")
	}
	assert.Contains(t, m["egress"].Detail, "network=auto", "egress 检查应展示网络模式")
	_, hasErr := m["egress-proxy"]
	assert.False(t, hasErr, "合法代理地址不应产生 egress-proxy 错误")

	// 2) 环境变量非法且配置为空 → egress-proxy 明确报错。
	t.Setenv("ZEOKEEL_RUNTIME_EGRESS_PROXY_URL", "socks5://127.0.0.1:1080")
	m = byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "error", m["egress-proxy"].State, "非法代理地址应在 doctor 中明确报错")
	assert.Contains(t, m["egress-proxy"].Detail, "ZEOKEEL_RUNTIME_EGRESS_PROXY_URL")

	// 3) 配置 runtime.egress.proxy_url 优先：忽略遗留/非法环境变量；doctor 显示配置来源。
	cfg.Runtime.Egress.ProxyURL = "http://10.200.0.2:3128"
	m = byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "ok", m["egress"].State)
	assert.Contains(t, m["egress"].Detail, "http://10.200.0.2:3128")
	assert.Contains(t, m["egress"].Detail, "runtime.egress.proxy_url")
	assert.NotContains(t, m["egress"].Detail, "10.200.0.1:3128")
	_, hasErr = m["egress-proxy"]
	assert.False(t, hasErr, "配置已给出代理地址时应忽略非法环境变量（配置优先）")

	// 4) 配置为空且环境变量为空：不注入、无 egress-proxy 错误。
	cfg.Runtime.Egress.ProxyURL = ""
	t.Setenv("ZEOKEEL_RUNTIME_EGRESS_PROXY_URL", "")
	m = byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "ok", m["egress"].State)
	assert.Contains(t, m["egress"].Detail, "未配置 runtime.egress.proxy_url")
	assert.Contains(t, m["egress"].Detail, "不注入 HTTP(S)_PROXY")
	_, hasErr = m["egress-proxy"]
	assert.False(t, hasErr)
}

// TestProbeRuntimeNetworkChecks 覆盖 task-20 的 doctor 网络校验：
//   - runtime.egress.network=off → egress-network 告警（仅 HTTP(S)_PROXY 注入，不能声称强制出网）；egress 展示 network=off；
//   - auto 且缺少 ip/nft（PATH 指向空目录模拟）→ egress-network 错误并明确"不能声称强制经代理"与处置提示；egress 展示 network=auto。
func TestProbeRuntimeNetworkChecks(t *testing.T) {
	base := t.TempDir()
	sha := strings.Repeat("8b", 32)
	rootfs := filepath.Join(base, "rootfs")
	require.NoError(t, os.MkdirAll(filepath.Join(rootfs, sha), 0o755))
	cfg := config.Defaults()
	cfg.Runtime.Enabled = true
	cfg.Runtime.RootfsDir = rootfs
	cfg.Runtime.UsersDir = filepath.Join(base, "users")
	cfg.Runtime.CgroupRoot = filepath.Join(base, "cgroup")
	cfg.Runtime.UIDRange = "100000-100010"
	byName := func(cs []runtimeDoctorCheck) map[string]runtimeDoctorCheck {
		m := map[string]runtimeDoctorCheck{}
		for _, c := range cs {
			m[c.Name] = c
		}
		return m
	}

	// 1) 显式 off：告警而非错误（可运行，但只是环回代理模式；不得声称强制）。
	cfg.Runtime.Egress.Network = "off"
	m := byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "warn", m["egress-network"].State)
	assert.Contains(t, m["egress-network"].Detail, "runtime.egress.network=off")
	assert.Contains(t, m["egress-network"].Detail, "不能声称强制经代理")
	assert.Contains(t, m["egress"].Detail, "network=off")

	// 2) auto 且缺少 ip/nft（空 PATH）：error，列出缺失项与处置，明确不能声称强制；egress 展示 network=auto。
	cfg.Runtime.Egress.Network = "auto"
	t.Setenv("PATH", t.TempDir())
	m = byName(probeRuntimeEnvironment(context.Background(), &cfg))
	assert.Equal(t, "error", m["egress-network"].State, "缺 ip/nft 时 egress-network 应报错（运行期会回退环回模式）")
	assert.Contains(t, m["egress-network"].Detail, "不能声称强制经代理")
	assert.Contains(t, m["egress-network"].Detail, "处置")
	assert.Contains(t, m["egress-network"].Detail, "ip")
	assert.Contains(t, m["egress-network"].Detail, "nft")
	assert.Contains(t, m["egress"].Detail, "network=auto")
}

// ADR-187：沙箱出网拦截的部署依赖地址——平台数据库（运行时与迁移连接串）与平台监听地址。
func TestRuntimeEgressDenyTargets(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.URL = "postgres://zeokeel_runtime@db.internal:5433/zeokeel?sslmode=disable"
	cfg.Database.MigratorURL = "host=10.9.8.7 port=5432 user=zeokeel_migrator dbname=zeokeel"
	cfg.Server.Listen = "10.0.0.5:8080"
	got := runtimeEgressDenyTargets(cfg)
	want := map[string]bool{"db.internal:5433": true, "10.9.8.7:5432": true, "10.0.0.5:8080": true}
	if len(got) != len(want) {
		t.Fatalf("拒绝目标 = %v，期望 %v", got, want)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("意外的拒绝目标 %q（全部：%v）", g, got)
		}
	}
	// 非法/空连接串不报错（由数据库连接本身报错），监听 ":8080" 已被宿主网卡/环回整段覆盖，不重复登记。
	cfg2 := &config.Config{}
	cfg2.Database.URL = "::::"
	cfg2.Server.Listen = ":8080"
	cfg3 := &config.Config{}
	cfg3.Server.Listen = "127.0.0.1:0" // 随机端口（测试/开发）：不登记
	if got := runtimeEgressDenyTargets(cfg3); len(got) != 0 {
		t.Fatalf("随机端口监听不应登记拒绝目标，实际 %v", got)
	}
	if got := runtimeEgressDenyTargets(cfg2); len(got) != 0 {
		t.Fatalf("应无额外拒绝目标，实际 %v", got)
	}
}
