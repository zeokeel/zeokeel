package files

import (
	"bytes"
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// insertFileRow 直接写入 files 行（不经上传流程）。
func (f *fixture) insertFileRow(t *testing.T, sha string, size int64, status, backend string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+f.names.SysSchema+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, uploaded_by, created_at)
VALUES ($1, $2, $3, 'text/plain', 'a.txt', 'obj_contract', 'fld_scan', $4, $5, $6, now())`, id, sha, size, backend, status, f.user)
		return err
	})
	return id
}

func (f *fixture) backends(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT sha256, backend FROM `+f.names.SysSchema+`.files`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s, b string
			if err := rows.Scan(&s, &b); err != nil {
				return err
			}
			out[s] = b
		}
		return rows.Err()
	})
	return out
}

// 第 15.5 节 doctor --after-restore：ready 状态的文件在存储中都存在；其他状态不检查。
func TestMissingReady(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	present := putAll(t, f.store, f.app, "present")[0]
	f.insertFileRow(t, present.SHA256, 7, StatusReady, BackendLocal)
	lost := sumHex([]byte("lost"))
	lostID := f.insertFileRow(t, lost, 4, StatusReady, BackendLocal)
	f.insertFileRow(t, sumHex([]byte("orphan-gone")), 11, StatusOrphan, BackendLocal)
	f.insertFileRow(t, sumHex([]byte("uploading")), 9, StatusUploading, BackendLocal)

	miss, err := MissingReady(ctx, f.env.Runtime, f.store, f.app)
	if err != nil {
		t.Fatal(err)
	}
	if len(miss) != 1 || miss[0].ID != lostID || miss[0].SHA256 != lost {
		t.Fatalf("应只报告丢失的 ready 文件: %+v", miss)
	}
}

// 第 13.1.1 节：files migrate 逐个复制并校验哈希；成功复制的对象把 files.backend 改为目标后端；可重复执行。
func TestMigrateApp(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	_, dst := newListingS3(t)

	ks := putAll(t, f.store, f.app, "ready-a", "orphan-b")
	f.insertFileRow(t, ks[0].SHA256, 7, StatusReady, BackendLocal)
	f.insertFileRow(t, ks[0].SHA256, 7, StatusReady, BackendLocal) // 同内容两行，只复制一次
	f.insertFileRow(t, ks[1].SHA256, 8, StatusOrphan, BackendLocal)
	// 已删除的行与上传中尚无对象的行不复制、不算失败。
	f.insertFileRow(t, sumHex([]byte("deleted")), 7, StatusDeleted, BackendLocal)
	f.insertFileRow(t, sumHex([]byte("in-flight")), 9, StatusUploading, BackendLocal)
	// ready 但源对象丢失：失败。
	lost := sumHex([]byte("lost"))
	f.insertFileRow(t, lost, 4, StatusReady, BackendLocal)
	// 内容与哈希不符：失败，不写入目标。
	bad := sumHex([]byte("expected"))
	if err := f.store.Put(ctx, ObjectKey{App: f.app, SHA256: bad}, bytes.NewReader([]byte("tampered")), 8); err != nil {
		t.Fatal(err)
	}
	f.insertFileRow(t, bad, 8, StatusReady, BackendLocal)

	st, err := MigrateApp(ctx, f.env.Runtime, f.store, dst, f.app)
	if err != nil {
		t.Fatal(err)
	}
	if st.Copied != 2 || st.Skipped != 0 || len(st.Failed) != 2 {
		t.Fatalf("统计: %+v", st)
	}
	failed := map[string]bool{}
	for _, x := range st.Failed {
		failed[x.SHA256] = true
	}
	if !failed[lost] || !failed[bad] {
		t.Fatalf("失败项: %+v", st.Failed)
	}
	for _, k := range ks {
		if ok, _ := dst.Exists(ctx, k); !ok {
			t.Fatalf("目标中缺少 %s", k.SHA256)
		}
	}
	if ok, _ := dst.Exists(ctx, ObjectKey{App: f.app, SHA256: bad}); ok {
		t.Fatal("哈希不符的对象不得写入目标")
	}
	be := f.backends(t)
	if be[ks[0].SHA256] != BackendS3 || be[ks[1].SHA256] != BackendS3 {
		t.Fatalf("已复制的文件 backend 应为 s3: %v", be)
	}
	if be[lost] != BackendLocal || be[bad] != BackendLocal {
		t.Fatalf("失败的文件 backend 不变: %v", be)
	}

	// 重复执行：目标中已存在且哈希正确的对象跳过。
	st, err = MigrateApp(ctx, f.env.Runtime, f.store, dst, f.app)
	if err != nil {
		t.Fatal(err)
	}
	if st.Copied != 0 || st.Skipped != 2 || len(st.Failed) != 2 {
		t.Fatalf("重复执行的统计: %+v", st)
	}
}
