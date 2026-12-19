package platform

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// 工作区整理（方案 A，第 21.11.9 节，ADR-359～362）。员工工作区 /mnt/workspace 分为：
//
//	uploads/                  员工上传
//	outputs/                  交付区：助理交给员工的文件（present_files 提交，或任务期间写入）
//	<员工自建目录>/            员工自己的文件；助理按要求原地修改
//	.zeokeel/work/<对话 ID>/    草稿区：bash 默认工作目录（$WORK），中间脚本与临时数据；对话闲置 N 天（默认 7）后清理
//	.zeokeel/runs/<任务 ID>/    归档区：命令完整输出、网页全文等机器产物；保留 N 天（默认 30）
//
// .zeokeel 是隐藏目录：员工的文件列表、目录树、产物扫描与版本都跳过它；文件工具可按显式路径读取（ADR-312）。

const (
	agentAreaDir       = ".zeokeel"
	agentScratchRoot   = agentAreaDir + "/work"
	agentRunsRoot      = agentAreaDir + "/runs"
	agentLegacyRunsRel = agentRunsRoot + "/legacy"
	agentOutputsDir    = "outputs"
	agentUploadsDir    = "uploads"

	// AgentScratchRetention / AgentRunRetention 是草稿区与归档区的默认保留期（runtime.files.*_retention_days）。
	AgentScratchRetention = 7 * 24 * time.Hour
	AgentRunRetention     = 30 * 24 * time.Hour

	// 文件来源角色（agent_task.artifacts[].role 与 platform.agent_file_origin.role）。
	FileRoleDeliverable = "deliverable" // 交付：present_files 提交、写在 outputs/、或草稿区外新建的报告类文件
	FileRoleEdited      = "edited"      // 改动了员工已有的文件
	FileRoleProcess     = "process"     // 过程文件：任务期间在可见区新建、又不属于以上两类（"我的文件"默认隐藏）
)

// agentScratchRel 是对话草稿区（相对工作区）。
func agentScratchRel(conv uuid.UUID) string { return agentScratchRoot + "/" + conv.String() }

// agentRunsRel 是任务归档区（相对工作区）。
func agentRunsRel(task uuid.UUID) string { return agentRunsRoot + "/" + task.String() }

// ensureWorkspaceSubdirs 在工作区内逐段创建目录（已存在则跳过）；任何一段是符号链接或不是目录都拒绝。
// 新建目录的属主同工作区根（沙箱会话 uid 可读写）。
func ensureWorkspaceSubdirs(ws, rel string) error {
	c := path.Clean(rel)
	if rel == "" || c != rel || c == "." || strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") {
		return fmt.Errorf("工作区目录不合法：%q", rel)
	}
	if err := ensureWorkspaceDir(ws); err != nil {
		return err
	}
	root, err := openWorkspaceRoot(ws)
	if err != nil {
		return err
	}
	defer root.Close()
	uid, gid := workspaceRootOwner(root)
	segs := strings.Split(c, "/")
	for i := 1; i <= len(segs); i++ {
		cur := strings.Join(segs[:i], "/")
		fi, err := root.Lstat(cur)
		switch {
		case err == nil:
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return fmt.Errorf("工作区 %s 不是目录", cur)
			}
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("读取工作区目录 %s: %w", cur, err)
		}
		if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("创建工作区目录 %s: %w", cur, err)
		}
		if uid >= 0 && (uid != os.Geteuid() || gid != os.Getegid()) {
			if err := root.Lchown(cur, uid, gid); err != nil {
				return fmt.Errorf("设置工作区目录 %s 属主: %w", cur, err)
			}
		}
	}
	return nil
}

// workspaceRootOwner 返回工作区根的属主（读不到时 -1）。
func workspaceRootOwner(root *os.Root) (int, int) {
	if fi, err := root.Stat("."); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return int(st.Uid), int(st.Gid)
		}
	}
	return -1, -1
}

// agentReportExts 是草稿区外新建时兜底视为交付物的扩展名（报告、表格、演示、图片、压缩包）。
// bounded: 只读常量表，初始化后不再写入。
var agentReportExts = map[string]bool{
	".md": true, ".markdown": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
	".pdf": true, ".csv": true, ".html": true, ".htm": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".svg": true, ".zip": true,
}

