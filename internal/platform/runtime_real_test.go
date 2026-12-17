package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// TestRuntimeRealSandboxExec 端到端验证平台运行时领域 → SandboxEngine → internal/sandbox 的真实执行链：
// EnsureRuntime（真实 Prepare/overlay/uid 映射）→ ExecRuntime → sandbox_exec_result + 审计落库；
// 覆盖 probe（userns/uid=0/无 capability/pivot_root）、Env 传递、workspace 写回宿主并切属主、非零退出码、超时杀进程组。
//
// 与 internal/sandbox 集成测试一致：需要 root、内核 userns/overlay/pivot_root；构建最小 rootfs（testdata/helper 静态程序，
// 不依赖 Debian rootfs）。本环境 /sys/fs/cgroup 只读未委派，因此测试显式以 DisableCgroup=true 运行（仅测试夹具；
// 生产严格模式由 setupRuntime 保证，仅 ZEOKEEL_DEV=1 才降级并告警）；真实 cgroup 限额由 internal/sandbox 的
// integration_cgroup_test.go 在可委派环境覆盖（这里自动 Skip）。
func TestRuntimeRealSandboxExec(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过真实沙箱执行测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root 才能创建 user namespace/overlay 并执行真实沙箱")
	}
	ctx := context.Background()

	// 1) 构建最小 rootfs（复用 internal/sandbox 的测试 helper）。
	binDir := t.TempDir()
	helper := filepath.Join(binDir, "helper")
	build := exec.Command("go", "build", "-trimpath", "-o", helper, "../sandbox/testdata/helper")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建沙箱 helper 失败（需要 go 工具链与可写 GOCACHE），跳过真实执行：%v\n%s", err, out)
	}
	// 沙箱 init 以宿主非特权 uid 运行，需要能穿越到 UsersDir 与 workspace：用可穿越的短路径目录。
	base := runtimeTraversableDir(t)
	shaBytes := sha256.Sum256([]byte("zeokeel-platform-runtime-real-rootfs-v1"))
	sha := hex.EncodeToString(shaBytes[:])
	lower := filepath.Join(base, "rootfs", sha)
	for _, d := range []string{filepath.Join(lower, "bin"), filepath.Join(lower, "etc")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	realCopyFile(t, helper, filepath.Join(lower, "bin", "helper"))
	realWriteFile(t, filepath.Join(lower, "lower.txt"), "lower-v1")
	realWriteFile(t, filepath.Join(lower, "etc", "hostname"), "lower-host")

	uidBase := nextRuntimeUIDBase()
	settings := DefaultRuntimeSettings()
	settings.Enabled = true
	settings.UIDBounds = sandbox.UIDBounds{Min: uint32(uidBase), Max: uint32(uidBase + 9)}
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = sha
	settings.OwnerInstance = uuid.Must(uuid.NewV7())
	useTestRuntimeNetwork(&settings) // 独立网段与端口池（ADR-249）

	eng, err := NewSandboxEngine(settings, nil, SandboxEngineOptions{DisableCgroup: true, NetworkNameTag: "pt"}) // 仅测试夹具降级 cgroup；pt 标签隔离测试网络命名
	require.NoError(t, err)
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	if rep := eng.Probe(ctx); !rep.Supported {
		t.Skipf("当前环境不支持真实沙箱（userns/overlay/pivot_root/staging 挂载），跳过：%v", rep.Failed())
	}

	e := newTestEnv(t)
	e.svc.SetRuntimeEngine(eng)
	user := e.seedUser(t, uniq("rt-real"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	if err != nil {
		if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
			t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
		}
		t.Fatalf("EnsureRuntime 失败: %v", err)
	}
	assert.Equal(t, RuntimeStateRunning, rt.State)
	assert.Equal(t, uidBase, rt.HostUID, "真实引擎应按区间最小 uid 分配 host_uid")
	assert.Equal(t, sha, rt.BaseImage)
	wsHost := rt.WorkspaceDir
	assert.Equal(t, filepath.Join(settings.UsersDir, user.String(), "workspace"), wsHost)

	run := func(in RuntimeExecInput) *RuntimeExecResult {
		t.Helper()
		in.UserID, in.RuntimeID, in.Actor = user, &rt.ID, &user
		res, err := e.svc.ExecRuntime(ctx, in)
		if err != nil {
			if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
				t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
			}
			t.Fatalf("ExecRuntime(%v) 失败: %v", in.Command, err)
		}
		return res
	}

	// 2) probe：uid=0、无 capability、NoNewPrivs、pivot_root、/proc 与 /sys、hostname、cwd=/mnt/workspace。
	// 同时带一个敏感环境变量：验证 Env 传入沙箱，但审计参数不记录 Env/其值（stdout 输出属命令结果，另行断言）。
	res := run(RuntimeExecInput{TaskID: &task, Command: []string{"/bin/helper", "probe"}, Env: []string{"ZEOKEEL_REAL_TOKEN=real-secret-token"}, Timeout: 20 * time.Second})
	require.Equal(t, 0, res.ExitCode, "stderr=%q", res.StderrHead)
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
		assert.Contains(t, res.StdoutHead+res.StdoutTail, want)
	}
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND task_id = $2 AND runtime_id = $3 AND actor = $4 AND exit_code = 0 AND timed_out = false`, res.ExecID, task, rt.ID, user), "执行结果应落 sandbox_exec_result")
	// 审计 platform.runtime.exec：命令摘要记录、不记录 Env/环境变量值（含敏感值不出现）。
	var probeArgsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND result_summary->>'execId' = $1 ORDER BY at DESC, id DESC LIMIT 1`, res.ExecID.String()).Scan(&probeArgsB)
	})
	assert.Contains(t, string(probeArgsB), "/bin/helper probe", "审计应记录命令摘要")
	assert.NotContains(t, string(probeArgsB), "real-secret-token", "审计参数不得记录环境变量值")
	assert.NotContains(t, string(probeArgsB), `"env"`, "审计参数不得记录环境变量字段")
	assert.NotContains(t, string(probeArgsB), "ZEOKEEL_REAL_TOKEN", "审计参数不得记录环境变量名")

	// 3) Env 传递：命令输出能读到环境变量（real-secret-token 仅作为命令 stdout 出现）。
	resEnv := run(RuntimeExecInput{Command: []string{"/bin/helper", "env", "ZEOKEEL_REAL_TOKEN"}, Env: []string{"ZEOKEEL_REAL_TOKEN=real-secret-token"}, Timeout: 20 * time.Second})
	assert.Equal(t, 0, resEnv.ExitCode)
	assert.Contains(t, resEnv.StdoutHead+resEnv.StdoutTail, "ZEOKEEL_REAL_TOKEN=real-secret-token", "Env 应传入沙箱进程")
	var argsB []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND result_summary->>'execId' = $1 ORDER BY at DESC, id DESC LIMIT 1`, resEnv.ExecID.String()).Scan(&argsB)
	})
	assert.Contains(t, string(argsB), "/bin/helper env ZEOKEEL_REAL_TOKEN", "审计应记录命令摘要")

	// 4) workspace：沙箱内写 /mnt/workspace/real.txt → 落宿主 workspace 且属主切到 host_uid（session 级隔离）。
	resW := run(RuntimeExecInput{Command: []string{"/bin/helper", "write", "/mnt/workspace/real.txt", "hello-real"}, Timeout: 20 * time.Second})
	require.Equal(t, 0, resW.ExitCode, "stderr=%q", resW.StderrHead)
	data, err := os.ReadFile(filepath.Join(wsHost, "real.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello-real", string(data))
	fi, err := os.Stat(filepath.Join(wsHost, "real.txt"))
	require.NoError(t, err)
	st, ok := fi.Sys().(*syscall.Stat_t)
	require.True(t, ok)
	assert.Equal(t, uint32(uidBase), st.Uid, "workspace 文件属主应为会话 host_uid")

	// 4b) 同一员工第二个会话（ADR-315）：共用本人 uid，工作区不再递归改属主；两个会话并发写工作区都成功（旧实现会 EACCES）。
	rt2, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	require.NoError(t, err)
	assert.Equal(t, uidBase, rt2.HostUID, "同一员工第二个会话沿用本人 uid")
	ctimeOf := func(p string) syscall.Timespec {
		fi, err := os.Lstat(p)
		require.NoError(t, err)
		return fi.Sys().(*syscall.Stat_t).Ctim
	}
	before := ctimeOf(filepath.Join(wsHost, "real.txt"))
	time.Sleep(20 * time.Millisecond)
	var wg sync.WaitGroup
	results := make([]*RuntimeExecResult, 2)
	errs := make([]error, 2)
	for i, id := range []uuid.UUID{rt.ID, rt2.ID} {
		wg.Add(1)
		i, id := i, id
		go func() {
			defer wg.Done()
			results[i], errs[i] = e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &id, Actor: &user,
				Command: []string{"/bin/helper", "write", fmt.Sprintf("/mnt/workspace/conc-%d.txt", i), "ok"}, Timeout: 20 * time.Second})
		}()
	}
	wg.Wait()
	for i := range results {
		require.NoError(t, errs[i])
		assert.Equal(t, 0, results[i].ExitCode, "并发执行 %d 失败：stderr=%q", i, results[i].StderrHead)
	}
	assert.Equal(t, before, ctimeOf(filepath.Join(wsHost, "real.txt")), "第二个会话不应触发工作区递归改属主")

	// 4c) 空闲回收（ADR-316）：较早使用的 rt2 被 rt 取代 → 停止并删除改动层，工作区文件仍在。
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '1 hour' WHERE id = $1`, rt2.ID)
	n, err := e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'stopped'`, rt2.ID))
	_, statErr2 := os.Stat(rt2.UpperDir)
	assert.True(t, os.IsNotExist(statErr2), "回收应删除改动层: %v", statErr2)
	_, statErr2 = os.Stat(filepath.Join(wsHost, "conc-1.txt"))
	assert.NoError(t, statErr2, "回收不删工作区")

	// 5) 非零退出码：落库 exit_code=7，审计 outcome 仍为 ok（已执行完成，退出码记录在 args/summary）。
	resExit := run(RuntimeExecInput{Command: []string{"/bin/helper", "exit", "7"}, Timeout: 20 * time.Second})
	assert.Equal(t, 7, resExit.ExitCode)
	assert.False(t, resExit.TimedOut)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND exit_code = 7 AND timed_out = false`, resExit.ExecID))

	// 6) 超时：杀掉整个进程组（helper tree 派生子进程），结果落库 timed_out=true，审计 outcome=error，运行时仍 running。
	start := time.Now()
	resT := run(RuntimeExecInput{Command: []string{"/bin/helper", "tree", "3", "60000", "rt-real-timeout"}, Timeout: 400 * time.Millisecond})
	assert.True(t, resT.TimedOut, "应超时: exit=%d stdout=%q", resT.ExitCode, resT.StdoutHead)
	assert.False(t, resT.Canceled)
	assert.Less(t, time.Since(start), 15*time.Second, "超时应及时杀进程组返回")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_exec_result WHERE id = $1 AND timed_out = true`, resT.ExecID))
	var outcome string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT outcome FROM platform.audit WHERE capability_id = 'platform.runtime.exec' AND args->>'execId' IS NULL AND result_summary->>'execId' = $1`, resT.ExecID.String()).Scan(&outcome)
	})
	assert.Equal(t, "error", outcome)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.user_runtime WHERE id = $1 AND state = 'running'`, rt.ID), "超时后运行时仍为 running")

	// 7) 停止：真实 DestroySession 删除会话 upper（保留 workspace）；workspace 文件仍在。
	stopped, err := e.svc.StopRuntime(ctx, rt.ID, &user)
	require.NoError(t, err)
	assert.Equal(t, RuntimeStateStopped, stopped.State)
	_, statErr := os.Stat(rt.UpperDir)
	assert.True(t, os.IsNotExist(statErr), "stop 应删除会话 upper 目录: %v", statErr)
	_, statErr = os.Stat(filepath.Join(wsHost, "real.txt"))
	assert.NoError(t, statErr, "stop 不应删除用户级 workspace")
}

// realCopyFile 复制可执行 helper 到 rootfs（0755）。
func realCopyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dst, b, 0o755))
}

// realWriteFile 写入 rootfs 普通文件（0644）。
func realWriteFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}
