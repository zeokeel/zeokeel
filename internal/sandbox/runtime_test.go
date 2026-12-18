package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testManager(t *testing.T) (*Manager, Session) {
	t.Helper()
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	users := filepath.Join(base, "users")
	sess := testSession()
	sess.HostUID = 100001
	sess.HostGID = 100001
	sess.Limits = Limits{CPUMillis: 1000, MemoryMB: 128, PidsLimit: 16, DiskMB: 64}
	if err := os.MkdirAll(filepath.Join(rootfs, sess.BaseImage), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.Enabled = true
	cfg.RootfsDir = rootfs
	cfg.UsersDir = users
	cfg.StagingDir = filepath.Join(users, ".staging")
	cfg.DisableCgroup = true
	cfg.UIDRange = "100000-100010"
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return m, sess
}

func TestNewManager(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.RootfsDir = filepath.Join(base, "rootfs")
	cfg.UsersDir = filepath.Join(base, "users")
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	got := m.Config()
	if got.RootfsDir != cfg.RootfsDir || got.StagingDir != filepath.Join(cfg.UsersDir, ".staging") {
		t.Fatalf("Config 未规范化: %+v", got)
	}
	if got.Limits.CPUMillis != DefaultCPUQuotaMillis {
		t.Fatalf("限额未回填默认: %+v", got.Limits)
	}
	if _, err := New(RuntimeConfig{Enabled: true, UIDRange: "bad", RootfsDir: "/x", UsersDir: "/y"}); err == nil {
		t.Fatal("非法配置应导致 New 失败")
	}
}

func TestExecDisabledReturnsUnsupported(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.RootfsDir = filepath.Join(base, "rootfs")
	cfg.UsersDir = filepath.Join(base, "users")
	cfg.DisableCgroup = true
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Exec(context.Background(), ExecRequest{Session: testSession(), Command: []string{"/bin/true"}})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("禁用时 Exec 应返回 ErrUnsupported，实际 %v", err)
	}
}

