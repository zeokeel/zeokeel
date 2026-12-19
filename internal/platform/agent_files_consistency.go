package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 工作区上传 / 删除的一致性与孤儿清理（第 21.11.5 节，ADR-302）：
//   - 上传先写 .zeokeel-tmp/<随机名>（工作区内隐藏目录，与目标同一文件系统），事务提交后硬链接到最终名并删临时名；
//   - 删除在事务里写 platform.agent_file_cleanup，提交后删除文件并删行；失败保留行，由运行时维护任务重试；
//   - 维护任务清理已挂载工作区中超过 1 小时的临时文件。

const (
	workspaceTmpDir         = ".zeokeel-tmp"
	workspaceTmpMaxAge      = time.Hour
	workspaceCleanupMaxTry  = 20
	workspaceCleanupBatch   = 200
	workspaceCleanupBackoff = 5 * time.Minute
)

// workspaceRemoveHook 仅供测试注入删除失败（root 运行测试时目录权限无效）。
var workspaceRemoveHook func(rel string) error

// stagedUpload 是已写入临时目录、尚未提交的上传。
type stagedUpload struct {
	Tmp   string // 工作区相对路径（.zeokeel-tmp/<随机名>）
	Rel   string // 预选的目标路径（提交时被占用则改用下一个可用名）
	Name  string // 原始文件名
	Bytes int64
	uid   int
	gid   int
}