// classifyTaskFile 给任务期间新增或修改的可见文件分类。change 为 created / modified / ""（无法判断创建时间）。
func classifyTaskFile(rel, change string, presented bool) string {
	switch {
	case presented, rel == agentOutputsDir || strings.HasPrefix(rel, agentOutputsDir+"/"):
		return FileRoleDeliverable
	case change != "created":
		// 修改了任务前就有的文件；判断不了时也按员工的文件处理（宁可多显示，不隐藏员工自己的文件）
		return FileRoleEdited
	case agentReportExts[strings.ToLower(path.Ext(rel))]:
		return FileRoleDeliverable
	}
	return FileRoleProcess
}

// agentPresented 是 present_files 的一项结果。
type agentPresented struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Moved bool   `json:"moved,omitempty"`
	From  string `json:"from,omitempty"`
}

// presentWorkspaceFile 把一个文件提交为交付物：在草稿区或归档区（.zeokeel/）时移动到 outputs/（同名自动改名为「名称 (n)」，
// 不覆盖）；已在员工可见位置时原地登记。只接受普通文件，任何一段是符号链接都拒绝。
func presentWorkspaceFile(ctx context.Context, ws, rel string) (agentPresented, error) {
	if err := ctx.Err(); err != nil {
		return agentPresented{}, err
	}
	root, err := agentOpenWorkspace(ws)
	if err != nil {
		return agentPresented{}, err
	}
	defer root.Close()
	fi, err := agentLstatChain(root, rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return agentPresented{}, agentFileErrf("not_found", "文件不存在：%s", agentDisplayPath(rel))
		}
		return agentPresented{}, err
	}
	if !fi.Mode().IsRegular() {
		return agentPresented{}, agentFileErrf("not_file", "只能提交文件（不能是目录）：%s", agentDisplayPath(rel))
	}
	inArea := strings.HasPrefix(rel, agentAreaDir+"/")
	if !inArea {
		for seg := range strings.SplitSeq(rel, "/") {
			if strings.HasPrefix(seg, ".") {
				return agentPresented{}, agentFileErrf("hidden", "不能提交隐藏目录里的文件：%s", agentDisplayPath(rel))
			}
		}
		return agentPresented{Path: rel, Name: path.Base(rel), Bytes: fi.Size()}, nil
	}
	if err := ensureWorkspaceSubdirs(ws, agentOutputsDir); err != nil {
		return agentPresented{}, err
	}
	target, err := moveNoClobber(root, rel, agentOutputsDir, path.Base(rel))
	if err != nil {
		return agentPresented{}, err
	}
	return agentPresented{Path: target, Name: path.Base(target), Bytes: fi.Size(), Moved: true, From: rel}, nil
}

// moveNoClobber 把 src 移到 dir/name；目标已存在时依次尝试「名称 (1)」「名称 (2)」…（硬链接 + 删除原文件，不覆盖；
// 文件系统不支持硬链接时退回 rename 前再检查一次）。返回最终相对路径。
func moveNoClobber(root *os.Root, src, dir, name string) (string, error) {
	for n := 0; n < 1000; n++ {
		cand := name
		if n > 0 {
			cand = uploadNameVariant(name, n)
		}
		target := dir + "/" + cand
		err := root.Link(src, target)
		switch {
		case err == nil:
			if rerr := root.Remove(src); rerr != nil {
				return "", fmt.Errorf("移除草稿区原文件: %w", rerr)
			}
			return target, nil
		case errors.Is(err, fs.ErrExist):
			continue
		case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EXDEV):
			if _, lerr := root.Lstat(target); lerr == nil {
				continue
			}
			if rerr := root.Rename(src, target); rerr != nil {
				return "", fmt.Errorf("移动文件: %w", rerr)
			}
			return target, nil
		default:
			return "", fmt.Errorf("移动文件: %w", err)
		}
	}
	return "", agentFileErrf("name_conflict", "outputs/ 里同名文件太多，请换个文件名")
}

// agentLegacyOutputRe 匹配旧版平台写在 outputs/ 里的机器产物：命令完整输出 <执行 ID>(.stderr).log（ADR-297）
// 与网页全文 web-<…>.txt（ADR-313；只含 ASCII 字母数字、-、_，不会误伤员工起的中文名）。
var agentLegacyOutputRe = regexp.MustCompile(`^(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(?:\.stderr)?\.log|web-[A-Za-z0-9_-]{1,100}\.txt)$`)