func TestNormalizeExecRequest(t *testing.T) {
	t.Parallel()
	m, sess := testManager(t)
	good := func() ExecRequest {
		return ExecRequest{Session: sess, Command: []string{"/bin/true"}}
	}
	n, err := m.normalizeExecRequest(good())
	if err != nil {
		t.Fatalf("合法请求被拒绝: %v", err)
	}
	if n.Timeout != DefaultTimeout || n.WorkDir != DefaultWorkDir || n.Hostname != DefaultHostname {
		t.Fatalf("默认值未回填: timeout=%v workdir=%q hostname=%q", n.Timeout, n.WorkDir, n.Hostname)
	}
	want := sess.Limits
	want.ScratchMB = DefaultScratchMB // 未给出的会话临时空间回填默认（ADR-462）
	if n.Limits != want {
		t.Fatalf("限额未保留: %+v", n.Limits)
	}
	// 请求中限额为零时回填配置默认
	r := good()
	r.Limits = Limits{}
	n, err = m.normalizeExecRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if n.Limits.CPUMillis != DefaultCPUQuotaMillis || n.Limits.MemoryMB != DefaultMemoryMB || n.Limits.PidsLimit != DefaultPidsLimit || n.Limits.DiskMB != DefaultDiskMB {
		t.Fatalf("限额回填错误（应回填配置默认值）: %+v", n.Limits)
	}

	cases := []struct {
		name string
		mod  func(*ExecRequest)
		want string
	}{
		{"空命令", func(r *ExecRequest) { r.Command = nil }, "command"},
		{"空 argv0", func(r *ExecRequest) { r.Command = []string{""} }, "command"},
		{"NUL 参数", func(r *ExecRequest) { r.Command = []string{"/bin/true", "a\x00b"} }, "NUL"},
		{"相对路径命令", func(r *ExecRequest) { r.Command = []string{"bin/true"} }, "绝对路径"},
		{"NUL 环境变量", func(r *ExecRequest) { r.Env = []string{"A=b\x00c"} }, "NUL"},
		{"环境变量缺等号", func(r *ExecRequest) { r.Env = []string{"PATH"} }, "环境变量"},
		{"环境变量名非法", func(r *ExecRequest) { r.Env = []string{"1BAD=x"} }, "环境变量"},
		{"空环境变量名", func(r *ExecRequest) { r.Env = []string{"=x"} }, "环境变量"},
		{"相对工作目录", func(r *ExecRequest) { r.WorkDir = "workspace" }, "工作目录"},
		{"工作目录未规范化", func(r *ExecRequest) { r.WorkDir = "/mnt/../etc" }, "工作目录"},
		{"工作目录含 NUL", func(r *ExecRequest) { r.WorkDir = "/mnt/\x00x" }, "工作目录"},
		{"超时为负", func(r *ExecRequest) { r.Timeout = -time.Second }, "timeout"},
		{"输出目录相对", func(r *ExecRequest) { r.OutputDir = "out" }, "outputDir"},
		{"输出目录含 NUL", func(r *ExecRequest) { r.OutputDir = "/tmp/a\x00b" }, "outputDir"},
		{"输出目录在 workspace 内", func(r *ExecRequest) { r.OutputDir = filepath.Join(m.cfg.UsersDir, sess.UserID, "workspace", "out") }, "outputDir"},
		{"输出目录在 rootfs 内", func(r *ExecRequest) { r.OutputDir = filepath.Join(m.cfg.RootfsDir, "out") }, "outputDir"},
		{"主机名非法", func(r *ExecRequest) { r.Hostname = "BAD HOST" }, "主机名"},
		{"host_uid 越界", func(r *ExecRequest) { r.HostUID = 99999 }, "host_uid"},
		{"host_gid 越界", func(r *ExecRequest) { r.HostGID = 100099 }, "host_gid"},
		{"user 标识非法", func(r *ExecRequest) { r.UserID = "../etc" }, "user"},
		{"runtime 标识非法", func(r *ExecRequest) { r.RuntimeID = "a/b" }, "runtime"},
		{"base_image 非法", func(r *ExecRequest) { r.BaseImage = "zz" }, "base_image"},
		{"限额为负", func(r *ExecRequest) { r.Limits.MemoryMB = -1 }, "memory"},
		{"超时但工作目录合法", func(r *ExecRequest) { r.Timeout = time.Second; r.WorkDir = "/tmp" }, ""},
		{"合法环境变量", func(r *ExecRequest) { r.Env = []string{"FOO=bar", "PATH=/bin"} }, ""},
	}
	for _, tc := range cases {
		r := good()
		tc.mod(&r)
		_, err := m.normalizeExecRequest(r)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: 不应报错: %v", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: 应报错", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 错误信息 %q 未包含 %q", tc.name, err.Error(), tc.want)
		}
	}
}

