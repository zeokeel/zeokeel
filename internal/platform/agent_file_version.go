package platform

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"golang.org/x/sys/unix"
)

// 工作区报告类文件的历史版本（第 21.11.8 节，ADR-349）：内容复制在工作区隐藏目录 .zeokeel-versions/<版本 ID>，
// 索引在 platform.agent_file_version。与最近一个版本内容相同则不重复保存；每个文件最多保留 fileVersionKeep 个。

const (
	fileVersionDir      = ".zeokeel-versions"
	fileVersionKeep     = 20
	fileVersionMaxBytes = 20 << 20

	FileVersionAIWrite    = "ai_write"
	FileVersionBeforeEdit = "before_edit"
	FileVersionTask       = "task"
	FileVersionRestore    = "restore"
	FileVersionExport     = "export"
)

//go:embed agent_file_version.sql
var fileVersionSQLText string

var fileVersionSQL = parseNamedSQL(fileVersionSQLText)

func fileVersionQ(name string) string { return namedQ(fileVersionSQL, "agent_file_version.sql", name) }

// bounded: 只读常量表，初始化后不再写入。
var fileVersionExts = map[string]bool{
	".md": true, ".markdown": true, ".txt": true, ".csv": true, ".tsv": true, ".json": true, ".yaml": true, ".yml": true,
	".html": true, ".htm": true, ".xml": true, ".docx": true, ".xlsx": true, ".pptx": true, ".pdf": true,
}

