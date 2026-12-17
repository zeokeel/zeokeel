package platform

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// ADR-297（ADR-360 修订）：任务里的沙箱命令完整输出由沙箱落到工作区之外的暂存目录；超过摘要（8KB）的那一路复制到工作区
// 归档区 .zeokeel/runs/<任务 ID>/<执行 ID>.log（员工的文件列表与产物扫描都跳过），结果里给出路径；未超过的不落工作区；临时目录随即删除。
func TestRuntimeExecFullOutputToWorkspace(t *testing.T) {
	users := t.TempDir()
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) { st.UsersDir = users })
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-fullout"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)

	// 中段带唯一标记：摘要（head/tail）里看不到，完整文件里必须有。
	full := bytes.Repeat([]byte("前段输出行\n"), 3000)
	full = append(full, []byte("MIDDLE-MARKER-42\n")...)
	full = append(full, bytes.Repeat([]byte("后段输出行\n"), 3000)...)
	var outDir string
	eng.setExec(func(_ context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		outDir = req.OutputDir
		if outDir != "" {
			require.NoError(t, os.MkdirAll(outDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(outDir, "stdout"), full, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(outDir, "stderr"), []byte("warn\n"), 0o600))
		}
		return &sandbox.ExecResult{ExitCode: 0, StdoutHead: full[:8192], StdoutTail: full[len(full)-8192:], StdoutBytes: int64(len(full)),
			StderrHead: []byte("warn\n"), StderrTail: []byte("warn\n"), StderrBytes: 5}, nil
	})
	res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"bash", "-lc", "make"}})
	require.NoError(t, err)

	require.NotEmpty(t, outDir, "任务命令应设置完整输出目录")
	require.True(t, strings.HasPrefix(outDir, filepath.Join(users, sandbox.StagingDirName)+"/"), "输出目录应在工作区之外的暂存目录：%s", outDir)
	_, statErr := os.Stat(outDir)
	require.True(t, os.IsNotExist(statErr), "临时输出目录应删除")

	want := ".zeokeel/runs/" + task.String() + "/" + res.ExecID.String() + ".log"
	require.Equal(t, want, res.StdoutFile)
	require.Empty(t, res.StderrFile, "未超过摘要的 stderr 不落工作区")
	ws := filepath.Join(users, user.String(), "workspace")
	got, err := os.ReadFile(filepath.Join(ws, want))
	require.NoError(t, err)
	require.True(t, bytes.Contains(got, []byte("MIDDLE-MARKER-42")), "工作区文件应含完整输出（含中段）")
	require.Equal(t, len(full), len(got))

	// 小输出：不设文件
	eng.setExec(func(_ context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		if req.OutputDir != "" {
			require.NoError(t, os.MkdirAll(req.OutputDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(req.OutputDir, "stdout"), []byte("ok\n"), 0o600))
		}
		return &sandbox.ExecResult{ExitCode: 0, StdoutHead: []byte("ok\n"), StdoutTail: []byte("ok\n"), StdoutBytes: 3}, nil
	})
	small, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"true"}})
	require.NoError(t, err)
	require.Empty(t, small.StdoutFile)
	_, statErr = os.Stat(filepath.Join(ws, ".zeokeel", "runs", task.String(), small.ExecID.String()+".log"))
	require.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(ws, "outputs"))
	require.True(t, os.IsNotExist(statErr), "机器产物不再写进员工可见的 outputs/")
}

// 完整输出超过 20MB：只保留前 20MB 并在文件末尾写明。
func TestCopyFullOutputCapped(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "stdout")
	big := bytes.Repeat([]byte("x"), 300)
	require.NoError(t, os.WriteFile(src, big, 0o600))
	ws := filepath.Join(dir, "ws")
	rel, err := copyExecOutputToWorkspace(context.Background(), ws, src, ".zeokeel/runs/t/a.log", 100)
	require.NoError(t, err)
	require.Equal(t, ".zeokeel/runs/t/a.log", rel)
	got, err := os.ReadFile(filepath.Join(ws, rel))
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(got, big[:100]))
	require.Contains(t, string(got), "已截断")
}
