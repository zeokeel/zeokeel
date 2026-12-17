package files

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 默认值（第 13.1.3 节）。
const (
	DefaultFieldMaxSize = 100 << 20 // 字段未声明 maxSize 时
	MaxInlineContent    = 5 << 20   // contentBase64 一步上传上限
	OrphanAfter         = 24 * time.Hour
	DeleteOrphanAfter   = 7 * 24 * time.Hour
)

// files.status 的取值。
const (
	StatusUploading = "uploading"
	StatusReady     = "ready"
	StatusOrphan    = "orphan"
	StatusDeleted   = "deleted"
)

// DefaultMIMEAllowlist 是配置 files.mime_allowlist 的默认值（第 15.1 节）。
var DefaultMIMEAllowlist = []string{
	"image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain", "text/csv",
	mimeDocx, mimeXlsx, mimePptx,
}

// Target 是上传目标字段的约束（由 Visibility.UploadTarget 从快照解析）。
type Target struct {
	ObjectID string   // 对象稳定 ID
	FieldID  string   // 字段稳定 ID（file / multifile）
	MaxSize  int64    // x-zeokeel-file.maxSize；0 表示缺省 100 MiB
	Accept   []string // x-zeokeel-file.accept；空表示平台白名单。支持 "image/*"
}

// Link 是 file_link 的一行。
type Link struct {
	FileID   uuid.UUID
	ObjectID string
	RecordID uuid.UUID
	FieldID  string
}

// Visibility 由 data 实现、cmd/zeokeel 注入（第 3.3 节注入边 files → data）。
type Visibility interface {
	// UploadTarget 解析 object.field（对象名、字段名）并判定上传权限（第 8.11 节、第 13.1.3 节第 1 步）：
	// 对象有授予 create 或 update 的条目，字段是 file / multifile 且在其中至少一个条目中可写
	// （authz.Policy.FileUploadAllowed）。对象或字段不存在返回 invalid_input，无权返回 forbidden。
	// field 为空表示导入文件（purpose: import，第 13.1.3 节）：要求对象有授予 create 的条目，Target 的 ObjectID、FieldID 为空。
	UploadTarget(ctx context.Context, app string, p *contract.Principal, object, field string) (*Target, error)
	// LinksReadable 报告调用者对至少一条引用记录可读、且该记录上的关联字段对其可读
	// （file_link + 行级 + 字段级，第 13.1.4 节第 1 步、第 8.8 节读规则第 1、2 条）。
	LinksReadable(ctx context.Context, app string, p *contract.Principal, links []Link) (bool, error)
}

// DownloadAudit 是一次下载（第 13.1.4 节第 5 步：每次下载写审计）。
type DownloadAudit struct {
	FileID uuid.UUID
	UserID uuid.UUID
	Name   string
	Size   int64
	MIME   string
}

// Auditor 写下载审计；TableAuditor 是写入 app_<key>_sys.audit 的实现。
type Auditor interface {
	Download(ctx context.Context, app string, a DownloadAudit) error
}

// Deps 是 Service 的依赖。
type Deps struct {
	DB         store.Beginner // runtime 池；事务以 zeokeel_app_<key>_rw 执行
	Store      Store
	Signer     *crypto.Signer // 平台签名密钥（用途 file）
	Visibility Visibility
	Audit      Auditor // 可选
	// OnTextExtracted 可选：文本提取完成且文件已关联时调用（cmd/zeokeel 接到 search 重建 file: 行，第 13.1.6 节）。
	OnTextExtracted func(ctx context.Context, app string, fileID uuid.UUID, links []Link) error
	// EnqueueExtraction 可选：在上传完成的事务 tx 中入队文本提取任务（处理器调用 RunExtraction，第 13.1.6 节）；
	// 实现须按文件去重（cmd/zeokeel 用任务队列的 unique_key）。为空时只能由调用方直接执行 RunExtraction。
	EnqueueExtraction func(ctx context.Context, tx pgx.Tx, app string, fileID uuid.UUID) error
	// MaxSize 是平台上限 files.max_size；0 表示 100 MiB。
	MaxSize int64
	// Allowlist 返回当前 MIME 白名单（配置默认值，platform.setting 可覆盖）；nil 时用 DefaultMIMEAllowlist。
	Allowlist func(ctx context.Context) ([]string, error)
	// PublicURL 是独立文件域名 files.public_url（可选）；ServerURL 是 server.public_url。
	PublicURL string
	ServerURL string
	TempDir   string // 上传临时文件目录；空为系统默认
	Now       func() time.Time
	NewID     func() uuid.UUID
}