func TestNormalizeExecRequestOutputDirRules(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	rootfs := filepath.Join(base, "rootfs")
	users := filepath.Join(base, "users")
	workspace := filepath.Join(users, "u1", "workspace")
	for _, d := range []string{filepath.Join(rootfs, strings.Repeat("ab", 32)), workspace, filepath.Join(base, "out")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.Enabled = true
	cfg.RootfsDir = rootfs
	cfg.UsersDir = users
	cfg.DisableCgroup = true
	cfg.UIDRange = "100000-100010"
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession()
	s.UserID = "u1"
	s.HostUID, s.HostGID = 100001, 100001
	req := ExecRequest{Session: s, Command: []string{"/bin/true"}, OutputDir: filepath.Join(base, "out")}
	if _, err := m.normalizeExecRequest(req); err != nil {
		t.Fatalf("合法输出目录被拒绝: %v", err)
	}
	req.OutputDir = workspace + "/x"
	if _, err := m.normalizeExecRequest(req); err == nil {
		t.Fatal("输出目录位于 workspace 内应被拒绝")
	}
	req.OutputDir = filepath.Join(rootfs, "x")
	if _, err := m.normalizeExecRequest(req); err == nil {
		t.Fatal("输出目录位于 rootfs 内应被拒绝")
	}
	req.OutputDir = workspace
	if _, err := m.normalizeExecRequest(req); err == nil {
		t.Fatal("输出目录等于 workspace 应被拒绝")
	}
}

func TestBuildEnv(t *testing.T) {
	t.Parallel()
	env := buildEnv([]string{"FOO=bar baz", "PATH=/bin", "FOO=second"})
	get := func(k string) (string, int) {
		val, n := "", 0
		for _, kv := range env {
			if kk, vv, ok := strings.Cut(kv, "="); ok && kk == k {
				val = vv
				n++
			}
		}
		return val, n
	}
	if v, n := get("PATH"); v != "/bin" || n != 1 {
		t.Errorf("PATH 应被覆盖且只保留一份: %q x%d", v, n)
	}
	if v, n := get("FOO"); v != "second" || n != 1 {
		t.Errorf("重复追加变量后者生效: %q x%d", v, n)
	}
	if v, n := get("HOME"); v != "/mnt/workspace/.home" || n != 1 {
		t.Errorf("默认 HOME 应位于工作区（跨会话持久）: %q x%d", v, n)
	}
	if v, n := get("TMPDIR"); v != "/tmp" || n != 1 {
		t.Errorf("默认 TMPDIR 丢失: %q x%d", v, n)
	}
	// 不继承宿主环境变量（buildEnv 只由默认值与请求追加组成）
	for _, kv := range env {
		if strings.HasPrefix(kv, "DSH_") || strings.HasPrefix(kv, "GOCACHE=") {
			t.Errorf("不应继承宿主环境变量: %q", kv)
		}
	}
}

// TestBuildEnvPersistentHome 校验语言级安装持久化的默认环境（ADR-226）：HOME 位于工作区隐藏目录，
// npm -g / pip install 默认落到 HOME 下，PATH 前置其 bin；调用方显式传入的同名变量优先。
func TestBuildEnvPersistentHome(t *testing.T) {
	t.Parallel()
	lookup := func(env []string, k string) (string, int) {
		val, n := "", 0
		for _, kv := range env {
			if kk, vv, ok := strings.Cut(kv, "="); ok && kk == k {
				val = vv
				n++
			}
		}
		return val, n
	}
	env := buildEnv(nil)
	want := map[string]string{
		"HOME":                       "/mnt/workspace/.home",
		"NPM_CONFIG_PREFIX":          "/mnt/workspace/.home/.npm-global",
		"PYTHONUSERBASE":             "/mnt/workspace/.home/.local",
		"PIP_USER":                   "1",
		"PIP_BREAK_SYSTEM_PACKAGES":  "1",
		"PIP_ROOT_USER_ACTION":       "ignore",
		"NPM_CONFIG_UPDATE_NOTIFIER": "false",
		// corepack 首次运行 pnpm/yarn 时不交互询问是否下载（沙箱里没有人回答，ADR-417）。
		"COREPACK_ENABLE_DOWNLOAD_PROMPT": "0",
		"PATH":                            "/mnt/workspace/.home/.npm-global/bin:/mnt/workspace/.home/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	for k, v := range want {
		if got, n := lookup(env, k); got != v || n != 1 {
			t.Errorf("默认 %s = %q x%d，期望 %q", k, got, n, v)
		}
	}
	// 调用方改 HOME：派生变量随之指向新 HOME；显式给出的派生变量 / PATH 原样优先。
	env = buildEnv([]string{"HOME=/data/h", "PYTHONUSERBASE=/opt/py"})
	if got, _ := lookup(env, "NPM_CONFIG_PREFIX"); got != "/data/h/.npm-global" {
		t.Errorf("NPM_CONFIG_PREFIX 应随调用方 HOME 派生: %q", got)
	}
	if got, _ := lookup(env, "PYTHONUSERBASE"); got != "/opt/py" {
		t.Errorf("调用方显式 PYTHONUSERBASE 应优先: %q", got)
	}
	if got, _ := lookup(env, "PATH"); !strings.HasPrefix(got, "/data/h/.npm-global/bin:/opt/py/bin:/usr/local/sbin:") {
		t.Errorf("PATH 应前置派生 bin 目录: %q", got)
	}
	env = buildEnv([]string{"PATH=/bin"})
	if got, n := lookup(env, "PATH"); got != "/bin" || n != 1 {
		t.Errorf("调用方显式 PATH 应原样优先: %q x%d", got, n)
	}
}

func TestHomeDirFromEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		env  []string
		want string
	}{
		{[]string{"HOME=/mnt/workspace/.home"}, "/mnt/workspace/.home"},
		{[]string{"HOME=relative"}, ""},
		{[]string{"HOME=/a/../b"}, ""},
		{[]string{"HOME=/"}, ""},
		{[]string{"PATH=/bin"}, ""},
	}
	for _, c := range cases {
		if got := homeDirFromEnv(c.env); got != c.want {
			t.Errorf("homeDirFromEnv(%v) = %q，期望 %q", c.env, got, c.want)
		}
	}
}

