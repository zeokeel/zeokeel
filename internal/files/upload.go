package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// UploadInput 是 <app>.file.upload 的输入（第 13.1.3 节第 1 步）。
type UploadInput struct {
	Object        string `json:"object"`
	Field         string `json:"field"`
	Name          string `json:"name"`
	Size          int64  `json:"size"`
	MIME          string `json:"mime"`
	SHA256        string `json:"sha256,omitempty"`
	ContentBase64 string `json:"contentBase64,omitempty"`
	// Purpose 为 import 时上传导入文件（第 13.1.3 节，ADR-054）：不传 Field，目标由 Visibility.UploadTarget(object, "") 给出。
	Purpose string `json:"purpose,omitempty"`
}

// PurposeImport 是导入文件的上传用途。
const PurposeImport = "import"

// UploadResult 是 file.upload 的结果。一步上传（contentBase64）时不返回上传 URL 与令牌。
type UploadResult struct {
	FileID      uuid.UUID `json:"fileId"`
	Status      string    `json:"status"`
	UploadURL   string    `json:"uploadUrl,omitempty"`
	UploadToken string    `json:"uploadToken,omitempty"`
	ExpiresAt   time.Time `json:"expiresAt,omitzero"`
}

var hexSHA = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// mimeAllowed 报告 mime 是否在列表中（支持 "type/*"）。
func mimeAllowed(list []string, mime string) bool {
	m := baseMIME(mime)
	for _, a := range list {
		a = baseMIME(a)
		if a == m || (strings.HasSuffix(a, "/*") && strings.HasPrefix(m, strings.TrimSuffix(a, "*"))) {
			return true
		}
	}
	return false
}

func (s *Service) allowlist(ctx context.Context) ([]string, error) {
	if s.d.Allowlist == nil {
		return DefaultMIMEAllowlist, nil
	}
	l, err := s.d.Allowlist(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 MIME 白名单: %w", err)
	}
	return l, nil
}

