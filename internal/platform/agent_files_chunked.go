package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 大文件分片上传与断点续传（第 21.11.5 节，ADR-477），协议参照 tus 1.0 的核心部分：
//
//  1. platform.assistant.file.upload.begin {name, bytes, dir?}：校验文件名、单文件上限（agent.workspace.upload_max，默认 1 GiB）
//     与工作区配额（已用 + 本次 ≤ 资源限额 workspaceMB），在 .zeokeel-tmp/up-<随机名> 建空临时文件，签发 24 小时有效的
//     上传令牌（无状态 HMAC，种类 wsup，与下载令牌互不通用），返回 {uploadId, url: /agent/files/uploads/<令牌>, chunkBytes, offset}；
//  2. HEAD <url>：返回 Upload-Offset（已收到的字节数 = 临时文件大小）与 Upload-Length；
//  3. PATCH <url>（Content-Type: application/offset+octet-stream，Upload-Offset = 当前偏移）：追加一片（≤ 16 MiB），
//     偏移不一致 409（带当前偏移），超出声明长度 413；中途断开时已写入的部分保留，客户端 HEAD 后从新偏移续传；
//  4. platform.assistant.file.upload {name, uploadId}：传完后提交——事务（审计 + 幂等）提交后把临时文件硬链接到目标名
//     （同名时改名，不覆盖）并删除临时名；事务失败时保留临时文件，可以再次提交。
//
// 同一临时文件同时只允许一个 PATCH（flock）；临时文件 24 小时无写入后由维护任务清理（sweepWorkspaceTmp）。

const (
	assistantFileUploadBeginID = "platform.assistant.file.upload.begin"

	// SettingAgentWorkspaceUploadMax 是单文件上传上限（MB，默认 1024，范围 1–10240；第 21.15 节 agent.workspace.upload_max）。
	SettingAgentWorkspaceUploadMax = "agent.workspace.upload_max"
	defaultWorkspaceUploadMaxMB    = 1024
	maxWorkspaceUploadMaxMB        = 10240

	workspaceTokenUpload      = "wsup"
	workspaceChunkTmpPrefix   = "up-"
	workspaceChunkTTL         = 24 * time.Hour
	workspaceChunkMaxBytes    = 16 << 20 // 单次 PATCH 上限
	workspaceChunkClientBytes = 8 << 20  // 建议的分片大小
	workspaceChunkContentType = "application/offset+octet-stream"
)

func (s *Service) assistantFileChunkedSpecs() []contract.CapabilitySpec {
	inProps := prop("name", `{"type":"string","minLength":1,"maxLength":200,"description":"文件名（不含目录）"}`) + "," +
		prop("bytes", `{"type":"integer","minimum":0,"maximum":10737418240,"description":"文件总字节数"}`) + "," +
		prop("dir", `{"type":"string","minLength":1,"maxLength":512,"default":"uploads","description":"工作区内的目标目录"}`)
	begin := querySpec(assistantFileUploadBeginID, "开始分片上传",
		"为上传到本人工作区的大文件（单文件上限默认 1 GB）开始一次分片上传：校验文件名、大小与工作区剩余空间，返回 24 小时有效的上传地址。"+
			"客户端按 tus 协议用 HEAD 查询已收到的字节数、用 PATCH 追加分片（Upload-Offset 头），中断后从已收到的位置续传；"+
			"传完后调用 platform.assistant.file.upload {name, uploadId} 提交。助理电脑未启用时不可用。",
		inProps,
		outSchema(`"uploadId":{"type":"string"},"url":{"type":"string"},"bytes":{"type":"integer"},"offset":{"type":"integer"},`+
			`"chunkBytes":{"type":"integer"},"maxBytes":{"type":"integer"},"expiresAt":`+dateTime,
			"uploadId", "url", "bytes", "offset", "chunkBytes", "maxBytes", "expiresAt"),
		s.assistantFileUploadBegin,
		ex("开始上传大文件", `{"name":"现场视频.mp4","bytes":1048576}`, ""))
	begin.Input = json.RawMessage(objSchema(inProps, "name", "bytes"))
	uiOnly(&begin)
	return []contract.CapabilitySpec{begin}
}

