package platform

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 工作区文件流式下载与打包下载（第 21.11.3 节，ADR-299、300）：
//   - platform.assistant.file.download（仅界面）签发 10 分钟下载令牌并写审计；
//   - GET/HEAD /agent/files/{token}：单个文件 http.ServeContent（Range / If-Range / ETag），打包为流式 zip。

const (
	// DefaultWorkspaceZipMaxBytes 是打包下载默认上限（runtime.files.zip_max_mb = 2048）。
	DefaultWorkspaceZipMaxBytes = int64(2048) << 20
	workspaceZipMaxFiles        = 5000
	workspaceZipMaxPaths        = 200
)

// AttachmentImport 是保存为记录附件时交给应用文件存储的内容（第 21.11.4 节第 2 步）。
type AttachmentImport struct {
	App    string
	Object string
	Field  string
	Name   string
	Size   int64
	Body   io.Reader
}

// AttachmentImported 是导入结果：FileID 为应用 files 行 ID；Multiple 表示目标字段是 multifile。
type AttachmentImported struct {
	FileID   string
	Multiple bool
}

// AttachmentImporter 以调用者本人身份把内容写入应用文件存储（第 13.1.3 节第 1–4 步）。
// cmd/zeokeel 以 files.Service.Upload + Receive 适配（platform → files 注入边）。
type AttachmentImporter interface {
	ImportAttachment(ctx context.Context, p *contract.Principal, in AttachmentImport) (*AttachmentImported, error)
}

// RuntimeWorkspaceMounter 是引擎可选的 "确保用户磁盘镜像已挂载"（ADR-269 懒挂载；SandboxEngine 实现）。
// 未使用镜像时直接返回 nil；镜像存在但挂载失败时返回错误。
type RuntimeWorkspaceMounter interface {
	EnsureUserDisk(ctx context.Context, userID string) error
}

// AssistantFilesOptions 是工作区文件下载与保存到记录的依赖（cmd 的 setupAssistantFiles 注入）。
type AssistantFilesOptions struct {
	// Signer 签发下载令牌（平台 HMAC 签名器）；为空时 download 返回 unavailable。
	Signer *crypto.Signer
	// Importer / Invoker 用于保存为记录附件；任一为空时 attach 返回 unavailable。
	Importer AttachmentImporter
	Invoker  contract.Invoker
	// ZipMaxBytes 是打包下载上限（runtime.files.zip_max_mb）；<= 0 用默认 2 GB。
	ZipMaxBytes int64
}

var (
	assistantFilesMu sync.RWMutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
	assistantFilesRegistry = map[*Service]AssistantFilesOptions{}
)

// SetAssistantFiles 注入工作区文件下载与保存到记录的依赖。
func (s *Service) SetAssistantFiles(o AssistantFilesOptions) {
	assistantFilesMu.Lock()
	defer assistantFilesMu.Unlock()
	assistantFilesRegistry[s] = o
}

func (s *Service) assistantFilesOptions() AssistantFilesOptions {
	assistantFilesMu.RLock()
	defer assistantFilesMu.RUnlock()
	o := assistantFilesRegistry[s]
	if o.ZipMaxBytes <= 0 {
		o.ZipMaxBytes = DefaultWorkspaceZipMaxBytes
	}
	return o
}

// assistantWorkspaceFor 返回用户工作区根，并在可用时确保磁盘镜像已挂载（ADR-299）。
// 挂载失败：写操作返回 unavailable（避免写进被遮住的挂载点目录），只读操作照常。
func (s *Service) assistantWorkspaceFor(ctx context.Context, userID uuid.UUID, write bool) (string, bool, error) {
	dir, avail, err := s.assistantWorkspaceDir(userID)
	if err != nil || !avail {
		return dir, avail, err
	}
	if m, ok := s.runtimeEngine().(RuntimeWorkspaceMounter); ok {
		if merr := m.EnsureUserDisk(ctx, userID.String()); merr != nil {
			if write {
				return "", false, contract.Wrap(contract.CodeUnavailable, merr, "工作区暂不可用，请稍后再试")
			}
			if s.d.Logger != nil {
				s.d.Logger.WarnContext(ctx, "挂载员工磁盘镜像失败，按只读继续", "user", userID, "err", merr)
			}
		}
	}
	return dir, true, nil
}

// ---- 打包 ----

// zipEntry 是打包中的一个文件：Rel 为工作区相对路径，ZipName 为 zip 内路径。
type zipEntry struct {
	Rel     string
	ZipName string
	Size    int64
}

// formatMBText 把字节数格式化为 "12.3 MB" / "1.2 GB"。
func formatMBText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
}

