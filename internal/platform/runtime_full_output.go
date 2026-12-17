package platform

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 沙箱命令完整输出（第 20.3.12 节，ADR-297）。
//
// 任务里的命令由平台设置 sandbox.ExecRequest.OutputDir = <users_dir>/.staging/exec-out-<执行 ID>（工作区与 rootfs 之外，
// 沙箱内不可见），沙箱把完整 stdout/stderr 流式写入；命令结束后，超过回给模型的摘要（runtimeFullOutputThreshold）的那一路
// 复制到员工工作区的任务归档区 .zeokeel/runs/<任务 ID>/<执行 ID>.log（stderr 为 .stderr.log；ADR-360，隐藏目录：
// 员工的文件列表与产物扫描都跳过，保留 runtime.files.run_retention_days 天），临时目录随即删除。崩溃遗留的临时目录（exec-* 前缀）
// 由沙箱 CleanupStale 一并回收。

const (
	// runtimeFullOutputThreshold 是回给模型的单路输出摘要上限（cmd agentShell 的 8KB）；超过才落工作区。
	runtimeFullOutputThreshold = 8 * 1024
	// runtimeFullOutputMaxBytes 是单个完整输出文件上限（与工作区在线下载上限一致）。
	runtimeFullOutputMaxBytes = workspaceDownloadMaxBytes
	// RuntimeSandboxWorkDir 是沙箱内工作区挂载点（给模型的绝对路径前缀）。
	RuntimeSandboxWorkDir = sandbox.DefaultWorkDir
)

// runtimeExecOutputDir 返回本次执行的完整输出暂存目录。
func runtimeExecOutputDir(st RuntimeSettings, execID uuid.UUID) string {
	if st.UsersDir == "" {
		return ""
	}
	return filepath.Join(st.UsersDir, sandbox.StagingDirName, "exec-out-"+execID.String())
}

// collectRuntimeFullOutput 把超过摘要的输出复制到工作区并删除暂存目录；失败只返回告警文本（不影响命令结果）。
func (s *Service) collectRuntimeFullOutput(ctx context.Context, userID, taskID uuid.UUID, outDir string, execID uuid.UUID, res *sandbox.ExecResult) (stdoutRel, stderrRel string, warn string) {
	if outDir == "" {
		return "", "", ""
	}
	defer func() { _ = os.RemoveAll(outDir) }()
	if res == nil {
		return "", "", ""
	}
	if res.StdoutBytes <= runtimeFullOutputThreshold && res.StderrBytes <= runtimeFullOutputThreshold {
		return "", "", ""
	}
	ws, ok, err := s.assistantWorkspaceDir(userID)
	if err != nil || !ok {
		return "", "", ""
	}
	var warns []string
	copyOne := func(stream string, n int64, rel string) string {
		if n <= runtimeFullOutputThreshold {
			return ""
		}
		src := filepath.Join(outDir, stream)
		if _, err := os.Lstat(src); err != nil {
			return "" // 沙箱未能落盘（例如打开失败已降级为告警）
		}
		out, err := copyExecOutputToWorkspace(ctx, ws, src, rel, runtimeFullOutputMaxBytes)
		if err != nil {
			warns = append(warns, "完整输出保存到工作区失败："+truncateRuntimeText(err.Error(), 160))
			return ""
		}
		return out
	}
	base := agentRunsRel(taskID) + "/" + execID.String()
	stdoutRel = copyOne("stdout", res.StdoutBytes, base+".log")
	stderrRel = copyOne("stderr", res.StderrBytes, base+".stderr.log")
	return stdoutRel, stderrRel, strings.Join(warns, "；")
}

// copyExecOutputToWorkspace 把宿主文件 src 复制到工作区 rel（不跟随符号链接、新建文件不覆盖已有文件），超过 max 字节截断并注明；
// 新建的目录与文件属主同工作区根（沙箱会话 uid 可读写、可删除）。
func copyExecOutputToWorkspace(ctx context.Context, ws, src, rel string, max int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("打开完整输出: %w", err)
	}
	defer in.Close()
	if err := ensureWorkspaceDir(ws); err != nil {
		return "", err
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		return "", err
	}
	defer root.Close()
	uid, gid := -1, -1
	if fi, err := root.Stat("."); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	chown := func(p string) error {
		if uid < 0 || (uid == os.Geteuid() && gid == os.Getegid()) {
			return nil
		}
		return root.Lchown(p, uid, gid)
	}
	if err := ensureWorkspaceSubdirs(ws, path.Dir(rel)); err != nil {
		return "", err
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return "", fmt.Errorf("创建完整输出文件: %w", err)
	}
	n, cerr := io.Copy(f, io.LimitReader(in, max))
	if cerr == nil {
		var probe [1]byte
		if k, _ := in.Read(probe[:]); k > 0 {
			size := fmt.Sprintf("%d 字节", max)
			if max >= 1<<20 {
				size = fmt.Sprintf("%d MB", max>>20)
			}
			_, cerr = fmt.Fprintf(f, "\n…（输出超过 %s，后面的内容已截断）\n", size)
		}
	}
	if cerr2 := f.Close(); cerr == nil {
		cerr = cerr2
	}
	if cerr != nil {
		_ = root.Remove(rel)
		return "", fmt.Errorf("写入完整输出（已写 %d 字节）: %w", n, cerr)
	}
	if err := chown(rel); err != nil {
		_ = root.Remove(rel)
		return "", fmt.Errorf("设置完整输出属主: %w", err)
	}
	return rel, nil
}