// Service 实现附件上传、下载、关联校验、孤儿清理与文本提取（第 13.1 节）。
type Service struct {
	d          Deps
	publicHost string
}

// New 创建 Service。
func New(d Deps) (*Service, error) {
	if d.DB == nil || d.Store == nil || d.Signer == nil || d.Visibility == nil {
		return nil, errors.New("files: DB、Store、Signer、Visibility 必填")
	}
	if d.MaxSize <= 0 {
		d.MaxSize = DefaultFieldMaxSize
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewID == nil {
		d.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	d.PublicURL = strings.TrimRight(d.PublicURL, "/")
	d.ServerURL = strings.TrimRight(d.ServerURL, "/")
	s := &Service{d: d}
	if d.PublicURL != "" {
		u, err := url.Parse(d.PublicURL)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("files.public_url 无效: %q", d.PublicURL)
		}
		s.publicHost = u.Host
	}
	return s, nil
}

func (s *Service) now() time.Time { return s.d.Now() }

// baseURL 是 uploadUrl / downloadUrl 的前缀：配置了文件域名时为文件域名，否则为主站（可为空，即相对路径）。
func (s *Service) fileURL(app string, id uuid.UUID) string {
	base := s.d.PublicURL
	if base == "" {
		base = s.d.ServerURL
	}
	return base + "/files/" + app + "/" + id.String()
}

// tx 以应用 rw 角色执行（files、file_link 没有 RLS）；与 search 共用 store.AppTx。
func (s *Service) tx(ctx context.Context, app string, user uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, sys string) error) error {
	return store.AppTx(ctx, s.d.DB, app, user, fn)
}

// fileRow 是 files 表的一行（不含提取文本）。
type fileRow struct {
	ID         uuid.UUID
	SHA256     string
	Size       int64
	MIME       string
	Name       string
	ObjectID   string
	FieldID    string
	Backend    string
	Status     string
	TextStatus *string
	UploadedBy uuid.UUID
	CreatedAt  time.Time
}

const fileCols = `id, sha256, size, mime, name, object_id, field_id, backend, status, text_status, uploaded_by, created_at`

func scanFile(row pgx.Row) (*fileRow, error) {
	var f fileRow
	err := row.Scan(&f.ID, &f.SHA256, &f.Size, &f.MIME, &f.Name, &f.ObjectID, &f.FieldID, &f.Backend, &f.Status, &f.TextStatus, &f.UploadedBy, &f.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取文件元数据: %w", err)
	}
	return &f, nil
}

func loadFile(ctx context.Context, tx pgx.Tx, sys string, id uuid.UUID, lock string) (*fileRow, error) {
	return scanFile(tx.QueryRow(ctx, `SELECT `+fileCols+` FROM `+sys+`.files WHERE id = $1 `+lock, id))
}

func loadLinks(ctx context.Context, tx pgx.Tx, sys string, id uuid.UUID) ([]Link, error) {
	rows, err := tx.Query(ctx, `SELECT file_id, object_id, record_id, field_id FROM `+sys+`.file_link WHERE file_id = $1 ORDER BY object_id, record_id, field_id`, id)
	if err != nil {
		return nil, fmt.Errorf("读取文件关联: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Link, error) {
		var l Link
		err := r.Scan(&l.FileID, &l.ObjectID, &l.RecordID, &l.FieldID)
		return l, err
	})
}