// collectWorkspaceZip 收集要打包的普通文件（跳过隐藏项与符号链接，≤ 8 层），检查数量与大小上限。
func collectWorkspaceZip(ctx context.Context, dir string, paths []string, maxFiles int, maxBytes int64) ([]zipEntry, int64, error) {
	if len(paths) == 0 {
		return nil, 0, validation("paths", reasonRequired, "请选择要打包的文件")
	}
	if len(paths) > workspaceZipMaxPaths {
		return nil, 0, validation("paths", reasonInvalid, fmt.Sprintf("一次最多选择 %d 项", workspaceZipMaxPaths))
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return nil, 0, errFileNotFound()
	}
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	var out []zipEntry
	var total int64
	seenRel, seenZip := map[string]bool{}, map[string]bool{}
	add := func(rel, zipName string, size int64) error {
		if seenRel[rel] {
			return nil
		}
		seenRel[rel] = true
		name := zipName
		for i := 1; seenZip[name]; i++ {
			name = path.Join(path.Dir(zipName), uploadNameVariant(path.Base(zipName), i))
		}
		seenZip[name] = true
		out = append(out, zipEntry{Rel: rel, ZipName: name, Size: size})
		total += size
		if len(out) > maxFiles {
			return validation("paths", reasonInvalid, fmt.Sprintf("选中的文件超过 %d 个，请分批下载", maxFiles))
		}
		return nil
	}
	for _, raw := range paths {
		rel, err := cleanWorkspacePath(raw)
		if err != nil {
			return nil, 0, err
		}
		segs := strings.Split(rel, "/")
		for i := 1; i < len(segs); i++ {
			fi, err := root.Lstat(strings.Join(segs[:i], "/"))
			if err != nil {
				return nil, 0, workspaceStatErr(err)
			}
			if !fi.IsDir() {
				return nil, 0, errFileNotFound()
			}
		}
		fi, err := root.Lstat(rel)
		if err != nil {
			return nil, 0, workspaceStatErr(err)
		}
		parent := path.Dir(rel)
		strip := func(p string) string {
			if parent == "." {
				return p
			}
			return strings.TrimPrefix(p, parent+"/")
		}
		switch {
		case fi.Mode().IsRegular():
			if err := add(rel, path.Base(rel), fi.Size()); err != nil {
				return nil, 0, err
			}
		case fi.IsDir():
			sub, err := fs.Sub(root.FS(), rel)
			if err != nil {
				return nil, 0, fmt.Errorf("打开目录: %w", err)
			}
			base := strings.Count(rel, "/") + 1
			err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, werr error) error {
				if werr != nil {
					if p == "." {
						return werr
					}
					return nil
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if p == "." {
					return nil
				}
				if strings.HasPrefix(d.Name(), ".") {
					if d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				full := rel + "/" + p
				if d.IsDir() {
					if base+strings.Count(p, "/")+1 >= workspaceListMaxDepth {
						return fs.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				info, err := d.Info()
				if err != nil {
					return nil
				}
				return add(full, strip(full), info.Size())
			})
			if err != nil {
				return nil, 0, err
			}
		default:
			return nil, 0, errFileNotFound()
		}
	}
	if total > maxBytes {
		return nil, 0, validation("paths", reasonInvalid,
			fmt.Sprintf("选中的文件共 %s，超过打包上限 %s，请分批下载", formatMBText(total), formatMBText(maxBytes)))
	}
	if len(out) == 0 {
		return nil, 0, validation("paths", reasonInvalid, "选中的文件夹里没有可下载的文件")
	}
	return out, total, nil
}

// workspaceZipMethod：已压缩格式 Store，其余 Deflate。
func workspaceZipMethod(name string) uint16 {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".zip", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
		".docx", ".xlsx", ".pptx", ".mp3", ".mp4", ".mov", ".avi", ".mkv", ".heic":
		return zip.Store
	}
	return zip.Deflate
}

// workspaceZipName：单项为 "<名称>.zip"，多选为 "我的文件-<YYYYMMDD-HHmm>.zip"（平台时区）。
func workspaceZipName(paths []string, at time.Time, loc *time.Location) string {
	if len(paths) == 1 {
		b := path.Base(paths[0])
		if stem := strings.TrimSuffix(b, path.Ext(b)); stem != "" {
			b = stem
		}
		return b + ".zip"
	}
	if loc == nil {
		loc = time.UTC
	}
	return "我的文件-" + at.In(loc).Format("20060102-1504") + ".zip"
}

// writeWorkspaceZip 边读边写 zip；签发后被删除或不再是普通文件的项跳过。
func writeWorkspaceZip(ctx context.Context, w io.Writer, dir string, entries []zipEntry) error {
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	zw := zip.NewWriter(w)
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := statWorkspaceRegular(root, e.Rel); err != nil {
			continue
		}
		f, err := root.OpenFile(e.Rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		hdr := &zip.FileHeader{Name: e.ZipName, Method: workspaceZipMethod(e.ZipName), Modified: fi.ModTime()}
		hdr.Flags |= 0x800 // 文件名 UTF-8
		zf, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("写入压缩包: %w", err)
		}
		_, err = io.Copy(zf, f)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("写入压缩包: %w", err)
		}
	}
	return zw.Close()
}

