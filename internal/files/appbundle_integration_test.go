package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func shaOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// 应用导出包 v2 的附件（第 15.2 节）：导出已关联的 ready 文件（含关联），导入时写入对象、files 与 file_link。
func TestBundleFilesRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newFixture(t, nil)
	body := []byte("合同扫描件")
	id, err := src.svc.SaveExport(ctx, src.app, src.user, "scan.txt", "text/plain", bytes.NewReader(body))
	require.NoError(t, err)
	rec := uuid.Must(uuid.NewV7())
	src.link(t, id, rec, "fld_scan")
	// 未关联的文件（如导出包本身）不导出。
	_, err = src.svc.SaveExport(ctx, src.app, src.user, "x.json", "application/json", bytes.NewReader([]byte("{}")))
	require.NoError(t, err)

	fs, err := src.svc.BundleFiles(ctx, src.app)
	require.NoError(t, err)
	require.Len(t, fs, 1)
	f := fs[0]
	assert.Equal(t, id, f.ID)
	assert.Equal(t, shaOf(body), f.SHA256)
	assert.EqualValues(t, len(body), f.Size)
	assert.Equal(t, "scan.txt", f.Name)
	assert.Equal(t, src.user, f.UploadedBy)
	require.Len(t, f.Links, 1)
	assert.Equal(t, BundleLink{ObjectID: "obj_contract", RecordID: rec, FieldID: "fld_scan"}, f.Links[0])

	rc, err := src.svc.OpenObject(ctx, src.app, f.SHA256)
	require.NoError(t, err)
	got, _ := io.ReadAll(rc)
	rc.Close()
	assert.Equal(t, body, got)

	dst := newFixture(t, nil)
	require.Error(t, dst.svc.PutObject(ctx, dst.app, f.SHA256, f.Size, bytes.NewReader([]byte("被篡改的内容"))), "校验哈希")
	require.NoError(t, dst.svc.PutObject(ctx, dst.app, f.SHA256, f.Size, bytes.NewReader(body)))
	f.UploadedBy = contract.SystemUserID
	dst.rw(t, func(ctx context.Context, tx pgx.Tx) error { return dst.svc.InsertFile(ctx, tx, dst.app, f) })
	status, sha, mime, _ := dst.fileRow(t, id)
	assert.Equal(t, StatusReady, status)
	assert.Equal(t, f.SHA256, sha)
	assert.Equal(t, "text/plain", mime)
	fs2, err := dst.svc.BundleFiles(ctx, dst.app)
	require.NoError(t, err)
	require.Len(t, fs2, 1)
	assert.Equal(t, f.Links, fs2[0].Links)
	assert.Equal(t, contract.SystemUserID, fs2[0].UploadedBy)
	rc, err = dst.svc.OpenObject(ctx, dst.app, f.SHA256)
	require.NoError(t, err)
	got, _ = io.ReadAll(rc)
	rc.Close()
	assert.Equal(t, body, got)
}

// 暂存的对象（CLI 导入时上传的导出包）在没有文件行引用时可删除；有引用时保留。
func TestDeleteObjectIfUnused(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, nil)
	staged := []byte("bundle bytes")
	sum := shaOf(staged)
	require.NoError(t, f.svc.PutObject(ctx, f.app, sum, int64(len(staged)), bytes.NewReader(staged)))
	require.NoError(t, f.svc.DeleteObjectIfUnused(ctx, f.app, sum))
	ok, err := f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: sum})
	require.NoError(t, err)
	assert.False(t, ok)

	body := []byte("referenced")
	_, err = f.svc.SaveExport(ctx, f.app, f.user, "r.txt", "text/plain", bytes.NewReader(body))
	require.NoError(t, err)
	require.NoError(t, f.svc.DeleteObjectIfUnused(ctx, f.app, shaOf(body)))
	ok, err = f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: shaOf(body)})
	require.NoError(t, err)
	assert.True(t, ok, "仍有文件行引用时保留")
}
