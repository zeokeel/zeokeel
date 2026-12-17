package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// TestAgentWorkspaceAreasRealSandbox 在真实沙箱里验证工作区整理（ADR-359～362）：
// bash 当前目录是对话草稿区、$WORK/$OUTPUTS/$UPLOADS 注入正确、沙箱用户能在草稿区与 outputs/ 写文件、
// present_files 把草稿区文件移动到 outputs/ 后沙箱内仍可读、长输出落在任务归档区、到期清理按时删除草稿区与归档。
// 运行条件同 TestRuntimeRealSandboxExec（root + userns/overlay/pivot_root），不满足时 Skip。
func TestAgentWorkspaceAreasRealSandbox(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过真实沙箱执行测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root 才能执行真实沙箱")
	}
	ctx := context.Background()
	binDir := t.TempDir()
	helper := filepath.Join(binDir, "helper")
	build := exec.Command("go", "build", "-trimpath", "-o", helper, "../sandbox/testdata/helper")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建沙箱 helper 失败，跳过：%v\n%s", err, out)
	}
	base := runtimeTraversableDir(t)
	shaBytes := sha256.Sum256([]byte("zeokeel-platform-runtime-real-rootfs-ws-v1"))
	sha := hex.EncodeToString(shaBytes[:])
	lower := filepath.Join(base, "rootfs", sha)
	for _, d := range []string{filepath.Join(lower, "bin"), filepath.Join(lower, "etc")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	realCopyFile(t, helper, filepath.Join(lower, "bin", "helper"))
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
	useTestRuntimeNetwork(&settings)
	eng, err := NewSandboxEngine(settings, nil, SandboxEngineOptions{DisableCgroup: true, NetworkNameTag: "pw"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	if rep := eng.Probe(ctx); !rep.Supported {
		t.Skipf("当前环境不支持真实沙箱，跳过：%v", rep.Failed())
	}

	e := newTestEnv(t)
	e.svc.SetRuntimeEngine(eng)
	user := e.seedUser(t, uniq("ws-real"))
	taskID := e.seedRuntimeTask(t, user, "running")
	task, err := e.svc.GetTask(ctx, taskID)
	require.NoError(t, err)

	// 与 cmd agentShell 相同的接线：工作目录与环境变量来自 AgentShellEnv
	wd, env := e.svc.AgentShellEnv(ctx, task)
	require.Equal(t, "/mnt/workspace/.zeokeel/work/"+task.ConversationID.String(), wd)
	run := func(args ...string) *RuntimeExecResult {
		t.Helper()
		sess := task.SessionID
		res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, SessionID: &sess, TaskID: &taskID, Actor: &user,
			Command: append([]string{"/bin/helper"}, args...), WorkDir: wd, Env: env, Timeout: 20 * time.Second})
		if err != nil {
			if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
				t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
			}
			t.Fatalf("ExecRuntime(%v): %v", args, err)
		}
		return res
	}
	out := func(r *RuntimeExecResult) string { return r.StdoutHead + r.StdoutTail }

	// 1) 当前目录 = 草稿区；环境变量
	require.Contains(t, out(run("cwd")), "cwd="+wd)
	require.Contains(t, out(run("env", "WORK")), "WORK="+wd)
	require.Contains(t, out(run("env", "OUTPUTS")), "OUTPUTS=/mnt/workspace/outputs")
	require.Contains(t, out(run("env", "UPLOADS")), "UPLOADS=/mnt/workspace/uploads")

	// 2) 相对路径写进草稿区（沙箱用户可写），不落工作区根目录
	r := run("write", "汇总.csv", "a,b\n1,2\n")
	require.Equal(t, 0, r.ExitCode, out(r))
	ws := filepath.Join(settings.UsersDir, user.String(), "workspace")
	draft := filepath.Join(ws, ".zeokeel", "work", task.ConversationID.String(), "汇总.csv")
	data, err := os.ReadFile(draft)
	require.NoError(t, err)
	require.Equal(t, "a,b\n1,2\n", string(data))
	_, err = os.Stat(filepath.Join(ws, "汇总.csv"))
	require.True(t, os.IsNotExist(err), "过程文件不应落在工作区根目录")
	// $OUTPUTS 可写
	r = run("write", "/mnt/workspace/outputs/说明.md", "# 说明")
	require.Equal(t, 0, r.ExitCode, out(r))
	fi, err := os.Stat(filepath.Join(ws, "outputs", "说明.md"))
	require.NoError(t, err)
	require.Equal(t, uint32(uidBase), fi.Sys().(*syscall.Stat_t).Uid, "沙箱写出的文件属主为会话 uid")

	// 3) present_files：移动到 outputs/，沙箱内按新路径可读
	extra := map[string]any{}
	po := e.svc.runAgentPresentFiles(ctx, task, agentToolCall{ID: "p1", Name: AgentToolPresentFiles, Input: []byte(`{"paths":["汇总.csv"]}`)}, ws, extra)
	require.False(t, po.IsError, string(po.Raw))
	require.Contains(t, string(po.Raw), "/mnt/workspace/outputs/汇总.csv")
	_, err = os.Stat(draft)
	require.True(t, os.IsNotExist(err), "移动而不是复制")
	r = run("read", "/mnt/workspace/outputs/汇总.csv")
	require.Contains(t, out(r), "1,2")
	list := e.mustInvoke(t, principal(user), "platform.assistant.file.list", nil)
	require.Contains(t, itemPaths(fileItems(t, list)), "outputs/汇总.csv")
	for _, p := range itemPaths(fileItems(t, list)) {
		require.False(t, strings.HasPrefix(p, ".zeokeel"), "草稿区与归档区不出现在我的文件里：%s", p)
	}

	// 4) 长输出：完整输出落在任务归档区，沙箱内可按给出的路径读取
	r = run("emit")
	require.NotEmpty(t, r.StdoutFile)
	require.True(t, strings.HasPrefix(r.StdoutFile, ".zeokeel/runs/"+taskID.String()+"/"), r.StdoutFile)
	rr := run("read", "/mnt/workspace/"+r.StdoutFile)
	require.Contains(t, out(rr), "ABCDEFG")

	// 5) 到期清理：对话闲置超过保留期 → 草稿区删除；归档超过保留期 → 删除；交付物保留
	scratch := filepath.Join(ws, ".zeokeel", "work", task.ConversationID.String())
	runs := filepath.Join(ws, ".zeokeel", "runs", taskID.String())
	res, err := e.svc.cleanupAgentAreas(ctx)
	require.NoError(t, err)
	require.Zero(t, res.Scratch, "活跃对话的草稿区不清理")
	_, err = os.Stat(scratch)
	require.NoError(t, err)

	old := time.Now().Add(-40 * 24 * time.Hour)
	e.exec(t, `UPDATE platform.assistant_conversation SET updated_at = $2 WHERE id = $1`, task.ConversationID, old)
	e.exec(t, `UPDATE platform.agent_task SET updated_at = $2 WHERE conversation_id = $1`, task.ConversationID, old)
	for _, dir := range []string{scratch, runs} {
		require.NoError(t, filepath.Walk(dir, func(p string, _ os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, old, old)
		}))
	}
	res, err = e.svc.cleanupAgentAreas(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Scratch)
	require.Equal(t, 1, res.Runs)
	for _, dir := range []string{scratch, runs} {
		_, err = os.Stat(dir)
		require.True(t, os.IsNotExist(err), dir)
	}
	_, err = os.Stat(filepath.Join(ws, "outputs", "汇总.csv"))
	require.NoError(t, err, "交付物不受清理影响")
	// 清理后再执行：草稿区自动重建
	wd2, env2 := e.svc.AgentShellEnv(ctx, task)
	require.Equal(t, wd, wd2)
	require.Equal(t, env, env2)
	require.Contains(t, out(run("cwd")), "cwd="+wd)
}