// ---- 单个文件 ----

// setWorkspaceDownloadHeaders 设置下载响应头（同第 13.1.5 节：一律 attachment）。
func setWorkspaceDownloadHeaders(h http.Header, name, mime string) {
	h.Set("Content-Disposition", workspaceContentDisposition(name))
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
}

// workspaceContentDisposition 返回 attachment; filename*=UTF-8”<RFC 5987 编码>。
func workspaceContentDisposition(name string) string {
	var b strings.Builder
	b.WriteString("attachment; filename*=UTF-8''")
	const hex = "0123456789ABCDEF"
	for _, c := range []byte(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("!#$&+-.^_`|~", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

func writeWorkspaceHTTPErr(w http.ResponseWriter, status int, e *contract.Error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(e)
}

func workspaceNotFound(w http.ResponseWriter) {
	writeWorkspaceHTTPErr(w, http.StatusNotFound, errFileNotFound())
}

// workspaceDownloadWriteIdle 是工作区下载、预览与打包的空闲写超时（与附件下载相同，ADR-474、ADR-481）：
// 客户端超过该时间没有读走数据时断开，不挂住处理协程。测试可改小。
var workspaceDownloadWriteIdle = 60 * time.Second

// httpWriteIdle 给响应加上空闲写超时（每次写出前续期写截止时间）。
func httpWriteIdle(w http.ResponseWriter) http.ResponseWriter {
	return httpx.WriteIdle(w, workspaceDownloadWriteIdle)
}

// serveWorkspaceFile 流式响应工作区普通文件（Range / If-Range / HEAD 由 http.ServeContent 处理）。
func serveWorkspaceFile(w http.ResponseWriter, r *http.Request, dir, rel string) {
	w = httpWriteIdle(w)
	rel, err := cleanWorkspaceViewPath(rel) // 也可下载归档区的完整输出（ADR-360）
	if err != nil {
		workspaceNotFound(w)
		return
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		workspaceNotFound(w)
		return
	}
	defer root.Close()
	if _, err := statWorkspaceRegular(root, rel); err != nil {
		workspaceNotFound(w)
		return
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		workspaceNotFound(w)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		workspaceNotFound(w)
		return
	}
	name := path.Base(rel)
	setWorkspaceDownloadHeaders(w.Header(), name, workspaceMime(name))
	w.Header().Set("ETag", `"`+strconv.FormatInt(fi.Size(), 36)+"-"+strconv.FormatInt(fi.ModTime().UnixNano(), 36)+`"`)
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// AgentFilesHandler 返回 /agent/files/{token} 的处理器（凭令牌访问，不需要会话）。
func (s *Service) AgentFilesHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/files/{token}", s.handleAgentFile)
	mux.HandleFunc("HEAD /agent/files/{token}", s.handleAgentFile)
	mux.HandleFunc("HEAD /agent/files/uploads/{token}", s.handleAgentUpload) // 分片上传（agent_files_chunked.go，ADR-477）
	mux.HandleFunc("PATCH /agent/files/uploads/{token}", s.handleAgentUpload)
	return mux
}

func (s *Service) handleAgentFile(w http.ResponseWriter, r *http.Request) {
	opts := s.assistantFilesOptions()
	if opts.Signer == nil {
		workspaceNotFound(w)
		return
	}
	c, err := verifyWorkspaceToken(opts.Signer, r.PathValue("token"), s.d.Now())
	if err != nil {
		writeWorkspaceHTTPErr(w, http.StatusUnauthorized, contract.Errorf(contract.CodeUnauthenticated, "%s", err.Error()))
		return
	}
	dir, avail, err := s.assistantWorkspaceFor(r.Context(), c.User, false)
	if err != nil || !avail {
		workspaceNotFound(w)
		return
	}
	if c.Kind == workspaceTokenView {
		serveWorkspaceInline(w, r, dir, c)
		return
	}
	if c.Kind == workspaceTokenFile {
		serveWorkspaceFile(w, r, dir, c.Path)
		return
	}
	// 下载时复核大小上限并排除待删除文件（签发后工作区可能已变化，审计 6.2-10）。
	entries, err := s.workspaceZipEntries(r.Context(), dir, c.User, c.Paths, opts.ZipMaxBytes)
	if err != nil {
		ce := contract.AsError(err)
		writeWorkspaceHTTPErr(w, ce.Code.HTTPStatus(), ce)
		return
	}
	setWorkspaceDownloadHeaders(w.Header(), c.Name, "application/zip")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if err := writeWorkspaceZip(r.Context(), httpWriteIdle(w), dir, entries); err != nil && !errors.Is(err, context.Canceled) {
		slog.WarnContext(r.Context(), "打包下载中断", "user", c.User, "err", err)
	}
}

// workspaceZipEntries 收集打包条目（复核大小上限），并排除仍在待删除的文件（与文件列表的隐藏语义一致）。
func (s *Service) workspaceZipEntries(ctx context.Context, dir string, user uuid.UUID, paths []string, maxBytes int64) ([]zipEntry, error) {
	entries, _, err := collectWorkspaceZip(ctx, dir, paths, workspaceZipMaxFiles, maxBytes)
	if err != nil {
		return nil, err
	}
	var pending []string
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, assistantFilesQ("file_cleanup_paths"), user, workspaceCleanupMaxTry)
		if err != nil {
			return err
		}
		pending, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		return nil, fmt.Errorf("读取待删除文件: %w", err)
	}
	if len(pending) == 0 {
		return entries, nil
	}
	hide := make(map[string]bool, len(pending))
	for _, p := range pending {
		hide[p] = true
	}
	out := entries[:0]
	for _, en := range entries {
		if !hide[en.Rel] {
			out = append(out, en)
		}
	}
	return out, nil
}

// ---- 能力 ----

type assistantFileDownloadOut struct {
	URL       string    `json:"url"`
	Name      string    `json:"name"`
	Bytes     int64     `json:"bytes"`
	Files     int       `json:"files"`
	Zip       bool      `json:"zip"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Service) assistantFileDownload(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
		Dir   string   `json:"dir"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	modes := 0
	for _, set := range []bool{in.Path != "", len(in.Paths) > 0, in.Dir != ""} {
		if set {
			modes++
		}
	}
	if modes != 1 {
		return nil, validation("path", reasonRequired, "请指定要下载的文件（path）、多个文件（paths）或文件夹（dir）之一")
	}
	opts := s.assistantFilesOptions()
	if opts.Signer == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "文件下载暂不可用")
	}
	me := c.Principal.UserID
	dir, avail, err := s.assistantWorkspaceFor(ctx, me, false)
	if err != nil {
		return nil, err
	}
	if !avail {
		return nil, contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法下载工作区文件")
	}
	now := s.d.Now()
	claims := workspaceTokenClaims{User: me}
	out := assistantFileDownloadOut{}
	var auditArgs map[string]any
	if in.Path != "" {
		rel, err := cleanWorkspaceViewPath(in.Path) // 也可下载归档区的完整输出（ADR-360）
		if err != nil {
			return nil, err
		}
		root, err := openWorkspaceRoot(dir)
		if errors.Is(err, errWorkspaceMissing) {
			return nil, errFileNotFound()
		}
		if err != nil {
			return nil, err
		}
		fi, err := statWorkspaceRegular(root, rel)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		claims.Kind, claims.Path = workspaceTokenFile, rel
		out.Name, out.Bytes, out.Files = path.Base(rel), fi.Size(), 1
		auditArgs = map[string]any{"path": rel}
	} else {
		paths := in.Paths
		if in.Dir != "" {
			paths = []string{in.Dir}
			auditArgs = map[string]any{"dir": in.Dir}
		} else {
			auditArgs = map[string]any{"paths": in.Paths}
		}
		entries, err := s.workspaceZipEntries(ctx, dir, me, paths, opts.ZipMaxBytes)
		if err != nil {
			return nil, err
		}
		var total int64
		for _, en := range entries {
			total += en.Size
		}
		clean := make([]string, 0, len(paths))
		for _, p := range paths {
			cp, _ := cleanWorkspacePath(p)
			clean = append(clean, cp)
		}
		claims.Kind, claims.Paths = workspaceTokenZip, clean
		claims.Name = workspaceZipName(clean, now, s.d.Location)
		out.Name, out.Bytes, out.Files, out.Zip = claims.Name, total, len(entries), true
	}
	tok, exp := issueWorkspaceToken(opts.Signer, claims, now)
	out.URL, out.ExpiresAt = "/agent/files/"+tok, exp
	args, _ := json.Marshal(auditArgs)
	summary := map[string]any{"name": out.Name, "bytes": out.Bytes, "files": out.Files}
	if err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: platformSession(c)}, func(ctx context.Context, tx pgx.Tx) error {
		return s.writeAudit(ctx, tx, c, auditOK, args, summary, 0)
	}); err != nil {
		return nil, mapDBError(err)
	}
	return result(out), nil
}
