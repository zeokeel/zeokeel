package platform

import (
	_ "embed"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 工作区整理（第 21.11.1 节，ADR-477）：platform.assistant.file.mkdir / rename / move（仅界面、仅本人、幂等、审计）。
//
// 一致性：文件系统操作在事务回调里执行一次（事务重试不重复执行），随后在同一事务里把历史版本（agent_file_version）
// 与来源记录（agent_file_origin）的路径改为新路径；事务失败时把文件系统操作撤回（移回原处 / 删掉新建的空目录）。
// 路径防越界沿用工作区根 os.Root + 逐段 Lstat 拒绝符号链接；隐藏路径（任何段以 . 开头）不能作为来源或目标。
// 不覆盖：文件用硬链接 + 删除原名（目标已存在时失败）；文件夹先检查目标不存在再 Rename。

const (
	assistantFileMkdirID  = "platform.assistant.file.mkdir"
	assistantFileRenameID = "platform.assistant.file.rename"
	assistantFileMoveID   = "platform.assistant.file.move"
)

//go:embed agent_files_organize.sql
var assistantOrganizeSQLText string

var assistantOrganizeSQL = parseNamedSQL(assistantOrganizeSQLText)

func assistantOrganizeQ(name string) string {
	return namedQ(assistantOrganizeSQL, "agent_files_organize.sql", name)
}

func (s *Service) assistantFileOrganizeSpecs() []contract.CapabilitySpec {
	pathIn := prop("path", `{"type":"string","minLength":1,"maxLength":1024,"description":"相对工作区的路径（/ 分隔）"}`)
	moved := outSchema(`"path":{"type":"string"},"from":{"type":"string"},"kind":{"type":"string","enum":["file","dir"]}`, "path", "from", "kind")

	mkdir := mutationSpec(assistantFileMkdirID, "新建工作区文件夹",
		"在本人工作区中新建文件夹（中间各级不存在时一起创建；已存在时 created=false）。助理电脑未启用时不可用。",
		contract.RiskLow, false, pathIn,
		outSchema(`"path":{"type":"string"},"created":{"type":"boolean"}`, "path", "created"),
		[]string{"path"}, s.assistantFileMkdir,
		ex("新建文件夹", `{"path":"reports/2026"}`, ""))
	uiOnly(&mkdir)
	mkdir.Scopes = []string{"platform:write"}

	rename := mutationSpec(assistantFileRenameID, "重命名工作区文件",
		"重命名本人工作区中的文件或文件夹（只改名称，不改所在文件夹）；同一文件夹中已有同名项时报冲突，不覆盖。"+
			"历史版本跟随新名称。助理电脑未启用时不可用。",
		contract.RiskLow, false,
		pathIn+","+prop("name", `{"type":"string","minLength":1,"maxLength":200,"description":"新名称（不含目录）"}`),
		moved, []string{"path", "name"}, s.assistantFileRename,
		ex("重命名报告", `{"path":"`+assistantFileExampleRename+`","name":"周报-终稿.md"}`, ""))
	uiOnly(&rename)
	rename.Scopes = []string{"platform:write"}

	move := mutationSpec(assistantFileMoveID, "移动工作区文件",
		"把本人工作区中的文件或文件夹移动到另一个已存在的文件夹（dir 为空表示工作区根）；目标文件夹中已有同名项时报冲突，不覆盖；"+
			"不能把文件夹移到它自己里面。历史版本跟随新位置。助理电脑未启用时不可用。",
		contract.RiskLow, false,
		pathIn+","+prop("dir", `{"type":"string","maxLength":1024,"description":"目标文件夹（相对工作区，空字符串为工作区根）"}`),
		moved, []string{"path", "dir"}, s.assistantFileMove,
		ex("移动到报告文件夹", `{"path":"`+assistantFileExampleMove+`","dir":"reports"}`, ""))
	uiOnly(&move)
	move.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{mkdir, rename, move}
}

const (
	assistantFileExampleRename = "reports/周报.md"
	assistantFileExampleMove   = "uploads/待整理.txt"
)

// ---- 文件系统操作 ----

// mkdirWorkspace 逐级创建目录（0700，属主对齐工作区），返回本次新建的目录（由浅到深）。
func mkdirWorkspace(ctx context.Context, dir, rel string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensureWorkspaceDir(dir); err != nil {
		return nil, err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	var created []string
	segs := strings.Split(rel, "/")
	for i := range segs {
		cur := strings.Join(segs[:i+1], "/")
		fi, err := root.Lstat(cur)
		if err == nil {
			if !fi.IsDir() {
				return created, validation("path", reasonInvalid, "路径中有同名文件，不能新建文件夹")
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return created, validation("path", reasonInvalid, "路径不可用")
		}
		if err := root.Mkdir(cur, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return created, fmt.Errorf("新建文件夹: %w", err)
		}
		created = append(created, cur)
		if err := root.Chmod(cur, 0o700); err != nil {
			return created, fmt.Errorf("设置文件夹权限: %w", err)
		}
		if uid >= 0 {
			if err := root.Lchown(cur, uid, gid); err != nil {
				return created, fmt.Errorf("设置文件夹属主: %w", err)
			}
		}
	}
	return created, nil
}

// removeCreatedDirs 撤回 mkdirWorkspace 新建的目录（由深到浅，只删空目录）。
func removeCreatedDirs(dir string, created []string) {
	if len(created) == 0 {
		return
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	for i := len(created) - 1; i >= 0; i-- {
		_ = root.Remove(created[i])
	}
}

// workspaceEntryKind 返回工作区中一项的类型（file / dir）；符号链接、特殊文件、不存在按 not_found。
func workspaceEntryKind(root *os.Root, rel string) (string, error) {
	fi, err := agentLstatChain(root, rel)
	if err != nil {
		var fe *agentFileError
		if errors.Is(err, fs.ErrNotExist) || errors.As(err, &fe) {
			return "", errFileNotFound()
		}
		return "", err
	}
	switch {
	case fi.IsDir():
		return "dir", nil
	case fi.Mode().IsRegular():
		return "file", nil
	}
	return "", errFileNotFound()
}

// moveWorkspaceEntry 把 from 移到 to（不覆盖）；to 的父目录必须是工作区内已存在的真实目录。返回类型 file / dir。
func moveWorkspaceEntry(ctx context.Context, dir, from, to, field string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return "", errFileNotFound()
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	kind, err := workspaceEntryKind(root, from)
	if err != nil {
		return "", err
	}
	if parent := path.Dir(to); parent != "." {
		fi, err := agentLstatChain(root, parent)
		if err != nil || !fi.IsDir() {
			return "", validation(field, reasonInvalid, "目标文件夹不存在")
		}
	}
	if kind == "dir" && strings.HasPrefix(to+"/", from+"/") {
		return "", validation(field, reasonInvalid, "不能把文件夹移到它自己里面")
	}
	conflict := func() error {
		return contract.Errorf(contract.CodeConflict, "目标位置已有同名的文件或文件夹：%s", path.Base(to))
	}
	if _, err := root.Lstat(to); err == nil {
		return "", conflict()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("检查目标位置: %w", err)
	}
	if kind == "file" {
		if err := root.Link(from, to); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return "", conflict()
			}
			return "", fmt.Errorf("移动文件: %w", err)
		}
		if err := root.Remove(from); err != nil {
			_ = root.Remove(to)
			return "", fmt.Errorf("移动文件: %w", err)
		}
		return kind, nil
	}
	if err := root.Rename(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", conflict()
		}
		return "", fmt.Errorf("移动文件夹: %w", err)
	}
	return kind, nil
}

// ---- 能力 ----

func (s *Service) assistantFileMkdir(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	rel, err := cleanWorkspaceRel("path", in.Path, true)
	if err != nil {
		return nil, err
	}
	if err := validateOrganizePath("path", rel); err != nil {
		return nil, err
	}
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, true)
	if err != nil {
		return nil, err
	}
	done := false
	var created []string
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if !done {
			created, err = mkdirWorkspace(ctx, dir, rel)
			if err != nil {
				return nil, err
			}
			done = true
		}
		args, _ := json.Marshal(map[string]any{"path": rel})
		return &outcome{Value: map[string]any{"path": rel, "created": len(created) > 0}, AuditArgs: args}, nil
	})
	if err != nil {
		removeCreatedDirs(dir, created)
		return nil, err
	}
	return res, nil
}

