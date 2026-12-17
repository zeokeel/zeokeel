package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// 工作区整理（方案 A，ADR-359～362）：草稿区 .zeokeel/work/<对话>/、归档区 .zeokeel/runs/<任务>/、交付区 outputs/。

func TestAgentAreaPaths(t *testing.T) {
	conv := uuid.MustParse("0193a5c0-0000-7000-8000-000000000001")
	task := uuid.MustParse("0193a5c0-0000-7000-8000-000000000002")
	require.Equal(t, ".zeokeel/work/"+conv.String(), agentScratchRel(conv))
	require.Equal(t, ".zeokeel/runs/"+task.String(), agentRunsRel(task))
	require.Equal(t, "/mnt/workspace/.zeokeel/work/"+conv.String(), agentDisplayPath(agentScratchRel(conv)))
}

func writeWS(t *testing.T, ws, rel, content string) {
	t.Helper()
	p := filepath.Join(ws, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func TestEnsureWorkspaceSubdirs(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, ensureWorkspaceSubdirs(ws, ".zeokeel/work/abc"))
	fi, err := os.Stat(filepath.Join(ws, ".zeokeel", "work", "abc"))
	require.NoError(t, err)
	require.True(t, fi.IsDir())
	// 幂等
	require.NoError(t, ensureWorkspaceSubdirs(ws, ".zeokeel/work/abc"))
	// 中间段是符号链接：拒绝（不跟随出工作区）
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(ws, "evil")))
	require.Error(t, ensureWorkspaceSubdirs(ws, "evil/x"))
	_, err = os.Stat(filepath.Join(outside, "x"))
	require.True(t, os.IsNotExist(err))
	// 越界路径拒绝
	require.Error(t, ensureWorkspaceSubdirs(ws, "../x"))
}

func TestClassifyTaskFile(t *testing.T) {
	cases := []struct {
		rel       string
		change    string
		presented bool
		want      string
	}{
		{"outputs/月报.xlsx", "created", false, FileRoleDeliverable},
		{"outputs/tmp.py", "created", false, FileRoleDeliverable}, // 交付区内一律算交付
		{"sum.txt", "created", true, FileRoleDeliverable},         // 显式提交
		{"uploads/报价单.xlsx", "modified", false, FileRoleEdited},
		{"报告/a.py", "modified", false, FileRoleEdited},
		{"分析报告.docx", "created", false, FileRoleDeliverable}, // 草稿区外新建的报告类文件：兜底算交付
		{"chart.png", "created", false, FileRoleDeliverable},
		{"tmp.py", "created", false, FileRoleProcess},
		{"sum.txt", "created", false, FileRoleProcess},
		{"data/raw.json", "created", false, FileRoleProcess},
		{"unknown.py", "", false, FileRoleEdited}, // 无法判断是否新建：不隐藏员工可能自己的文件
	}
	for _, c := range cases {
		require.Equal(t, c.want, classifyTaskFile(c.rel, c.change, c.presented), c.rel)
	}
}

func TestPresentWorkspaceFileMovesDraft(t *testing.T) {
	ws := t.TempDir()
	conv := uuid.New()
	draft := agentScratchRel(conv) + "/月度汇总.xlsx"
	writeWS(t, ws, draft, "v1")
	p, err := presentWorkspaceFile(context.Background(), ws, draft)
	require.NoError(t, err)
	require.Equal(t, "outputs/月度汇总.xlsx", p.Path)
	require.True(t, p.Moved)
	require.Equal(t, draft, p.From)
	require.Equal(t, int64(2), p.Bytes)
	_, err = os.Stat(filepath.Join(ws, filepath.FromSlash(draft)))
	require.True(t, os.IsNotExist(err), "移动而不是复制：草稿区不留副本")

	// 同名：自动改名为「名称 (1)」，不覆盖已交付的文件
	writeWS(t, ws, draft, "v2")
	p2, err := presentWorkspaceFile(context.Background(), ws, draft)
	require.NoError(t, err)
	require.Equal(t, "outputs/月度汇总 (1).xlsx", p2.Path)
	got, _ := os.ReadFile(filepath.Join(ws, "outputs", "月度汇总.xlsx"))
	require.Equal(t, "v1", string(got))

	// 归档区（机器产物）也可以提交：同样移动到 outputs/
	writeWS(t, ws, ".zeokeel/runs/t1/web-a.txt", "page")
	p3, err := presentWorkspaceFile(context.Background(), ws, ".zeokeel/runs/t1/web-a.txt")
	require.NoError(t, err)
	require.Equal(t, "outputs/web-a.txt", p3.Path)
}

func TestPresentWorkspaceFileInPlace(t *testing.T) {
	ws := t.TempDir()
	writeWS(t, ws, "outputs/a.md", "x")
	writeWS(t, ws, "报告/b.docx", "y")
	for _, rel := range []string{"outputs/a.md", "报告/b.docx"} {
		p, err := presentWorkspaceFile(context.Background(), ws, rel)
		require.NoError(t, err)
		require.Equal(t, rel, p.Path)
		require.False(t, p.Moved)
	}
	// 不存在 / 目录 / 其他隐藏目录（.home）：拒绝
	_, err := presentWorkspaceFile(context.Background(), ws, "nope.md")
	require.Error(t, err)
	_, err = presentWorkspaceFile(context.Background(), ws, "报告")
	require.Error(t, err)
	writeWS(t, ws, ".home/.bashrc", "x")
	_, err = presentWorkspaceFile(context.Background(), ws, ".home/.bashrc")
	require.Error(t, err)
	// 符号链接：拒绝
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(ws, "outputs", "link.txt")))
	_, err = presentWorkspaceFile(context.Background(), ws, "outputs/link.txt")
	require.Error(t, err)
}