// workspaceOwner 返回工作区根目录的属主（沙箱会话 uid）；与平台进程相同时返回 -1。
func workspaceOwner(root *os.Root) (int, int) {
	fi, err := root.Stat(".")
	if err != nil {
		return -1, -1
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || (int(st.Uid) == os.Geteuid() && int(st.Gid) == os.Getegid()) {
		return -1, -1
	}
	return int(st.Uid), int(st.Gid)
}

// ensureWorkspaceSubdir 逐段创建目录（0700，属主对齐工作区）；已有非目录段时返回 validation_failed（field dir）。
func ensureWorkspaceSubdir(root *os.Root, subdir string, uid, gid int, field string) error {
	segs := strings.Split(subdir, "/")
	for i := range segs {
		cur := strings.Join(segs[:i+1], "/")
		fi, err := root.Lstat(cur)
		switch {
		case err == nil:
			if !fi.IsDir() {
				return validation(field, reasonInvalid, "上传目录不可用")
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("创建目录: %w", err)
			}
			if uid >= 0 {
				if err := root.Lchown(cur, uid, gid); err != nil {
					return fmt.Errorf("设置工作区目录属主: %w", err)
				}
			}
		default:
			return validation(field, reasonInvalid, "上传目录不可用")
		}
	}
	return nil
}

// stageWorkspaceUpload 校验并把内容写入临时目录，预选一个当前未被占用的目标名。
func stageWorkspaceUpload(ctx context.Context, dir, subdir, name string, data []byte) (stagedUpload, error) {
	if err := ctx.Err(); err != nil {
		return stagedUpload{}, err
	}
	if len(data) > workspaceUploadMaxBytes {
		return stagedUpload{}, validation("contentBase64", reasonInvalid, "文件超过 2 MB，请压缩或拆分后再上传")
	}
	if err := validateUploadName(name); err != nil {
		return stagedUpload{}, err
	}
	if subdir == "" {
		subdir = workspaceDefaultUploadDir
	}
	subdir, err := cleanWorkspaceRel("dir", subdir, true)
	if err != nil {
		return stagedUpload{}, err
	}
	if err := ensureWorkspaceDir(dir); err != nil {
		return stagedUpload{}, err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return stagedUpload{}, err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	if err := ensureWorkspaceSubdir(root, subdir, uid, gid, "dir"); err != nil {
		return stagedUpload{}, err
	}
	if err := ensureWorkspaceSubdir(root, workspaceTmpDir, uid, gid, "dir"); err != nil {
		return stagedUpload{}, err
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	tmp := workspaceTmpDir + "/" + hex.EncodeToString(rnd[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return stagedUpload{}, fmt.Errorf("创建临时文件: %w", err)
	}
	st := stagedUpload{Tmp: tmp, Name: name, Bytes: int64(len(data)), uid: uid, gid: gid}
	fail := func(err error) (stagedUpload, error) {
		_ = root.Remove(tmp)
		return stagedUpload{}, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fail(fmt.Errorf("写入上传文件: %w", err))
	}
	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("写入上传文件: %w", err))
	}
	if err := root.Chmod(tmp, 0o644); err != nil {
		return fail(fmt.Errorf("设置上传文件权限: %w", err))
	}
	if uid >= 0 {
		if err := root.Lchown(tmp, uid, gid); err != nil {
			return fail(fmt.Errorf("设置工作区文件属主: %w", err))
		}
	}
	rel, err := pickUploadRel(root, subdir, name)
	if err != nil {
		return fail(err)
	}
	st.Rel = rel
	return st, nil
}

// pickUploadRel 预选一个当前未被占用的目标名（同名时 "名称 (n).扩展名"，不覆盖）。
func pickUploadRel(root *os.Root, subdir, name string) (string, error) {
	for i := 0; i < 1000; i++ {
		cand := name
		if i > 0 {
			cand = uploadNameVariant(name, i)
		}
		rel := subdir + "/" + cand
		if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
			return rel, nil
		}
	}
	return "", contract.Errorf(contract.CodeConflict, "同名文件过多，请更换文件名")
}

// commitWorkspaceUpload 把临时文件硬链接到目标名（被占用时改用下一个可用名，不覆盖），然后删除临时名。
func commitWorkspaceUpload(ctx context.Context, dir string, st stagedUpload) (workspaceFile, error) {
	if err := ctx.Err(); err != nil {
		return workspaceFile{}, err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return workspaceFile{}, err
	}
	defer root.Close()
	sub := path.Dir(st.Rel)
	var rel string
	for i := 0; i < 1000; i++ {
		rel = st.Rel // 先用预选名，被占用时从原名的 " (1)" 起依次尝试
		if i > 0 {
			rel = sub + "/" + uploadNameVariant(st.Name, i)
		}
		err = root.Link(st.Tmp, rel)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		break
	}
	if err != nil {
		return workspaceFile{}, fmt.Errorf("保存上传文件: %w", err)
	}
	_ = root.Remove(st.Tmp)
	fi, err := root.Lstat(rel)
	if err != nil {
		return workspaceFile{}, fmt.Errorf("读取上传文件信息: %w", err)
	}
	return newWorkspaceFile(rel, fi), nil
}

// discardWorkspaceUpload 放弃暂存的上传（只删临时文件）。
func discardWorkspaceUpload(dir string, st stagedUpload) {
	if st.Tmp == "" {
		return
	}
	if r, err := openWorkspaceRoot(dir); err == nil {
		_ = r.Remove(st.Tmp)
		_ = r.Close()
	}
}

// writeWorkspaceUpload 一次完成暂存与提交（不经事务的调用方与测试使用）。
func writeWorkspaceUpload(ctx context.Context, dir, subdir, name string, data []byte) (workspaceFile, error) {
	st, err := stageWorkspaceUpload(ctx, dir, subdir, name, data)
	if err != nil {
		return workspaceFile{}, err
	}
	f, err := commitWorkspaceUpload(ctx, dir, st)
	if err != nil {
		discardWorkspaceUpload(dir, st)
		return workspaceFile{}, err
	}
	return f, nil
}

// sweepWorkspaceTmp 删除工作区临时目录中修改时间早于 now-maxAge 的文件；工作区或临时目录不存在时返回 0。
func sweepWorkspaceTmp(ctx context.Context, dir string, now time.Time, maxAge time.Duration) (int, error) {
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	fi, err := root.Lstat(workspaceTmpDir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !fi.IsDir() {
		return 0, err
	}
	ents, err := fs.ReadDir(root.FS(), workspaceTmpDir)
	if err != nil {
		return 0, fmt.Errorf("读取临时目录: %w", err)
	}
	n := 0
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		age := maxAge
		if strings.HasPrefix(e.Name(), workspaceChunkTmpPrefix) {
			age = max(maxAge, workspaceChunkTTL) // 分片上传的临时文件保留到令牌过期（断点续传，ADR-477）
		}
		info, err := e.Info()
		if err != nil || info.IsDir() || now.Sub(info.ModTime()) < age {
			continue
		}
		if err := root.Remove(workspaceTmpDir + "/" + e.Name()); err == nil {
			n++
		}
	}
	return n, nil
}

// removeWorkspacePath 删除工作区中的一个普通文件；已不存在视为成功。
func removeWorkspacePath(ctx context.Context, dir, rel string) error {
	if workspaceRemoveHook != nil {
		if err := workspaceRemoveHook(rel); err != nil {
			return err
		}
	}
	err := deleteWorkspaceFile(ctx, dir, rel)
	if ce := contract.AsError(err); err != nil && ce != nil && ce.Code == contract.CodeNotFound {
		return nil
	}
	return err
}

// ---- 待删除记录（platform.agent_file_cleanup）----

// insertFileCleanup 在当前事务中登记待删除路径（同一路径已登记时保持原行）。
// fi 是登记时文件的状态（用于重试时识别同路径的新文件）；nil 时不比对。
func (s *Service) insertFileCleanup(ctx context.Context, tx pgx.Tx, user uuid.UUID, rel string, fi fs.FileInfo) error {
	fp := fingerprintOf(fi)
	if _, err := tx.Exec(ctx, assistantFilesQ("file_cleanup_insert"), s.d.NewID(), user, rel, s.d.Now(), fp.Ino, fp.Size, fp.MTime); err != nil {
		return fmt.Errorf("登记待删除文件: %w", err)
	}
	return nil
}

// finishFileCleanup 删除成功后删行；失败时累加次数，backoff 后再由维护任务重试（请求内首次失败传 0：下一轮维护即重试）。
func (s *Service) finishFileCleanup(ctx context.Context, user uuid.UUID, rel string, cause error, backoff time.Duration) error {
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		if cause == nil {
			_, err := tx.Exec(ctx, assistantFilesQ("file_cleanup_delete"), user, rel)
			return err
		}
		msg := cause.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		_, err := tx.Exec(ctx, assistantFilesQ("file_cleanup_fail"), user, rel, msg, s.d.Now().Add(backoff))
		return err
	})
}

