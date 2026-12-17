package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// OpenInfo 是 Open 返回的文件信息。
type OpenInfo struct {
	Name string
	MIME string
	Size int64
}

// Open 打开用户 user 上传（或导出生成）的 ready 文件，供导入任务读取（data.FileStore）。
// 文件不存在、未完成上传或不属于该用户时返回 not_found。调用方负责关闭返回的 ReadCloser。
func (s *Service) Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, *OpenInfo, error) {
	var f *fileRow
	err := s.tx(ctx, app, user, func(ctx context.Context, tx pgx.Tx, sys string) error {
		var err error
		f, err = loadFile(ctx, tx, sys, id, "")
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if f == nil || f.Status != StatusReady || f.UploadedBy != user {
		return nil, nil, contract.Errorf(contract.CodeNotFound, "文件不存在或不可读")
	}
	rc, err := s.d.Store.Open(ctx, ObjectKey{App: app, SHA256: f.SHA256})
	if err != nil {
		return nil, nil, fmt.Errorf("打开文件: %w", err)
	}
	return rc, &OpenInfo{Name: f.Name, MIME: f.MIME, Size: f.Size}, nil
}

// SaveExport 保存导出任务生成的文件（data.FileStore）：直接创建 ready 文件行，归属 user，
// 不关联任何记录字段（object_id / field_id 为空），因此只有 user 本人可以下载；
// 与普通未关联文件一样，24 小时后由 Sweep 标记为孤儿。
func (s *Service) SaveExport(ctx context.Context, app string, user uuid.UUID, name, mime string, r io.Reader) (uuid.UUID, error) {
	tmp, err := os.CreateTemp(s.d.TempDir, "zeokeel-export-*")
	if err != nil {
		return uuid.Nil, fmt.Errorf("创建临时文件: %w", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), ctxReader{ctx, r})
	if err != nil {
		return uuid.Nil, fmt.Errorf("写入导出文件: %w", err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	id := s.d.NewID()
	now := s.now()
	err = s.tx(ctx, app, user, func(ctx context.Context, tx pgx.Tx, sys string) error {
		if err := lockObject(ctx, tx, app, sum); err != nil {
			return err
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
		_, err = tx.Exec(ctx, `INSERT INTO `+sys+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, text_status, uploaded_by, created_at)
			VALUES ($1, $2, $3, $4, $5, '', '', $6, 'ready', $7, $8, $9)`,
			id, sum, n, baseMIME(mime), SanitizeName(name), s.d.Store.Backend(), TextUnsupported, user, now)
		if err != nil {
			return fmt.Errorf("创建导出文件行: %w", err)
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}