func TestRootfsMissingRejected(t *testing.T) {
	t.Parallel()
	m, sess := testManager(t)
	if err := os.RemoveAll(m.Config().RootfsDir); err != nil {
		t.Fatal(err)
	}
	_, err := m.normalizeExecRequest(ExecRequest{Session: sess, Command: []string{"/bin/true"}})
	if err == nil || !strings.Contains(err.Error(), "rootfs") {
		t.Fatalf("缺失 rootfs 应报错并指出 rootfs，实际 %v", err)
	}
}

func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("跳过：需要 root——沙箱集成测试要创建 user namespace、overlay、pivot_root 与 cgroup，并切换目录属主；" +
			"CI 托管 runner 以普通用户运行时会跳过，请在 root 容器（--cap-add SYS_ADMIN --security-opt seccomp=unconfined）中运行 make test 覆盖")
	}
}

func TestPrepareCreatesOwnedLayoutAndChownsWorkspace(t *testing.T) {
	requireRoot(t)
	m, sess := testManager(t)
	paths, err := m.Layout().SessionPaths(sess)
	if err != nil {
		t.Fatal(err)
	}
	// 预先创建 workspace（root 属主）与嵌套文件、指向外部的符号链接，验证会话启动时递归 chown 且不跟随符号链接
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(paths.WorkspaceDir, "a", "b")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(nested, "f.txt")
	if err := os.WriteFile(file, []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(paths.WorkspaceDir, "link")); err != nil {
		t.Fatal(err)
	}

	got, err := m.Prepare(context.Background(), sess)
	if err != nil {
		t.Fatalf("Prepare 失败: %v", err)
	}
	if got != paths {
		t.Fatalf("Prepare 返回路径不一致: %+v vs %+v", got, paths)
	}
	checkOwned := func(path string, uid, gid uint32, mode os.FileMode) {
		t.Helper()
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatalf("无法取得 %s 的 stat", path)
		}
		if st.Uid != uid || st.Gid != gid {
			t.Errorf("%s 属主 = %d:%d，期望 %d:%d", path, st.Uid, st.Gid, uid, gid)
		}
		if mode != 0 && fi.Mode().Perm() != mode {
			t.Errorf("%s 权限 = %o，期望 %o", path, fi.Mode().Perm(), mode)
		}
	}
	checkOwned(paths.WorkspaceDir, sess.HostUID, sess.HostGID, 0o700)
	checkOwned(file, sess.HostUID, sess.HostGID, 0o644)
	checkOwned(paths.UpperDir, sess.HostUID, sess.HostGID, 0o700)
	checkOwned(paths.SessionDir, sess.HostUID, sess.HostGID, 0o700)
	// 符号链接本身被 lchown，目标文件属主不变（未被跟随）
	checkOwned(filepath.Join(paths.WorkspaceDir, "link"), sess.HostUID, sess.HostGID, 0)
	checkOwned(target, 0, 0, 0o600)
	// 用户目录与 sessions 目录需允许 host_uid 穿越（o+x），且不属 host_uid
	checkOwned(paths.UserDir, 0, 0, 0o711)
	checkOwned(filepath.Join(paths.UserDir, "sessions"), 0, 0, 0o711)

	// 换一个会话 uid（同用户）：workspace 递归改属主，upper 为新会话目录
	sess2 := sess
	sess2.RuntimeID = "rt-second"
	sess2.HostUID, sess2.HostGID = 100002, 100002
	p2, err := m.Prepare(context.Background(), sess2)
	if err != nil {
		t.Fatalf("第二次 Prepare 失败: %v", err)
	}
	checkOwned(file, 100002, 100002, 0o644)
	checkOwned(p2.UpperDir, 100002, 100002, 0o700)
	checkOwned(paths.WorkspaceDir, 100002, 100002, 0o700)
}