// pendingFileCleanups 返回本人待删除的路径（列表据此隐藏）。
func (s *Service) pendingFileCleanups(ctx context.Context, c *contract.Call, user uuid.UUID) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, assistantFilesQ("file_cleanup_paths"), user, workspaceCleanupMaxTry)
		if err != nil {
			return err
		}
		paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, p := range paths {
			out[p] = true
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取待删除文件: %w", err)
	}
	return out, nil
}

// WorkspaceFileCleanupResult 是一轮文件清理的结果（运行时维护任务）。
type WorkspaceFileCleanupResult struct {
	Cleaned int // 删除的待删除文件 + 孤儿临时文件
	Failed  int // 本轮仍删除失败的待删除行
}

// cleanupWorkspaceFiles 重试到期的待删除行，并清理各工作区的孤儿临时文件。
func (s *Service) cleanupWorkspaceFiles(ctx context.Context) (WorkspaceFileCleanupResult, error) {
	var res WorkspaceFileCleanupResult
	eng := s.runtimeEngine()
	if eng == nil {
		return res, nil
	}
	st := eng.Settings().Normalize()
	if !st.Enabled {
		return res, nil
	}
	type row struct {
		User     uuid.UUID
		Path     string
		Attempts int
		FP       fileFingerprint
	}
	var rows []row
	if err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rs, err := tx.Query(ctx, assistantFilesQ("file_cleanup_due"), s.d.Now(), workspaceCleanupMaxTry, workspaceCleanupBatch)
		if err != nil {
			return err
		}
		rows, err = pgx.CollectRows(rs, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.User, &x.Path, &x.Attempts, &x.FP.Ino, &x.FP.Size, &x.FP.MTime)
		})
		return err
	}); err != nil {
		return res, fmt.Errorf("读取待删除文件: %w", err)
	}
	var errs []error
	for _, r := range rows {
		dir, avail, err := s.assistantWorkspaceFor(ctx, r.User, true)
		cause := err
		if cause == nil && avail {
			// 同路径已是新写入的文件（指纹不同）：旧文件其实已经不在了，只清除登记、不删新文件（审计 6.2-4）。
			if !r.FP.matches(dir, r.Path) {
				cause = nil
			} else {
				cause = removeWorkspacePath(ctx, dir, r.Path)
			}
		}
		if err := s.finishFileCleanup(ctx, r.User, r.Path, cause, workspaceCleanupBackoff); err != nil {
			errs = append(errs, err)
			continue
		}
		if cause != nil {
			res.Failed++
			if r.Attempts+1 >= workspaceCleanupMaxTry && s.d.Logger != nil {
				s.d.Logger.Error("工作区文件多次删除失败，已放弃（文件重新出现在员工的文件列表中）", "user", r.User, "path", r.Path, "err", cause)
			}
		} else {
			res.Cleaned++
		}
	}
	// 孤儿临时文件：遍历 users_dir 下各用户；镜像模式只处理已挂载的（不为清理而挂载）。
	imageMode := false
	di, hasDisk := eng.(RuntimeDiskImages)
	if hasDisk {
		mode, _ := di.DiskMode()
		imageMode = mode == "image"
	}
	ents, err := os.ReadDir(st.UsersDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, fmt.Errorf("读取用户目录: %w", err))
	}
	now := s.d.Now()
	// 编辑临时文件散在各目录，需要遍历整个工作区：每小时最多一轮。
	editSweep := time.Since(time.Unix(0, lastEditTmpSweep.Load())) >= time.Hour
	if editSweep {
		lastEditTmpSweep.Store(time.Now().UnixNano())
	}
	for _, e := range ents {
		uid, perr := uuid.Parse(e.Name())
		if perr != nil || !e.IsDir() {
			continue
		}
		if imageMode {
			if _, mounted := di.DiskUsage(uid.String()); !mounted {
				continue
			}
		}
		dir, avail, err := s.assistantWorkspaceDir(uid)
		if err != nil || !avail {
			continue
		}
		n, err := sweepWorkspaceTmp(ctx, dir, now, workspaceTmpMaxAge)
		res.Cleaned += n
		if err != nil {
			errs = append(errs, err)
		}
		if editSweep {
			n, err := sweepWorkspaceEditTmp(ctx, dir, now, workspaceTmpMaxAge)
			res.Cleaned += n
			if err != nil {
				errs = append(errs, err)
			}
		}
	}
	return res, errors.Join(errs...)
}