func TestMigrateLegacyOutputs(t *testing.T) {
	ws := t.TempDir()
	exec := uuid.New().String()
	writeWS(t, ws, "outputs/"+exec+".log", "log")
	writeWS(t, ws, "outputs/"+exec+".stderr.log", "err")
	writeWS(t, ws, "outputs/web-0193a5c0-call_1.txt", "page")
	writeWS(t, ws, "outputs/月报.xlsx", "keep")
	writeWS(t, ws, "outputs/build.log", "keep") // 不是平台命名：保留
	writeWS(t, ws, "sum.txt", "keep")           // 历史中间文件不自动移动
	moved, err := migrateLegacyOutputs(context.Background(), ws)
	require.NoError(t, err)
	require.Len(t, moved, 3)
	require.Equal(t, agentLegacyRunsRel+"/"+exec+".log", moved["outputs/"+exec+".log"])
	for _, rel := range []string{"outputs/月报.xlsx", "outputs/build.log", "sum.txt", agentLegacyRunsRel + "/" + exec + ".stderr.log", agentLegacyRunsRel + "/web-0193a5c0-call_1.txt"} {
		_, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel)))
		require.NoError(t, err, rel)
	}
	// 幂等：再跑一次无动作
	moved, err = migrateLegacyOutputs(context.Background(), ws)
	require.NoError(t, err)
	require.Empty(t, moved)
	// 没有 outputs/：无动作
	moved, err = migrateLegacyOutputs(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.Empty(t, moved)
}

func setMtime(t *testing.T, p string, at time.Time) {
	t.Helper()
	require.NoError(t, os.Chtimes(p, at, at))
}

func TestSweepAgentRuns(t *testing.T) {
	ws := t.TempDir()
	now := time.Now()
	writeWS(t, ws, ".zeokeel/runs/old/a.log", "x")
	writeWS(t, ws, ".zeokeel/runs/new/a.log", "x")
	writeWS(t, ws, ".zeokeel/runs/mixed/old.log", "x")
	writeWS(t, ws, ".zeokeel/runs/mixed/new.log", "x")
	old := now.Add(-31 * 24 * time.Hour)
	setMtime(t, filepath.Join(ws, ".zeokeel/runs/old/a.log"), old)
	setMtime(t, filepath.Join(ws, ".zeokeel/runs/old"), old)
	setMtime(t, filepath.Join(ws, ".zeokeel/runs/mixed/old.log"), old)
	setMtime(t, filepath.Join(ws, ".zeokeel/runs/mixed"), old)
	n, err := sweepAgentRuns(context.Background(), ws, now, 30*24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/runs/old"))
	require.True(t, os.IsNotExist(err))
	// 目录里还有新文件：按最新文件时间算，保留
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/runs/mixed/new.log"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/runs/new/a.log"))
	require.NoError(t, err)
	// 没有 .zeokeel：无动作
	n, err = sweepAgentRuns(context.Background(), t.TempDir(), now, time.Hour)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestSweepAgentScratch(t *testing.T) {
	ws := t.TempDir()
	now := time.Now()
	active, idle, gone := uuid.New(), uuid.New(), uuid.New()
	for _, c := range []uuid.UUID{active, idle, gone} {
		writeWS(t, ws, agentScratchRel(c)+"/tmp.py", "x")
		old := now.Add(-30 * 24 * time.Hour)
		setMtime(t, filepath.Join(ws, filepath.FromSlash(agentScratchRel(c)), "tmp.py"), old)
		setMtime(t, filepath.Join(ws, filepath.FromSlash(agentScratchRel(c))), old)
	}
	writeWS(t, ws, ".zeokeel/work/not-a-uuid/x", "x") // 非对话目录：不动
	last := map[uuid.UUID]time.Time{active: now.Add(-time.Hour), idle: now.Add(-8 * 24 * time.Hour)}
	lookup := func(ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
		out := map[uuid.UUID]time.Time{}
		for _, id := range ids {
			if at, ok := last[id]; ok {
				out[id] = at
			}
		}
		return out, nil
	}
	n, err := sweepAgentScratch(context.Background(), ws, now, 7*24*time.Hour, lookup)
	require.NoError(t, err)
	require.Equal(t, 2, n, "闲置超期与已删除对话的草稿区都清理")
	_, err = os.Stat(filepath.Join(ws, filepath.FromSlash(agentScratchRel(active)), "tmp.py"))
	require.NoError(t, err)
	for _, c := range []uuid.UUID{idle, gone} {
		_, err = os.Stat(filepath.Join(ws, filepath.FromSlash(agentScratchRel(c))))
		require.True(t, os.IsNotExist(err))
	}
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/work/not-a-uuid/x"))
	require.NoError(t, err)

	// 刚建的草稿区（对话记录查不到活动但目录刚改过）：不清理
	fresh := uuid.New()
	writeWS(t, ws, agentScratchRel(fresh)+"/a", "x")
	last[fresh] = now.Add(-30 * 24 * time.Hour)
	n, err = sweepAgentScratch(context.Background(), ws, now, 7*24*time.Hour, lookup)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestAgentFilePromptConventions(t *testing.T) {
	for _, want := range []string{"$WORK", "outputs/", "present_files", "原地修改", ".zeokeel/runs"} {
		require.True(t, strings.Contains(agentFilePrompt, want), "【文件】段应约定：%s", want)
	}
}