func TestPrepareRejectsSymlinkEscapeInIDs(t *testing.T) {
	requireRoot(t)
	m, sess := testManager(t)
	// 在 users 下放一个指向外部的符号链接作为 user 目录；Prepare 不应跟随它创建/改属主到外部
	outside := t.TempDir()
	paths, err := m.Layout().SessionPaths(sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.Config().UsersDir, 0o711); err != nil {
		t.Fatal(err)
	}
	// 意图用合法 ID 但预先放置 symlink 抢占目录名；Prepare 必须拒绝（Lstat 发现非目录）
	if err := os.Symlink(outside, paths.UserDir); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Prepare(context.Background(), sess); err == nil {
		t.Fatal("user 目录为符号链接时 Prepare 应拒绝")
	}
	if fi, err := os.Lstat(outside); err != nil || !fi.IsDir() {
		t.Fatalf("外部目录不应被破坏: %v", err)
	}
}

func TestDestroySessionKeepsWorkspace(t *testing.T) {
	requireRoot(t)
	m, sess := testManager(t)
	paths, err := m.Prepare(context.Background(), sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.WorkspaceDir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.UpperDir, "drop.txt"), []byte("drop"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.DestroySession(context.Background(), sess.UserID, sess.RuntimeID); err != nil {
		t.Fatalf("DestroySession 失败: %v", err)
	}
	if _, err := os.Stat(paths.SessionDir); !os.IsNotExist(err) {
		t.Fatalf("会话目录应被删除: %v", err)
	}
	if _, err := os.Stat(paths.UpperDir); !os.IsNotExist(err) {
		t.Fatalf("upper 应随会话删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.WorkspaceDir, "keep.txt")); err != nil {
		t.Fatalf("workspace 应保留: %v", err)
	}
	// 幂等
	if err := m.DestroySession(context.Background(), sess.UserID, sess.RuntimeID); err != nil {
		t.Fatalf("重复 DestroySession 应幂等: %v", err)
	}
	// 非法标识不得删除任何东西
	for _, bad := range []string{"..", "../x", "a/b", ""} {
		if err := m.DestroySession(context.Background(), bad, sess.RuntimeID); err == nil {
			t.Errorf("非法 userID %q 应被拒绝", bad)
		}
		if err := m.DestroySession(context.Background(), sess.UserID, bad); err == nil {
			t.Errorf("非法 runtimeID %q 应被拒绝", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(paths.WorkspaceDir, "keep.txt")); err != nil {
		t.Fatalf("非法调用后 workspace 不应受损: %v", err)
	}
}

func TestDestroyWorkspace(t *testing.T) {
	requireRoot(t)
	m, sess := testManager(t)
	paths, err := m.Prepare(context.Background(), sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.WorkspaceDir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.DestroyWorkspace(context.Background(), sess.UserID); err != nil {
		t.Fatalf("DestroyWorkspace 失败: %v", err)
	}
	if _, err := os.Stat(paths.WorkspaceDir); !os.IsNotExist(err) {
		t.Fatalf("workspace 应被删除: %v", err)
	}
	if err := m.DestroyWorkspace(context.Background(), sess.UserID); err != nil {
		t.Fatalf("重复 DestroyWorkspace 应幂等: %v", err)
	}
	if err := m.DestroyWorkspace(context.Background(), "../etc"); err == nil {
		t.Fatal("非法 userID 应被拒绝")
	}
}

func TestPrepareRejectsBadSession(t *testing.T) {
	requireRoot(t)
	m, sess := testManager(t)
	bad := sess
	bad.HostUID = 0
	if _, err := m.Prepare(context.Background(), bad); err == nil {
		t.Fatal("host_uid=0 应被拒绝")
	}
	bad = sess
	bad.HostGID = 99999
	if _, err := m.Prepare(context.Background(), bad); err == nil {
		t.Fatal("越界 host_gid 应被拒绝")
	}
	bad = sess
	bad.BaseImage = "short"
	if _, err := m.Prepare(context.Background(), bad); err == nil {
		t.Fatal("非法 base_image 应被拒绝")
	}
}