// validateOrganizePath 校验路径深度与每段名称（与上传文件名同一规则）。
func validateOrganizePath(field, rel string) error {
	segs := strings.Split(rel, "/")
	if len(segs) > workspaceListMaxDepth {
		return validation(field, reasonInvalid, fmt.Sprintf("文件夹层级不能超过 %d 层", workspaceListMaxDepth))
	}
	for _, seg := range segs {
		if err := validateUploadName(seg); err != nil {
			return validation(field, reasonInvalid, "名称不合法："+contract.AsError(err).Message)
		}
	}
	return nil
}

func (s *Service) assistantFileRename(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	from, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	if err := validateUploadName(in.Name); err != nil {
		return nil, err
	}
	to := in.Name
	if p := path.Dir(from); p != "." {
		to = p + "/" + in.Name
	}
	return s.organizeMove(ctx, c, from, to, "name")
}

func (s *Service) assistantFileMove(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	from, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	to := path.Base(from)
	if in.Dir != "" {
		d, err := cleanWorkspaceRel("dir", in.Dir, true)
		if err != nil {
			return nil, err
		}
		to = d + "/" + to
	}
	if err := validateOrganizePath("dir", to); err != nil {
		return nil, err
	}
	return s.organizeMove(ctx, c, from, to, "dir")
}