// fileFingerprint 是待删除文件登记时的指纹（字段为 nil 表示未记录，不比对）。
type fileFingerprint struct {
	Ino   *int64
	Size  *int64
	MTime *time.Time
}

func fingerprintOf(fi fs.FileInfo) fileFingerprint {
	if fi == nil {
		return fileFingerprint{}
	}
	size, mt := fi.Size(), fi.ModTime().UTC().Truncate(time.Microsecond)
	fp := fileFingerprint{Size: &size, MTime: &mt}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino := int64(st.Ino)
		fp.Ino = &ino
	}
	return fp
}

// matches 报告工作区里该路径的文件是否仍是登记时那一个（没有记录指纹或读不到状态时按"是"处理，照常删除；
// 文件已不存在时返回 false：无需再删）。
func (fp fileFingerprint) matches(dir, rel string) bool {
	if fp.Ino == nil && fp.Size == nil && fp.MTime == nil {
		return true
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return true
	}
	defer root.Close()
	fi, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	cur := fingerprintOf(fi)
	if fp.Ino != nil && cur.Ino != nil && *fp.Ino != *cur.Ino {
		return false
	}
	if fp.Size != nil && *fp.Size != *cur.Size {
		return false
	}
	if fp.MTime != nil && !fp.MTime.Equal(*cur.MTime) {
		return false
	}
	return true
}

// lastEditTmpSweep 是本进程上一次遍历清理编辑临时文件的时间（UnixNano）。
var lastEditTmpSweep atomic.Int64

// workspaceEditTmpPrefix 是原子写临时文件名前缀（agentAtomicWrite，与目标同目录）。
const workspaceEditTmpPrefix = ".zeokeel-edit-"

// workspaceEditSweepMaxEntries 是一次遍历工作区的条目上限（避免超大工作区拖慢维护任务）。
const workspaceEditSweepMaxEntries = 50000

// sweepWorkspaceEditTmp 清理崩溃遗留的原子写临时文件（.zeokeel-edit-*，与目标同目录）：超过 maxAge 的删除。
// 不跟随符号链接；最多遍历 workspaceEditSweepMaxEntries 个条目。
func sweepWorkspaceEditTmp(ctx context.Context, dir string, now time.Time, maxAge time.Duration) (int, error) {
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	n, seen := 0, 0
	errStop := errors.New("stop")
	werr := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 读不了的目录跳过
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		seen++
		if seen > workspaceEditSweepMaxEntries {
			return errStop
		}
		if d.IsDir() || !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), workspaceEditTmpPrefix) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || now.Sub(info.ModTime()) < maxAge {
			return nil
		}
		if root.Remove(p) == nil {
			n++
		}
		return nil
	})
	if werr != nil && !errors.Is(werr, errStop) {
		return n, werr
	}
	return n, nil
}