// validateWorkspaceUploadSetting 校验 agent.workspace.upload_max（settings.go 调用）。
func validateWorkspaceUploadSetting(key string, v any) (bool, string) {
	if key != SettingAgentWorkspaceUploadMax {
		return false, ""
	}
	if !positiveNumber(v, true) || v.(float64) > maxWorkspaceUploadMaxMB {
		return true, fmt.Sprintf("必须是 1–%d 的整数（MB）", maxWorkspaceUploadMaxMB)
	}
	return true, ""
}

// workspaceUploadMaxBytes 读取单文件上传上限（字节）。
func (s *Service) workspaceUploadMaxBytes(ctx context.Context) (int64, error) {
	mb := defaultWorkspaceUploadMaxMB
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = routineIntSetting(ctx, tx, SettingAgentWorkspaceUploadMax, defaultWorkspaceUploadMaxMB, 1, maxWorkspaceUploadMaxMB)
		return err
	})
	return int64(mb) << 20, err
}

func (s *Service) assistantFileUploadBegin(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name  string `json:"name"`
		Bytes int64  `json:"bytes"`
		Dir   string `json:"dir"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := validateUploadName(in.Name); err != nil {
		return nil, err
	}
	subdir := in.Dir
	if subdir == "" {
		subdir = workspaceDefaultUploadDir
	}
	subdir, err := cleanWorkspaceRel("dir", subdir, true)
	if err != nil {
		return nil, err
	}
	opts := s.assistantFilesOptions()
	if opts.Signer == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "文件上传未配置签名密钥")
	}
	if in.Bytes < 0 {
		return nil, validation("bytes", reasonInvalid, "文件大小不合法")
	}
	maxBytes, err := s.workspaceUploadMaxBytes(ctx)
	if err != nil {
		return nil, err
	}
	if in.Bytes > maxBytes {
		return nil, validation("bytes", reasonInvalid, fmt.Sprintf("文件超过单文件上限 %s，请压缩或拆分后再上传", agentFormatSize(maxBytes)))
	}
	me := c.Principal.UserID
	dir, err := s.assistantWorkspaceOrUnavailable(ctx, c, true)
	if err != nil {
		return nil, err
	}
	if err := s.checkWorkspaceQuota(ctx, c, dir, in.Bytes); err != nil {
		return nil, err
	}
	tmp, err := createChunkTmp(ctx, dir, subdir)
	if err != nil {
		return nil, err
	}
	tok, exp := issueWorkspaceTokenTTL(opts.Signer, workspaceTokenClaims{User: me, Kind: workspaceTokenUpload, Path: tmp,
		Name: in.Name, Dir: subdir, Size: in.Bytes}, s.d.Now(), workspaceChunkTTL)
	return result(map[string]any{"uploadId": tok, "url": "/agent/files/uploads/" + tok, "bytes": in.Bytes, "offset": 0,
		"chunkBytes": workspaceChunkClientBytes, "maxBytes": maxBytes, "expiresAt": exp.UTC()}), nil
}

// checkWorkspaceQuota 校验工作区剩余空间（已用 + 本次 ≤ 本人生效的 workspaceMB）。统计失败时不拦截（落盘时由磁盘本身兜底）。
func (s *Service) checkWorkspaceQuota(ctx context.Context, c *contract.Call, dir string, add int64) error {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil
	}
	lim, err := s.RuntimeLimitsFor(ctx, c.Principal.UserID)
	if err != nil || lim.DiskMB <= 0 {
		return nil
	}
	used, _, err := eng.PathUsage(ctx, dir)
	if err != nil {
		return nil
	}
	limit := int64(lim.DiskMB) << 20
	if used+add > limit {
		return validation("bytes", reasonInvalid, fmt.Sprintf("工作区空间不足：已用 %s / %s，这个文件需要 %s，请清理后再上传",
			agentFormatSize(used), agentFormatSize(limit), agentFormatSize(add)))
	}
	return nil
}

// createChunkTmp 在工作区临时目录建一个空的分片上传文件（并确保目标目录存在），返回其相对路径。
func createChunkTmp(ctx context.Context, dir, subdir string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := ensureWorkspaceDir(dir); err != nil {
		return "", err
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	if err := ensureWorkspaceSubdir(root, subdir, uid, gid, "dir"); err != nil {
		return "", err
	}
	if err := ensureWorkspaceSubdir(root, workspaceTmpDir, uid, gid, "dir"); err != nil {
		return "", err
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	tmp := workspaceTmpDir + "/" + workspaceChunkTmpPrefix + hex.EncodeToString(rnd[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return "", fmt.Errorf("创建临时文件: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("创建临时文件: %w", err)
	}
	if err := root.Chmod(tmp, 0o644); err != nil {
		_ = root.Remove(tmp)
		return "", fmt.Errorf("设置上传文件权限: %w", err)
	}
	if uid >= 0 {
		if err := root.Lchown(tmp, uid, gid); err != nil {
			_ = root.Remove(tmp)
			return "", fmt.Errorf("设置工作区文件属主: %w", err)
		}
	}
	return tmp, nil
}

// errChunkMissing 表示临时文件已不存在（已提交、已过期被清理）。
var errChunkMissing = errors.New("上传已完成或已过期，请重新上传")

// chunkTmpSize 返回分片临时文件当前大小。
func chunkTmpSize(dir, tmp string) (int64, error) {
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return 0, errChunkMissing
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	fi, err := root.Lstat(tmp)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, errChunkMissing
	}
	if err != nil {
		return 0, fmt.Errorf("读取临时文件: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return 0, errChunkMissing
	}
	return fi.Size(), nil
}

// verifyUploadToken 校验分片上传令牌（只接受 wsup，临时文件必须在工作区临时目录中）。
func (s *Service) verifyUploadToken(tok string) (*workspaceTokenClaims, error) {
	opts := s.assistantFilesOptions()
	if opts.Signer == nil {
		return nil, errBadWorkspaceToken
	}
	c, err := decodeWorkspaceToken(opts.Signer, tok, s.d.Now())
	if err != nil {
		return nil, err
	}
	if c.Kind != workspaceTokenUpload || path.Dir(c.Path) != workspaceTmpDir || c.Size < 0 {
		return nil, errBadWorkspaceToken
	}
	return c, nil
}

// commitChunkedUpload 提交传完的分片上传（platform.assistant.file.upload 带 uploadId 时调用）。
func (s *Service) commitChunkedUpload(ctx context.Context, c *contract.Call, dir, name, uploadID string) (*contract.Result, error) {
	claims, err := s.verifyUploadToken(uploadID)
	if err != nil || claims.User != c.Principal.UserID || claims.Name != name {
		return nil, contract.Errorf(contract.CodeNotFound, "上传不存在或已过期，请重新上传")
	}
	var staged *stagedUpload
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if staged == nil {
			size, err := chunkTmpSize(dir, claims.Path)
			if errors.Is(err, errChunkMissing) {
				return nil, contract.Errorf(contract.CodeNotFound, "%s", errChunkMissing.Error())
			}
			if err != nil {
				return nil, err
			}
			if size != claims.Size {
				return nil, validation("uploadId", reasonInvalid, fmt.Sprintf("文件还没有传完：已收到 %s / %s",
					agentFormatSize(size), agentFormatSize(claims.Size)))
			}
			root, err := openWorkspaceRoot(dir)
			if err != nil {
				return nil, err
			}
			rel, err := pickUploadRel(root, claims.Dir, name)
			uid, gid := workspaceOwner(root)
			_ = root.Close()
			if err != nil {
				return nil, err
			}
			staged = &stagedUpload{Tmp: claims.Path, Rel: rel, Name: name, Bytes: size, uid: uid, gid: gid}
		}
		item := assistantFileItem{Path: staged.Rel, Name: path.Base(staged.Rel), Bytes: staged.Bytes, Mime: workspaceMime(staged.Rel),
			ModifiedAt: s.d.Now().UTC(), Previewable: workspacePreviewable(workspaceMime(staged.Rel)), Source: "workspace"}
		args, _ := json.Marshal(map[string]any{"path": staged.Rel, "bytes": staged.Bytes})
		return &outcome{Value: item, AuditArgs: args, Summary: map[string]any{"path": staged.Rel, "bytes": staged.Bytes}}, nil
	})
	if err != nil {
		return nil, err // 保留临时文件：可再次提交（或 24 小时后清理）
	}
	if staged == nil || res.Replayed {
		return res, nil
	}
	f, err := commitWorkspaceUpload(ctx, dir, *staged)
	if err != nil {
		return nil, contract.Wrap(contract.CodeInternal, err, "保存上传文件失败，请重试")
	}
	return result(workspaceItem(f, nil)), nil
}

// handleAgentUpload 处理 HEAD / PATCH /agent/files/uploads/{token}（凭上传令牌，不需要会话）。
func (s *Service) handleAgentUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Tus-Resumable", "1.0.0")
	claims, err := s.verifyUploadToken(r.PathValue("token"))
	if err != nil {
		writeWorkspaceHTTPErr(w, http.StatusUnauthorized, contract.Errorf(contract.CodeUnauthenticated, "上传地址无效或已过期，请重新上传"))
		return
	}
	dir, avail, err := s.assistantWorkspaceFor(r.Context(), claims.User, true)
	if err != nil || !avail {
		workspaceNotFound(w)
		return
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		workspaceNotFound(w)
		return
	}
	defer root.Close()
	f, err := root.OpenFile(claims.Path, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		writeWorkspaceHTTPErr(w, http.StatusNotFound, contract.Errorf(contract.CodeNotFound, "%s", errChunkMissing.Error()))
		return
	}
	defer f.Close()
	// 同一上传同时只允许一个写入（并发的 PATCH 返回 409，客户端 HEAD 后重试）
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		writeWorkspaceHTTPErr(w, http.StatusConflict, contract.Errorf(contract.CodeConflict, "这个文件正在另一个连接中上传"))
		return
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		workspaceNotFound(w)
		return
	}
	size := fi.Size()
	w.Header().Set("Upload-Length", strconv.FormatInt(claims.Size, 10))
	w.Header().Set("Upload-Offset", strconv.FormatInt(size, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Header.Get("Content-Type") != workspaceChunkContentType {
		writeWorkspaceHTTPErr(w, http.StatusUnsupportedMediaType, contract.Errorf(contract.CodeInvalidInput, "Content-Type 必须是 %s", workspaceChunkContentType))
		return
	}
	off, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || off != size {
		writeWorkspaceHTTPErr(w, http.StatusConflict, contract.Errorf(contract.CodeConflict, "上传位置不一致：服务器已收到 %d 字节", size))
		return
	}
	limit := min(claims.Size-size, workspaceChunkMaxBytes)
	if r.ContentLength > limit {
		writeWorkspaceHTTPErr(w, http.StatusRequestEntityTooLarge, contract.Errorf(contract.CodeValidationFailed, "分片超出文件剩余长度或单次上限"))
		return
	}
	if _, err := f.Seek(size, io.SeekStart); err != nil {
		writeWorkspaceHTTPErr(w, http.StatusInternalServerError, contract.Errorf(contract.CodeInternal, "写入上传文件失败"))
		return
	}
	n, cerr := io.Copy(f, io.LimitReader(r.Body, limit))
	newSize := size + n
	w.Header().Set("Upload-Offset", strconv.FormatInt(newSize, 10))
	if cerr != nil { // 连接中断：已写入的部分保留，客户端 HEAD 后续传
		writeWorkspaceHTTPErr(w, http.StatusBadRequest, contract.Errorf(contract.CodeInvalidInput, "上传中断，已收到 %d 字节，请续传", newSize))
		return
	}
	if n == limit {
		var one [1]byte
		if m, _ := r.Body.Read(one[:]); m > 0 {
			writeWorkspaceHTTPErr(w, http.StatusRequestEntityTooLarge, contract.Errorf(contract.CodeValidationFailed, "分片超出文件剩余长度或单次上限"))
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