// migrateLegacyOutputs 把旧版写在 outputs/ 里的机器产物移动到 .zeokeel/runs/legacy/（幂等）；返回 旧路径→新路径。
// 历史中间文件不自动移动（按路径判断不了来源，员工可能在用）。
func migrateLegacyOutputs(ctx context.Context, ws string) (map[string]string, error) {
	moved := map[string]string{}
	root, err := openWorkspaceRoot(ws)
	if errors.Is(err, errWorkspaceMissing) {
		return moved, nil
	}
	if err != nil {
		return moved, err
	}
	defer root.Close()
	fi, err := root.Lstat(agentOutputsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return moved, nil
	}
	if err != nil {
		return moved, err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return moved, nil
	}
	ents, err := fs.ReadDir(root.FS(), agentOutputsDir)
	if err != nil {
		return moved, fmt.Errorf("读取 outputs 目录: %w", err)
	}
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return moved, err
		}
		if !e.Type().IsRegular() || !agentLegacyOutputRe.MatchString(e.Name()) {
			continue
		}
		if len(moved) == 0 {
			if err := ensureWorkspaceSubdirs(ws, agentLegacyRunsRel); err != nil {
				return moved, err
			}
		}
		src := agentOutputsDir + "/" + e.Name()
		dst, err := moveNoClobber(root, src, agentLegacyRunsRel, e.Name())
		if err != nil {
			return moved, err
		}
		moved[src] = dst
	}
	return moved, nil
}

// newestMtime 返回目录树中最新的修改时间（含目录本身；不跟随符号链接）。
func newestMtime(fsys fs.FS, dir string) time.Time {
	var newest time.Time
	_ = fs.WalkDir(fsys, dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest
}

// listAreaDirs 列出 .zeokeel/<sub>/ 下的子目录名（不存在时为空）。
func listAreaDirs(root *os.Root, sub string) ([]string, error) {
	fi, err := root.Lstat(sub)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, nil
	}
	ents, err := fs.ReadDir(root.FS(), sub)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", sub, err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// sweepAgentRuns 删除归档区中最新文件早于 now-retention 的任务目录；返回删除的目录数。
func sweepAgentRuns(ctx context.Context, ws string, now time.Time, retention time.Duration) (int, error) {
	root, err := openWorkspaceRoot(ws)
	if errors.Is(err, errWorkspaceMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	names, err := listAreaDirs(root, agentRunsRoot)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		rel := agentRunsRoot + "/" + name
		if now.Sub(newestMtime(root.FS(), rel)) < retention {
			continue
		}
		if err := root.RemoveAll(rel); err != nil {
			errs = append(errs, fmt.Errorf("清理归档目录 %s: %w", rel, err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// sweepAgentScratch 删除草稿区中对话已删除、或对话最后活动（与目录修改时间取较晚者）早于 now-retention 的目录。
// lastActive 按对话 ID 批量查询最后活动时间；查不到的对话视为已删除。
func sweepAgentScratch(ctx context.Context, ws string, now time.Time, retention time.Duration,
	lastActive func([]uuid.UUID) (map[uuid.UUID]time.Time, error)) (int, error) {
	root, err := openWorkspaceRoot(ws)
	if errors.Is(err, errWorkspaceMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	names, err := listAreaDirs(root, agentScratchRoot)
	if err != nil || len(names) == 0 {
		return 0, err
	}
	ids := make([]uuid.UUID, 0, len(names))
	for _, name := range names {
		if id, perr := uuid.Parse(name); perr == nil && id.String() == name {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	last, err := lastActive(ids)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		rel := agentScratchRoot + "/" + id.String()
		at, exists := last[id]
		if exists {
			if fi, err := root.Lstat(rel); err == nil && fi.ModTime().After(at) {
				at = fi.ModTime()
			}
			if now.Sub(at) < retention {
				continue
			}
		}
		if err := root.RemoveAll(rel); err != nil {
			errs = append(errs, fmt.Errorf("清理草稿区 %s: %w", rel, err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// cleanWorkspaceViewPath 校验只读查看（预览）的路径：在 cleanWorkspacePath 的基础上，额外允许任务归档区
// .zeokeel/runs/<任务>/<文件>（"查看完整输出"，ADR-360）；草稿区与其他隐藏目录仍按不存在处理。
func cleanWorkspaceViewPath(p string) (string, error) {
	if rest, ok := strings.CutPrefix(p, agentRunsRoot+"/"); ok && rest != "" {
		if _, err := cleanWorkspacePath(rest); err == nil {
			return p, nil
		}
		return "", errFileNotFound()
	}
	return cleanWorkspacePath(p)
}