// organizeMove 是重命名与移动的共同流程：事务内移动一次并改写版本 / 来源路径，事务失败时移回。
func (s *Service) organizeMove(ctx context.Context, c *contract.Call, from, to, field string) (*contract.Result, error) {
	if from == to {
		return nil, validation(field, reasonInvalid, "新位置与原位置相同")
	}
	me := c.Principal.UserID
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, true)
	if err != nil {
		return nil, err
	}
	kind := ""
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if kind == "" {
			var pending bool
			if err := tx.QueryRow(ctx, assistantOrganizeQ("organize_cleanup_pending"), me, from, workspaceCleanupMaxTry).Scan(&pending); err != nil {
				return nil, fmt.Errorf("检查待删除文件: %w", err)
			}
			if pending {
				if root, rerr := openWorkspaceRoot(dir); rerr == nil {
					k, _ := workspaceEntryKind(root, from)
					_ = root.Close()
					if k == "dir" {
						return nil, contract.Errorf(contract.CodeConflict, "文件夹中有正在删除的文件，请稍后再试")
					}
				}
				return nil, errFileNotFound()
			}
			k, err := moveWorkspaceEntry(ctx, dir, from, to, field)
			if err != nil {
				return nil, err
			}
			kind = k
		}
		if _, err := tx.Exec(ctx, assistantOrganizeQ("organize_version_move"), me, from, to); err != nil {
			return nil, fmt.Errorf("更新历史版本路径: %w", err)
		}
		if _, err := tx.Exec(ctx, assistantOrganizeQ("organize_origin_clear_target"), me, to); err != nil {
			return nil, fmt.Errorf("清理目标位置的来源记录: %w", err)
		}
		if _, err := tx.Exec(ctx, assistantOrganizeQ("organize_origin_move"), me, from, to, s.d.Now()); err != nil {
			return nil, fmt.Errorf("更新来源记录路径: %w", err)
		}
		if _, err := tx.Exec(ctx, assistantOrganizeQ("organize_artifacts_move"), me, from, to); err != nil {
			return nil, fmt.Errorf("更新任务产物路径: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"path": from, "to": to})
		return &outcome{Value: map[string]any{"path": to, "from": from, "kind": kind}, AuditArgs: args}, nil
	})
	if err != nil {
		if kind != "" { // 已移动但事务失败：移回原处
			if _, rerr := moveWorkspaceEntry(context.WithoutCancel(ctx), dir, to, from, field); rerr != nil && s.d.Logger != nil {
				s.d.Logger.WarnContext(ctx, "撤回工作区移动失败", "user", me, "from", from, "to", to, "err", rerr)
			}
		}
		return nil, err
	}
	return res, nil
}