// Upload 实现 <app>.file.upload：校验并创建 status = uploading 的文件行，返回上传 URL 与 1 小时的上传令牌；
// 带 contentBase64（≤ 5 MiB）时在同一请求内完成第 2–4 步。
func (s *Service) Upload(ctx context.Context, app string, p *contract.Principal, in UploadInput) (*UploadResult, error) {
	switch in.Purpose {
	case "", "attachment":
		if in.Field == "" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "object、field、name、mime 必填")
		}
	case PurposeImport:
		if in.Field != "" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "导入文件不能指定 field")
		}
	default:
		return nil, contract.Errorf(contract.CodeInvalidInput, "purpose 只能是 attachment 或 import")
	}
	if in.Object == "" || in.Name == "" || in.MIME == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "object、name、mime 必填")
	}
	if in.Size < 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "size 不能为负数")
	}
	if in.SHA256 != "" && !hexSHA.MatchString(in.SHA256) {
		return nil, contract.Errorf(contract.CodeInvalidInput, "sha256 必须是 64 位十六进制")
	}
	var content []byte
	if in.ContentBase64 != "" {
		var err error
		if content, err = base64.StdEncoding.DecodeString(in.ContentBase64); err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "contentBase64 不是合法的 Base64")
		}
		if len(content) > MaxInlineContent {
			return nil, errInvalid("contentBase64", "too_large", "contentBase64 只用于 5 MiB 以内的小文件，请改用 uploadUrl 上传")
		}
		if int64(len(content)) != in.Size {
			return nil, errInvalid("size", "size_mismatch", "contentBase64 的长度与 size 不符")
		}
	}
	t, err := s.d.Visibility.UploadTarget(ctx, app, p, in.Object, in.Field)
	if err != nil {
		return nil, err
	}
	limit := t.MaxSize
	if limit <= 0 {
		limit = DefaultFieldMaxSize
	}
	limit = min(limit, s.d.MaxSize)
	if in.Size > limit {
		return nil, errInvalid("size", "too_large", fmt.Sprintf("文件大小超过上限 %d 字节", limit))
	}
	accept := t.Accept
	if len(accept) == 0 {
		if accept, err = s.allowlist(ctx); err != nil {
			return nil, err
		}
	}
	if !mimeAllowed(accept, in.MIME) {
		return nil, errInvalid("mime", "mime_not_allowed", "不允许上传该类型的文件: "+baseMIME(in.MIME))
	}
	id := s.d.NewID()
	now := s.now()
	err = s.tx(ctx, app, p.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+sys+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, uploaded_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'uploading', $9, $10)`,
			id, strings.ToLower(in.SHA256), in.Size, baseMIME(in.MIME), SanitizeName(in.Name), t.ObjectID, t.FieldID, s.d.Store.Backend(), p.UserID, now)
		if err != nil {
			return fmt.Errorf("创建文件行: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if content != nil {
		if err := s.receive(ctx, app, id, p.UserID, bytes.NewReader(content)); err != nil {
			return nil, err
		}
		return &UploadResult{FileID: id, Status: StatusReady}, nil
	}
	tok, exp := IssueToken(s.d.Signer, id, p.UserID, KindUpload, now)
	return &UploadResult{FileID: id, Status: StatusUploading, UploadURL: s.fileURL(app, id), UploadToken: tok, ExpiresAt: exp}, nil
}

// Receive 处理 PUT <uploadUrl>（第 13.1.3 节第 2–4 步）。令牌无效、用户不是上传者或文件不是 uploading 时返回 ErrBadToken。
func (s *Service) Receive(ctx context.Context, app string, fileID uuid.UUID, token string, body io.Reader) error {
	c, err := VerifyToken(s.d.Signer, token, fileID, KindUpload, s.now())
	if err != nil {
		return err
	}
	return s.receive(ctx, app, fileID, c.UserID, body)
}

// compatibleMIME 报告检测结果与声明是否一致。单列 CSV 等无法与纯文本区分，声明 text/csv 时接受检测为 text/plain。
func compatibleMIME(detected *mimetype.MIME, declared string) bool {
	d := baseMIME(declared)
	if detected.Is(d) {
		return true
	}
	return d == "text/csv" && detected.Is("text/plain")
}

func (s *Service) receive(ctx context.Context, app string, fileID, userID uuid.UUID, body io.Reader) error {
	var f *fileRow
	err := s.tx(ctx, app, userID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		var err error
		f, err = loadFile(ctx, tx, sys, fileID, "")
		return err
	})
	if err != nil {
		return err
	}
	if f == nil || f.Status != StatusUploading || f.UploadedBy != userID {
		return ErrBadToken
	}
	// 第 3 步：流式写入临时文件，同时计算 SHA-256。
	tmp, err := os.CreateTemp(s.d.TempDir, "zeokeel-upload-*")
	if err != nil {
		return fmt.Errorf("创建临时文件: %w", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(ctxReader{ctx, body}, f.Size+1))
	if err != nil {
		return fmt.Errorf("接收上传内容: %w", err)
	}
	if n != f.Size {
		return errInvalid("size", "size_mismatch", fmt.Sprintf("上传内容长度与声明的 %d 字节不符", f.Size))
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if f.SHA256 != "" && f.SHA256 != sum {
		return errInvalid("sha256", "hash_mismatch", "上传内容的 SHA-256 与声明不符")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("读取临时文件: %w", err)
	}
	detected, err := mimetype.DetectReader(tmp)
	if err != nil {
		return fmt.Errorf("检测文件类型: %w", err)
	}
	if !compatibleMIME(detected, f.MIME) {
		return errInvalid("mime", "mime_mismatch", fmt.Sprintf("文件内容类型（%s）与声明（%s）不符", baseMIME(detected.String()), f.MIME))
	}
	textStatus := TextUnsupported
	if Extractable(f.MIME) {
		textStatus = TextPending
	}
	// 第 4 步：在 13.1.1 的锁内写入存储并置为 ready（与孤儿物理删除互斥）。
	return s.tx(ctx, app, userID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		if err := lockObject(ctx, tx, app, sum); err != nil {
			return err
		}
		cur, err := loadFile(ctx, tx, sys, fileID, "FOR UPDATE")
		if err != nil {
			return err
		}
		if cur == nil || cur.Status != StatusUploading {
			return ErrBadToken
		}
		key := ObjectKey{App: app, SHA256: sum}
		ok, err := s.d.Store.Exists(ctx, key)
		if err != nil {
			return err
		}
		if !ok {
			if _, err := tmp.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("读取临时文件: %w", err)
			}
			if err := s.d.Store.Put(ctx, key, tmp, n); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE `+sys+`.files SET status = 'ready', sha256 = $2, size = $3, text_status = $4 WHERE id = $1`,
			fileID, sum, n, textStatus)
		if err != nil {
			return fmt.Errorf("更新文件状态: %w", err)
		}
		if textStatus == TextPending && s.d.EnqueueExtraction != nil {
			if err := s.d.EnqueueExtraction(ctx, tx, app, fileID); err != nil {
				return fmt.Errorf("入队文本提取: %w", err)
			}
		}
		return nil
	})
}

// SweepResult 是一次孤儿清理的结果。
type SweepResult struct {
	Orphaned int
	Deleted  int
}