// fileVersionEligible 报告是否为保留版本的报告类文件（≤ 20 MB；outputs/ 交付区保留版本，隐藏目录——含 .zeokeel/ 下的草稿与过程归档——不保留）。
func fileVersionEligible(rel string, size int64) bool {
	if size > fileVersionMaxBytes || rel == "" {
		return false
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return fileVersionExts[strings.ToLower(path.Ext(rel))]
}

// fileVersion 是一个历史版本。
type fileVersion struct {
	ID        uuid.UUID  `json:"id"`
	Path      string     `json:"-"`
	SHA256    string     `json:"sha256"`
	Bytes     int64      `json:"bytes"`
	Source    string     `json:"source"`
	TaskID    *uuid.UUID `json:"taskId,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	Current   bool       `json:"current"`
}

func scanFileVersion(r pgx.Row) (fileVersion, error) {
	var v fileVersion
	err := r.Scan(&v.ID, &v.Path, &v.SHA256, &v.Bytes, &v.Source, &v.TaskID, &v.CreatedAt)
	return v, err
}

func fileVersionBlob(id uuid.UUID) string { return fileVersionDir + "/" + id.String() }

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// readWorkspaceForVersion 读取当前文件内容；不存在或不符合条件时返回 nil。
func readWorkspaceForVersion(ctx context.Context, dir, rel string) ([]byte, error) {
	f, data, err := readWorkspaceFile(ctx, dir, rel, fileVersionMaxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, nil // 不存在、是目录或过大：不留版本
	}
	if !fileVersionEligible(f.Path, f.Bytes) {
		return nil, nil
	}
	return data, nil
}

// captureFileVersion 保存工作区文件的当前内容为一个版本（尽力而为的调用方可忽略错误）。返回是否新增。
func (s *Service) captureFileVersion(ctx context.Context, userID uuid.UUID, dir, rel, source string, taskID *uuid.UUID) (bool, error) {
	data, err := readWorkspaceForVersion(ctx, dir, rel)
	if err != nil || data == nil {
		return false, err
	}
	return s.captureFileVersionData(ctx, userID, dir, rel, data, source, taskID)
}

// captureFileVersionData 把 data 存为 rel 的一个版本（与最近版本内容相同则跳过）。
func (s *Service) captureFileVersionData(ctx context.Context, userID uuid.UUID, dir, rel string, data []byte, source string, taskID *uuid.UUID) (bool, error) {
	if !fileVersionEligible(rel, int64(len(data))) {
		return false, nil
	}
	sum := sha256Hex(data)
	var latest string
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, fileVersionQ("version_latest_sha"), userID, rel).Scan(&latest)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}); err != nil {
		return false, fmt.Errorf("读取文件版本: %w", err)
	}
	if latest == sum {
		return false, nil
	}
	id := uuid.Must(uuid.NewV7())
	if err := writeVersionBlob(ctx, dir, id, data); err != nil {
		return false, err
	}
	var pruned []uuid.UUID
	if err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fileVersionQ("version_insert"), id, userID, rel, sum, int64(len(data)), source, taskID, s.d.Now().UTC()); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, fileVersionQ("version_prune"), userID, rel, fileVersionKeep)
		if err != nil {
			return err
		}
		pruned, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		removeVersionBlob(dir, id)
		return false, fmt.Errorf("保存文件版本: %w", err)
	}
	for _, p := range pruned {
		removeVersionBlob(dir, p)
	}
	return true, nil
}

func writeVersionBlob(ctx context.Context, dir string, id uuid.UUID, data []byte) error {
	if err := ensureWorkspaceDir(dir); err != nil {
		return err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	if err := agentEnsureDirs(root, fileVersionDir, uid, gid); err != nil {
		return err
	}
	if _, err := agentAtomicWrite(ctx, root, fileVersionBlob(id), data, 0o600); err != nil {
		return err
	}
	return nil
}

func removeVersionBlob(dir string, id uuid.UUID) {
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(fileVersionBlob(id))
}

// openVersionBlob 打开版本内容（只读，拒绝符号链接）。
func openVersionBlob(dir string, id uuid.UUID) (*os.File, fs.FileInfo, error) {
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return nil, nil, errFileNotFound()
	}
	defer root.Close()
	if fi, err := root.Lstat(fileVersionDir); err != nil || !fi.IsDir() {
		return nil, nil, errFileNotFound()
	}
	f, err := root.OpenFile(fileVersionBlob(id), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, errFileNotFound()
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errFileNotFound()
	}
	return f, fi, nil
}

func readVersionBlob(dir string, id uuid.UUID) ([]byte, error) {
	f, _, err := openVersionBlob(dir, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fileVersionMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取文件版本: %w", err)
	}
	return data, nil
}

// captureArtifactVersions 在任务登记产物后为报告类产物保存版本（尽力而为）。
func (s *Service) captureArtifactVersions(ctx context.Context, userID uuid.UUID, dir string, taskID uuid.UUID, arts []TaskArtifact) {
	for _, a := range arts {
		if !fileVersionEligible(a.WorkspacePath, a.Bytes) {
			continue
		}
		if _, err := s.captureFileVersion(ctx, userID, dir, a.WorkspacePath, FileVersionTask, &taskID); err != nil && s.d.Logger != nil {
			s.d.Logger.Warn("保存产物版本失败", "taskId", taskID.String(), "path", a.WorkspacePath, "error", err)
		}
	}
}

// workspaceChange 按文件创建时间（statx btime）判断任务期间新建还是修改；拿不到创建时间时返回空。
func workspaceChange(dir, rel string, since time.Time) string {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, filepath.Join(dir, filepath.FromSlash(rel)), unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &st); err != nil {
		return ""
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return ""
	}
	birth := time.Unix(st.Btime.Sec, int64(st.Btime.Nsec))
	if !birth.Before(since.Truncate(time.Second)) {
		return "created"
	}
	return "modified"
}

// relabelReplacedFiles 把"新建"标记里早先已存在的文件改为"修改"（N11，ADR-372）：助理删掉同名文件再写、
// 或在别处生成后覆盖过来时，文件是新的 inode，创建时间晚于任务开始；但版本历史里有任务开始前的版本，说明员工原本就有这个文件。
// 旧内容的版本也可能是本任务覆盖前一刻才保存的（task_id = 本任务、内容与当前文件不同），同样算原本就有（fix8 N11，ADR-376）。
func (s *Service) relabelReplacedFiles(ctx context.Context, c *contract.Call, userID uuid.UUID, dir string, taskID uuid.UUID, items []assistantFileItem, start time.Time) error {
	var paths, shas []string
	for _, it := range items {
		if it.Change == "created" {
			paths = append(paths, it.Path)
			sum := ""
			if data, err := readWorkspaceForVersion(ctx, dir, it.Path); err != nil {
				return fmt.Errorf("读取文件: %w", err)
			} else if data != nil {
				sum = sha256Hex(data)
			}
			shas = append(shas, sum)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	existed := map[string]bool{}
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, fileVersionQ("version_paths_before"), userID, paths, start, taskID, shas)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, p := range got {
			existed[p] = true
		}
		return err
	}); err != nil {
		return fmt.Errorf("读取文件版本: %w", err)
	}
	for i := range items {
		if items[i].Change == "created" && existed[items[i].Path] {
			items[i].Change = "modified"
		}
	}
	return nil
}
