package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 运维：附件完整性检查（zeokeel doctor --after-restore，第 15.5 节）与存储迁移（zeokeel files migrate，第 13.1.1 节）。

// MissingFile 是存储中缺少对象的 ready 文件。
type MissingFile struct {
	ID     uuid.UUID
	SHA256 string
	Name   string
}

// appTx 以应用 rw 角色（系统会话）执行。
func appTx(ctx context.Context, db store.Beginner, app string, readOnly bool, fn func(ctx context.Context, tx pgx.Tx, sys string) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	return store.InTx(ctx, db, store.TxOptions{Role: n.RWRole, Session: store.SystemSession(""), ReadOnly: readOnly},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, pgx.Identifier{n.SysSchema}.Sanitize()) })
}

// MissingReady 返回应用中 status = ready 但存储中不存在对象的文件（按 ID 排序）。
func MissingReady(ctx context.Context, db store.Beginner, st Store, app string) ([]MissingFile, error) {
	var rows []MissingFile
	err := appTx(ctx, db, app, true, func(ctx context.Context, tx pgx.Tx, sys string) error {
		r, err := tx.Query(ctx, `SELECT id, sha256, name FROM `+sys+`.files WHERE status = 'ready' ORDER BY id`)
		if err != nil {
			return fmt.Errorf("读取文件元数据: %w", err)
		}
		rows, err = pgx.CollectRows(r, func(r pgx.CollectableRow) (MissingFile, error) {
			var m MissingFile
			err := r.Scan(&m.ID, &m.SHA256, &m.Name)
			return m, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	checked := map[string]bool{}
	var out []MissingFile
	for _, m := range rows {
		ok, seen := checked[m.SHA256]
		if !seen {
			var err error
			if ok, err = st.Exists(ctx, ObjectKey{App: app, SHA256: m.SHA256}); err != nil {
				return nil, err
			}
			checked[m.SHA256] = ok
		}
		if !ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// MigrateFailure 是一个未能迁移的对象。
type MigrateFailure struct {
	SHA256 string
	Err    string
}

// MigrateStats 是一个应用的迁移结果。
type MigrateStats struct {
	Copied  int   // 本次复制的对象数
	Skipped int   // 目标中已存在且哈希正确的对象数
	Bytes   int64 // 本次复制的字节数
	Failed  []MigrateFailure
}

// MigrateApp 把应用的附件对象从 src 复制到 dst（第 13.1.1 节）：按内容哈希逐个复制，读取源对象时校验 SHA-256 与大小，
// 写入后从目标读回再校验一次；目标中已存在且哈希正确的对象跳过，因此可重复执行。
// 复制 uploading、ready、orphan 行引用的对象（deleted 的对象已物理删除）；uploading 行的源对象不存在时不算失败。
// 成功迁移的对象，其 files 行的 backend 改为 dst.Backend()。单个对象失败记入 Failed，不中断其余对象。
func MigrateApp(ctx context.Context, db store.Beginner, src, dst Store, app string) (*MigrateStats, error) {
	type obj struct {
		sha      string
		size     int64
		required bool
	}
	var objs []obj
	err := appTx(ctx, db, app, true, func(ctx context.Context, tx pgx.Tx, sys string) error {
		r, err := tx.Query(ctx, `SELECT sha256, max(size), bool_or(status IN ('ready', 'orphan')) FROM `+sys+`.files
WHERE status IN ('uploading', 'ready', 'orphan') GROUP BY sha256 ORDER BY sha256`)
		if err != nil {
			return fmt.Errorf("读取文件元数据: %w", err)
		}
		objs, err = pgx.CollectRows(r, func(r pgx.CollectableRow) (obj, error) {
			var o obj
			err := r.Scan(&o.sha, &o.size, &o.required)
			return o, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	st := &MigrateStats{}
	var done []string
	for _, o := range objs {
		if err := ctx.Err(); err != nil {
			return st, err
		}
		k := ObjectKey{App: app, SHA256: o.sha}
		if ok, _ := verifyObject(ctx, dst, k, o.size); ok {
			st.Skipped++
			done = append(done, o.sha)
			continue
		}
		n, err := copyObject(ctx, src, dst, k, o.size)
		if errors.Is(err, ErrObjectNotFound) && !o.required {
			continue
		}
		if err != nil {
			st.Failed = append(st.Failed, MigrateFailure{SHA256: o.sha, Err: err.Error()})
			continue
		}
		st.Copied++
		st.Bytes += n
		done = append(done, o.sha)
	}
	if len(done) == 0 {
		return st, nil
	}
	err = appTx(ctx, db, app, false, func(ctx context.Context, tx pgx.Tx, sys string) error {
		_, err := tx.Exec(ctx, `UPDATE `+sys+`.files SET backend = $1 WHERE sha256 = ANY ($2) AND backend <> $1`, dst.Backend(), done)
		if err != nil {
			return fmt.Errorf("更新文件后端: %w", err)
		}
		return nil
	})
	return st, err
}

// hashReader 读取全部内容，返回 SHA-256（小写十六进制）与字节数。
func hashReader(r io.Reader, w io.Writer) (string, int64, error) {
	h := sha256.New()
	if w != nil {
		r = io.TeeReader(r, w)
	}
	n, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// verifyObject 报告对象存在且内容的哈希与大小正确。
func verifyObject(ctx context.Context, st Store, k ObjectKey, size int64) (bool, error) {
	rc, err := st.Open(ctx, k)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	sum, n, err := hashReader(rc, nil)
	if err != nil {
		return false, err
	}
	return sum == k.SHA256 && n == size, nil
}

// copyObject 经临时文件复制一个对象并校验两端的哈希。
func copyObject(ctx context.Context, src, dst Store, k ObjectKey, size int64) (int64, error) {
	rc, err := src.Open(ctx, k)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	tmp, err := os.CreateTemp("", "zeokeel-files-migrate-*")
	if err != nil {
		return 0, fmt.Errorf("创建临时文件: %w", err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sum, n, err := hashReader(rc, tmp)
	if err != nil {
		return 0, fmt.Errorf("读取源对象: %w", err)
	}
	if sum != k.SHA256 || n != size {
		return 0, fmt.Errorf("源对象内容与记录不符（sha256 %s，%d 字节；记录为 %d 字节）", sum, n, size)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err := dst.Put(ctx, k, tmp, n); err != nil {
		return 0, err
	}
	ok, err := verifyObject(ctx, dst, k, n)
	if err != nil {
		return 0, fmt.Errorf("校验目标对象: %w", err)
	}
	if !ok {
		return 0, errors.New("目标对象的哈希校验失败")
	}
	return n, nil
}