// Sweep 执行孤儿清理（第 13.1.3 节第 6 步，每天 04:30）：上传后 24 小时仍未关联（含关联已全部移除）的
// uploading / ready 文件标记为 orphan；orphan 超过 7 天置为 deleted，并在 13.1.1 的锁内确认无其他引用后物理删除。
func (s *Service) Sweep(ctx context.Context, app string) (SweepResult, error) {
	var res SweepResult
	now := s.now()
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		// 先锁定候选行（与关联校验的 FOR SHARE 互斥），再用新快照复查无关联，避免把刚关联的文件标记为孤儿。
		rows, err := tx.Query(ctx, `SELECT f.id FROM `+sys+`.files f
			WHERE f.status IN ('uploading', 'ready') AND f.created_at < $1
			  AND NOT EXISTS (SELECT 1 FROM `+sys+`.file_link l WHERE l.file_id = f.id)
			FOR UPDATE OF f`, now.Add(-OrphanAfter))
		if err != nil {
			return fmt.Errorf("查找孤儿文件: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("查找孤儿文件: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE `+sys+`.files f SET status = 'orphan', orphan_since = $2
			WHERE f.id = ANY($1) AND f.status IN ('uploading', 'ready')
			  AND NOT EXISTS (SELECT 1 FROM `+sys+`.file_link l WHERE l.file_id = f.id)`, ids, now)
		if err != nil {
			return fmt.Errorf("标记孤儿文件: %w", err)
		}
		res.Orphaned = int(tag.RowsAffected())
		return nil
	})
	if err != nil {
		return res, err
	}
	type victim struct {
		id  uuid.UUID
		sha string
	}
	var victims []victim
	err = s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		rows, err := tx.Query(ctx, `SELECT id, sha256 FROM `+sys+`.files WHERE status = 'orphan' AND orphan_since < $1 ORDER BY id`, now.Add(-DeleteOrphanAfter))
		if err != nil {
			return fmt.Errorf("查找过期孤儿: %w", err)
		}
		victims, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (victim, error) {
			var v victim
			return v, r.Scan(&v.id, &v.sha)
		})
		return err
	})
	if err != nil {
		return res, err
	}
	for _, v := range victims {
		err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
			if v.sha != "" {
				if err := lockObject(ctx, tx, app, v.sha); err != nil {
					return err
				}
			}
			tag, err := tx.Exec(ctx, `UPDATE `+sys+`.files SET status = 'deleted', extracted_text = NULL
				WHERE id = $1 AND status = 'orphan' AND orphan_since < $2`, v.id, now.Add(-DeleteOrphanAfter))
			if err != nil {
				return fmt.Errorf("删除孤儿文件: %w", err)
			}
			if tag.RowsAffected() == 0 || v.sha == "" {
				return nil
			}
			res.Deleted++
			var refs int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+sys+`.files WHERE sha256 = $1 AND status IN ('uploading', 'ready', 'orphan')`, v.sha).Scan(&refs); err != nil {
				return fmt.Errorf("检查对象引用: %w", err)
			}
			if refs > 0 {
				return nil
			}
			return s.d.Store.Delete(ctx, ObjectKey{App: app, SHA256: v.sha})
		})
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// RunExtraction 是文本提取后台任务的处理器（第 13.1.6 节）：单文件超时 60 秒，结果写入 files.extracted_text；
// 提取完成且文件已关联时调用 OnTextExtracted（重建检索的 file: 行）。提取失败记为 failed，不返回错误。
func (s *Service) RunExtraction(ctx context.Context, app string, fileID uuid.UUID) error {
	var f *fileRow
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		var err error
		f, err = loadFile(ctx, tx, sys, fileID, "")
		return err
	})
	if err != nil || f == nil || f.Status != StatusReady {
		return err
	}
	status, text := s.extract(ctx, app, f)
	var links []Link
	err = s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		var t *string
		if status == TextDone {
			t = &text
		}
		if _, err := tx.Exec(ctx, `UPDATE `+sys+`.files SET text_status = $2, extracted_text = $3 WHERE id = $1 AND status = 'ready'`, fileID, status, t); err != nil {
			return fmt.Errorf("保存提取文本: %w", err)
		}
		if status == TextDone {
			var err error
			links, err = loadLinks(ctx, tx, sys, fileID)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(links) > 0 && s.d.OnTextExtracted != nil {
		return s.d.OnTextExtracted(ctx, app, fileID, links)
	}
	return nil
}

func (s *Service) extract(ctx context.Context, app string, f *fileRow) (status, text string) {
	if !Extractable(f.MIME) {
		return TextUnsupported, ""
	}
	ctx, cancel := context.WithTimeout(ctx, ExtractTimeoutSec*time.Second)
	defer cancel()
	rc, err := s.d.Store.Open(ctx, ObjectKey{App: app, SHA256: f.SHA256})
	if err != nil {
		return TextFailed, ""
	}
	defer rc.Close()
	// 解析器需要随机访问：复制到临时文件。
	tmp, err := os.CreateTemp(s.d.TempDir, "zeokeel-extract-*")
	if err != nil {
		return TextFailed, ""
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	n, err := io.Copy(tmp, ctxReader{ctx, rc})
	if err != nil {
		return TextFailed, ""
	}
	text, status, err = ExtractText(ctx, f.MIME, tmp, n, ExtractLimits{})
	if err != nil {
		return TextFailed, ""
	}
	return status, strings.ReplaceAll(text, "\x00", "") // PG text 不能包含 NUL
}

// isBadToken 报告错误是否应返回 401。
func isBadToken(err error) bool { return errors.Is(err, ErrBadToken) }