// lockObject 取得第 13.1.1 节的 advisory lock（物理删除与上传完成互斥）。
func lockObject(ctx context.Context, tx pgx.Tx, app, sha string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('zeokeel:file:' || $1 || ':' || $2, 0))`, app, sha)
	if err != nil {
		return fmt.Errorf("取得文件锁: %w", err)
	}
	return nil
}

// readable 判定文件对调用者可读（第 13.1.4 节第 1 步）：未关联时只有上传者；已关联时按记录与字段可读性。
func (s *Service) readable(ctx context.Context, tx pgx.Tx, sys, app string, p *contract.Principal, f *fileRow) (bool, error) {
	links, err := loadLinks(ctx, tx, sys, f.ID)
	if err != nil {
		return false, err
	}
	if len(links) == 0 {
		return f.UploadedBy == p.UserID, nil
	}
	return s.d.Visibility.LinksReadable(ctx, app, p, links)
}

// readableFile 加载 ready 状态且对调用者可读的文件；否则 not_found（不泄露存在性）。
func (s *Service) readableFile(ctx context.Context, app string, p *contract.Principal, id uuid.UUID) (*fileRow, error) {
	var out *fileRow
	err := s.tx(ctx, app, p.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		f, err := loadFile(ctx, tx, sys, id, "")
		if err != nil {
			return err
		}
		if f == nil || f.Status != StatusReady {
			return contract.Errorf(contract.CodeNotFound, "文件不存在或不可读")
		}
		ok, err := s.readable(ctx, tx, sys, app, p, f)
		if err != nil {
			return err
		}
		if !ok {
			return contract.Errorf(contract.CodeNotFound, "文件不存在或不可读")
		}
		out = f
		return nil
	})
	return out, err
}

// GetResult 是 file.get 的结果（第 13.1.4 节第 2 步）。
type GetResult struct {
	FileID        uuid.UUID `json:"fileId"`
	Name          string    `json:"name"`
	Size          int64     `json:"size"`
	MIME          string    `json:"mime"`
	DownloadURL   string    `json:"downloadUrl"`
	DownloadToken string    `json:"downloadToken"`
	ExpiresAt     time.Time `json:"expiresAt"`
	// PreviewURL 只对图片（不含 SVG）与 PDF 提供：令牌在 query string 中（P1，第 13.1.5 节）。
	PreviewURL string `json:"previewUrl,omitempty"`
}

// Get 实现 <app>.file.get：校验可读并签发 60 秒下载令牌。
func (s *Service) Get(ctx context.Context, app string, p *contract.Principal, id uuid.UUID) (*GetResult, error) {
	f, err := s.readableFile(ctx, app, p, id)
	if err != nil {
		return nil, err
	}
	tok, exp := IssueToken(s.d.Signer, f.ID, p.UserID, KindDownload, s.now())
	r := &GetResult{FileID: f.ID, Name: f.Name, Size: f.Size, MIME: f.MIME, DownloadURL: s.fileURL(app, f.ID), DownloadToken: tok, ExpiresAt: exp}
	if Previewable(f.MIME) {
		r.PreviewURL = r.DownloadURL + "/preview?token=" + url.QueryEscape(tok)
	}
	return r, nil
}

// TextResult 是 file.extract_text 的结果。
type TextResult struct {
	FileID uuid.UUID `json:"fileId"`
	Status string    `json:"status"` // none | pending | done | failed | unsupported
	Text   string    `json:"text"`
}

// ExtractedText 实现 <app>.file.extract_text（P1）：权限与 file.get 相同，返回 files.extracted_text。
func (s *Service) ExtractedText(ctx context.Context, app string, p *contract.Principal, id uuid.UUID) (*TextResult, error) {
	f, err := s.readableFile(ctx, app, p, id)
	if err != nil {
		return nil, err
	}
	r := &TextResult{FileID: f.ID, Status: TextNone}
	if f.TextStatus != nil {
		r.Status = *f.TextStatus
	}
	err = s.tx(ctx, app, p.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		if r.Status == TextPending && s.d.EnqueueExtraction != nil {
			// 补入队（例如入队能力接入之前上传的文件）；队列按文件去重
			if err := s.d.EnqueueExtraction(ctx, tx, app, f.ID); err != nil {
				return fmt.Errorf("入队文本提取: %w", err)
			}
		}
		var t *string
		if err := tx.QueryRow(ctx, `SELECT extracted_text FROM `+sys+`.files WHERE id = $1`, id).Scan(&t); err != nil {
			return fmt.Errorf("读取提取文本: %w", err)
		}
		if t != nil {
			r.Text = *t
		}
		return nil
	})
	return r, err
}

// CheckFiles 实现 data.Linker 的校验（第 13.1.3 节第 5 步），在写入管道的事务 tx 中执行：
// 每个文件 status = ready；上传者为 userID 或该文件已对其可读；files.object_id / field_id 等于目标。
// 读取 files 行使用 FOR SHARE（与孤儿标记互斥）。任一不满足返回 validation_failed。
func (s *Service) CheckFiles(ctx context.Context, tx pgx.Tx, app, objectID, fieldID string, userID uuid.UUID, fileIDs []uuid.UUID) error {
	if len(fileIDs) == 0 {
		return nil
	}
	names, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	sys := names.SysSchema
	rows, err := tx.Query(ctx, `SELECT `+fileCols+` FROM `+sys+`.files WHERE id = ANY($1) ORDER BY id FOR SHARE`, fileIDs)
	if err != nil {
		return fmt.Errorf("读取文件: %w", err)
	}
	found := map[uuid.UUID]*fileRow{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			rows.Close()
			return err
		}
		found[f.ID] = f
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("读取文件: %w", err)
	}
	var bad []contract.FieldError
	fail := func(id uuid.UUID, reason, msg string) {
		bad = append(bad, contract.FieldError{Field: fieldID, Reason: reason, Message: id.String() + ": " + msg})
	}
	p := &contract.Principal{UserID: userID}
	for _, id := range fileIDs {
		f := found[id]
		switch {
		case f == nil:
			fail(id, "file_not_found", "文件不存在")
		case f.Status != StatusReady:
			fail(id, "file_not_ready", "文件未上传完成或已失效")
		case f.ObjectID != objectID || f.FieldID != fieldID:
			fail(id, "file_field_mismatch", "文件上传时声明的目标字段与本字段不一致")
		case f.UploadedBy != userID:
			ok, err := s.readable(ctx, tx, sys, app, p, f)
			if err != nil {
				return err
			}
			if !ok {
				fail(id, "file_not_found", "文件不存在")
			}
		}
	}
	if len(bad) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "附件校验失败")
		e.FieldErrors = bad
		return e
	}
	return nil
}

// ReleaseUnlinked 在调用方事务中把不再被任何 file_link 引用的 ready 文件标记为 orphan（第 13.1.2、13.1.3 节第 6 步）。
// 写入管道第 12 步移除关联后、记录物理删除清理时调用。
func (s *Service) ReleaseUnlinked(ctx context.Context, tx pgx.Tx, app string, fileIDs []uuid.UUID) error {
	if len(fileIDs) == 0 {
		return nil
	}
	names, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	sys := names.SysSchema
	_, err = tx.Exec(ctx, `UPDATE `+sys+`.files f SET status = 'orphan', orphan_since = $2
		WHERE f.id = ANY($1) AND f.status = 'ready'
		  AND NOT EXISTS (SELECT 1 FROM `+sys+`.file_link l WHERE l.file_id = f.id)`, fileIDs, s.now())
	if err != nil {
		return fmt.Errorf("标记孤儿文件: %w", err)
	}
	return nil
}

// errInvalid 构造 validation_failed。
func errInvalid(field, reason, msg string) error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}
