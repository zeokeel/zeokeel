package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 应用导出包 v2 的附件（第 15.2 节）：导出已关联的 ready 文件的元数据与内容，导入时按新应用 key 写入对象、
// files 与 file_link（文件 ID、对象与字段稳定 ID 保持不变，记录中的文件引用因此仍然有效）。

// BundleLink 是附件与记录的一条关联。
type BundleLink struct {
	ObjectID string    `json:"objectId"`
	RecordID uuid.UUID `json:"recordId"`
	FieldID  string    `json:"fieldId"`
}

// BundleFile 是导出包中一个附件的元数据。
type BundleFile struct {
	ID            uuid.UUID    `json:"id"`
	SHA256        string       `json:"sha256"`
	Size          int64        `json:"size"`
	MIME          string       `json:"mime"`
	Name          string       `json:"name"`
	ObjectID      string       `json:"objectId"`
	FieldID       string       `json:"fieldId"`
	TextStatus    *string      `json:"textStatus,omitempty"`
	ExtractedText *string      `json:"extractedText,omitempty"`
	UploadedBy    uuid.UUID    `json:"uploadedBy"`
	CreatedAt     time.Time    `json:"createdAt"`
	Links         []BundleLink `json:"links"`
}

// BundleFiles 返回应用中已关联到记录的 ready 文件（按 ID 排序，含关联）。未关联的文件（上传中、导出结果）不导出。
func (s *Service) BundleFiles(ctx context.Context, app string) ([]BundleFile, error) {
	var out []BundleFile
	err := s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		rows, err := tx.Query(ctx, `SELECT f.id, f.sha256, f.size, f.mime, f.name, f.object_id, f.field_id, f.text_status, f.extracted_text,
  f.uploaded_by, f.created_at,
  jsonb_agg(jsonb_build_object('objectId', l.object_id, 'recordId', l.record_id, 'fieldId', l.field_id)
    ORDER BY l.object_id, l.record_id, l.field_id)
FROM `+sys+`.files f JOIN `+sys+`.file_link l ON l.file_id = f.id
WHERE f.status = $1 GROUP BY f.id ORDER BY f.id`, StatusReady)
		if err != nil {
			return fmt.Errorf("读取附件: %w", err)
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (BundleFile, error) {
			var f BundleFile
			err := r.Scan(&f.ID, &f.SHA256, &f.Size, &f.MIME, &f.Name, &f.ObjectID, &f.FieldID, &f.TextStatus, &f.ExtractedText,
				&f.UploadedBy, &f.CreatedAt, &f.Links)
			return f, err
		})
		if err != nil {
			return fmt.Errorf("读取附件: %w", err)
		}
		return nil
	})
	return out, err
}

// OpenObject 打开应用 app 中内容哈希为 sha 的对象。
func (s *Service) OpenObject(ctx context.Context, app, sha string) (io.ReadCloser, error) {
	k := ObjectKey{App: app, SHA256: sha}
	if err := k.Validate(); err != nil {
		return nil, contract.Wrap(contract.CodeValidationFailed, err, "附件哈希无效")
	}
	rc, err := s.d.Store.Open(ctx, k)
	if err != nil {
		return nil, fmt.Errorf("打开附件 %s: %w", sha, err)
	}
	return rc, nil
}

// PutObject 把内容写入应用 app 的存储：先落临时文件并校验长度与 SHA-256 与声明一致，不一致时不写入。
func (s *Service) PutObject(ctx context.Context, app, sha string, size int64, body io.Reader) error {
	k := ObjectKey{App: app, SHA256: sha}
	if err := k.Validate(); err != nil {
		return contract.Wrap(contract.CodeValidationFailed, err, "附件哈希无效")
	}
	tmp, err := os.CreateTemp(s.d.TempDir, "zeokeel-import-*")
	if err != nil {
		return fmt.Errorf("创建临时文件: %w", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), ctxReader{ctx, io.LimitReader(body, size+1)})
	if err != nil {
		return fmt.Errorf("读取附件内容: %w", err)
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return contract.Errorf(contract.CodeValidationFailed, "附件 %s 的内容与哈希或长度不一致", sha)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("读取临时文件: %w", err)
	}
	return s.d.Store.Put(ctx, k, tmp, n)
}

// InsertFile 在 tx 中写入一个 ready 文件行及其关联（导入；对象须已由 PutObject 写入）。tx 可以是应用 rw 或 migrator 事务。
func (s *Service) InsertFile(ctx context.Context, tx pgx.Tx, app string, f BundleFile) error {
	k := ObjectKey{App: app, SHA256: f.SHA256}
	if err := k.Validate(); err != nil {
		return contract.Wrap(contract.CodeValidationFailed, err, "附件哈希无效")
	}
	sys := "app_" + app + "_sys"
	if _, err := tx.Exec(ctx, `INSERT INTO `+sys+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, text_status,
  extracted_text, uploaded_by, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		f.ID, f.SHA256, f.Size, f.MIME, SanitizeName(f.Name), f.ObjectID, f.FieldID, s.d.Store.Backend(), StatusReady, f.TextStatus,
		f.ExtractedText, f.UploadedBy, f.CreatedAt); err != nil {
		return fmt.Errorf("写入附件 %s: %w", f.ID, err)
	}
	for _, l := range f.Links {
		if _, err := tx.Exec(ctx, `INSERT INTO `+sys+`.file_link (file_id, object_id, record_id, field_id) VALUES ($1, $2, $3, $4)`,
			f.ID, l.ObjectID, l.RecordID, l.FieldID); err != nil {
			return fmt.Errorf("写入附件关联 %s: %w", f.ID, err)
		}
	}
	return nil
}

// DeleteObjectIfUnused 在持有第 13.1.1 节对象锁的事务中确认没有文件行引用后删除对象（清理导入时暂存的导出包）。
func (s *Service) DeleteObjectIfUnused(ctx context.Context, app, sha string) error {
	k := ObjectKey{App: app, SHA256: sha}
	if err := k.Validate(); err != nil {
		return contract.Wrap(contract.CodeValidationFailed, err, "附件哈希无效")
	}
	return s.tx(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, sys string) error {
		if err := lockObject(ctx, tx, app, sha); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+sys+`.files WHERE sha256 = $1)`, sha).Scan(&used); err != nil {
			return fmt.Errorf("检查附件引用: %w", err)
		}
		if used {
			return nil
		}
		return s.d.Store.Delete(ctx, k)
	})
}
