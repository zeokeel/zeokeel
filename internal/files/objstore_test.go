package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func sumHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// storeContract 是 Store 两种实现共同遵守的行为（第 13.1.1 节）。
func storeContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	data := []byte("hello 附件")
	k := ObjectKey{App: "crm", SHA256: sumHex(data)}
	if ok, err := s.Exists(ctx, k); err != nil || ok {
		t.Fatalf("初始不存在: %v %v", ok, err)
	}
	if _, err := s.Open(ctx, k); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Open 不存在的对象应返回 ErrObjectNotFound: %v", err)
	}
	if err := s.Put(ctx, k, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	// 同内容重复写入无害。
	if err := s.Put(ctx, k, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, k); err != nil || !ok {
		t.Fatalf("写入后应存在: %v %v", ok, err)
	}
	rc, err := s.Open(ctx, k)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatalf("内容不符: %q", got)
	}
	if err := s.Delete(ctx, k); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, k); err != nil {
		t.Fatalf("重复删除应无害: %v", err)
	}
	if ok, _ := s.Exists(ctx, k); ok {
		t.Fatal("删除后不应存在")
	}
	// 非法键拒绝（防止路径穿越）。
	for _, bad := range []ObjectKey{{App: "../x", SHA256: k.SHA256}, {App: "crm", SHA256: "../../etc/passwd"}, {App: "crm", SHA256: "ABC"}} {
		if err := s.Put(ctx, bad, bytes.NewReader(data), int64(len(data))); err == nil {
			t.Errorf("非法键 %+v 应被拒绝", bad)
		}
	}
}

func TestLocalStore(t *testing.T) {
	dir := t.TempDir()
	s, err := NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend() != BackendLocal {
		t.Fatal(s.Backend())
	}
	storeContract(t, s)
	// 存储路径：<dir>/apps/<key>/<sha256 前 2 位>/<sha256>。
	data := []byte("path check")
	k := ObjectKey{App: "crm", SHA256: sumHex(data)}
	if err := s.Put(context.Background(), k, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "apps", "crm", k.SHA256[:2], k.SHA256)
	if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, data) {
		t.Fatalf("路径 %s: %v", p, err)
	}
	if _, err := s.PresignGet(context.Background(), k, PresignOptions{}); !errors.Is(err, ErrPresignUnsupported) {
		t.Fatalf("本地后端不支持预签名: %v", err)
	}
	// 大小与声明不符时不留下对象。
	k2 := ObjectKey{App: "crm", SHA256: sumHex([]byte("x"))}
	if err := s.Put(context.Background(), k2, bytes.NewReader([]byte("xy")), 1); err == nil {
		t.Fatal("大小不符应报错")
	}
	if ok, _ := s.Exists(context.Background(), k2); ok {
		t.Fatal("失败的写入不应留下对象")
	}
}
