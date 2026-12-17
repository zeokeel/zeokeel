package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestSaveExportAndOpen(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	body := []byte("name,phone\n甲,1\n")
	id, err := f.svc.SaveExport(ctx, f.app, f.user, "../客户.csv", "text/csv; charset=utf-8", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if st, sha, mime, _ := f.fileRow(t, id); st != StatusReady || sha != sumHex(body) || mime != "text/csv" {
		t.Fatalf("导出文件应 ready：%s %s %s", st, sha, mime)
	}
	// 导出文件归属本人：Get 可读，他人 not_found。
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.user), id); err != nil {
		t.Fatalf("本人可读: %v", err)
	}
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.other), id); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("他人不可读: %v", err)
	}

	rc, info, err := f.svc.Open(ctx, f.app, id, f.user)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, body) || info.MIME != "text/csv" || info.Size != int64(len(body)) || info.Name != "客户.csv" {
		t.Fatalf("Open 内容或信息不符: %q %+v", got, info)
	}
	if _, _, err := f.svc.Open(ctx, f.app, id, f.other); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("Open 只能打开本人上传的文件: %v", err)
	}
	if _, _, err := f.svc.Open(ctx, f.app, uuid.Must(uuid.NewV7()), f.user); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不存在: %v", err)
	}

	// 用户上传的导入文件同样可以 Open；未完成上传的不行。
	up := []byte("a,b\n")
	res, err := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "i.txt",
		Size: int64(len(up)), MIME: "text/plain", ContentBase64: base64.StdEncoding.EncodeToString(up)})
	if err != nil {
		t.Fatal(err)
	}
	rc, _, err = f.svc.Open(ctx, f.app, res.FileID, f.user)
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	pending, err := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "p.txt", Size: 3, MIME: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Open(ctx, f.app, pending.FileID, f.user); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("uploading 状态不可打开: %v", err)
	}
}

// 导入文件（purpose: import，第 13.1.3 节，ADR-054）：不需要 field，目标由 Visibility.UploadTarget(object, "") 给出
// （data：对对象有 create 条目，只接受 CSV / XLSX）；文件不关联字段，只有上传者可读、可被导入任务打开。
func TestUploadForImport(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	f.vis.mu.Lock()
	f.vis.targets["contract."] = &Target{MaxSize: 50 << 20, Accept: []string{"text/csv", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}}
	f.vis.mu.Unlock()
	body := []byte("名称\n甲\n")
	in := UploadInput{Object: "contract", Purpose: "import", Name: "客户.csv", Size: int64(len(body)), MIME: "text/csv",
		ContentBase64: base64.StdEncoding.EncodeToString(body)}
	res, err := f.svc.Upload(ctx, f.app, f.principal(f.user), in)
	if err != nil || res.Status != StatusReady {
		t.Fatalf("%+v %v", res, err)
	}
	var obj, fld string
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT object_id, field_id FROM `+f.names.SysSchema+`.files WHERE id = $1`, res.FileID).Scan(&obj, &fld)
	})
	if obj != "" || fld != "" {
		t.Fatalf("导入文件不关联字段: %q %q", obj, fld)
	}
	if rc, _, err := f.svc.Open(ctx, f.app, res.FileID, f.user); err != nil {
		t.Fatal(err)
	} else {
		rc.Close()
	}
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.other), res.FileID); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("他人不可读: %v", err)
	}
	bad := in
	bad.Field = "scan"
	if _, err := f.svc.Upload(ctx, f.app, f.principal(f.user), bad); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("purpose import 不能带 field: %v", err)
	}
	bad = in
	bad.Purpose = "other"
	if _, err := f.svc.Upload(ctx, f.app, f.principal(f.user), bad); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("未知 purpose: %v", err)
	}
	bad = in
	bad.MIME, bad.Name = "text/plain", "a.txt"
	if _, err := f.svc.Upload(ctx, f.app, f.principal(f.user), bad); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("只接受 CSV / XLSX: %v", err)
	}
	// 没有上传目标（无 create 权限）：forbidden
	if _, err := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "other", Purpose: "import", Name: "a.csv", Size: 1, MIME: "text/csv"}); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
}
