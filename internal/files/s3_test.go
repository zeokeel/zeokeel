package files

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 是最小的 S3 兼容端点（路径风格）：PUT / GET / HEAD / DELETE 对象，校验 SigV4 签名头存在。
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	paths   []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIDTEST/") {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objects[r.URL.Path] = b
		w.Header().Set("ETag", `"x"`)
	case http.MethodGet, http.MethodHead:
		b, ok := f.objects[r.URL.Path]
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			if r.Method == http.MethodGet {
				io.WriteString(w, `<?xml version="1.0"?><Error><Code>NoSuchKey</Code><Message>no</Message></Error>`)
			}
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodGet {
			w.Write(b)
		}
	case http.MethodDelete:
		delete(f.objects, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}
}

func newFakeS3(t *testing.T) (*fakeS3, *S3Store) {
	t.Helper()
	f := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s, err := NewS3Store(S3Config{
		Endpoint: srv.URL, Region: "us-east-1", Bucket: "bkt", Prefix: "zeokeel",
		AccessKeyID: "AKIDTEST", SecretAccessKey: "secret", ForcePathStyle: true,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, s
}

func TestS3Store(t *testing.T) {
	f, s := newFakeS3(t)
	if s.Backend() != BackendS3 {
		t.Fatal(s.Backend())
	}
	storeContract(t, s)
	// 存储路径：<prefix>/apps/<key>/<sha256 前 2 位>/<sha256>。
	data := []byte("s3 path")
	k := ObjectKey{App: "crm", SHA256: sumHex(data)}
	if err := s.Put(context.Background(), k, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	want := "/bkt/zeokeel/apps/crm/" + k.SHA256[:2] + "/" + k.SHA256
	f.mu.Lock()
	got, ok := f.objects[want]
	f.mu.Unlock()
	if !ok || !bytes.Equal(got, data) {
		t.Fatalf("对象路径应为 %s: %v", want, f.paths)
	}
}

func TestS3Presign(t *testing.T) {
	_, s := newFakeS3(t)
	k := ObjectKey{App: "crm", SHA256: sumHex([]byte("p"))}
	u, err := s.PresignGet(context.Background(), k, PresignOptions{Filename: "合同.pdf", ContentType: "application/pdf"})
	if err != nil {
		t.Fatal(err)
	}
	pu, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	q := pu.Query()
	if q.Get("X-Amz-Expires") != "60" {
		t.Errorf("预签名有效期应为 60 秒: %s", u)
	}
	if q.Get("response-content-disposition") != ContentDisposition(false, "合同.pdf") {
		t.Errorf("应强制 attachment: %q", q.Get("response-content-disposition"))
	}
	if q.Get("response-content-type") != "application/pdf" {
		t.Errorf("Content-Type: %q", q.Get("response-content-type"))
	}
	if !strings.HasSuffix(pu.Path, "/bkt/zeokeel/apps/crm/"+k.SHA256[:2]+"/"+k.SHA256) {
		t.Errorf("路径: %s", pu.Path)
	}
	// 预览：只有图片与 PDF 可以 inline；其他类型即使要求 inline 也是 attachment。
	u2, _ := s.PresignGet(context.Background(), k, PresignOptions{Filename: "a.html", ContentType: "text/html", Inline: true, TTL: 30 * time.Second})
	p2, _ := url.Parse(u2)
	if d := p2.Query().Get("response-content-disposition"); !strings.HasPrefix(d, "attachment") {
		t.Errorf("HTML 不得 inline: %s", d)
	}
	if p2.Query().Get("X-Amz-Expires") != "30" {
		t.Errorf("TTL: %s", u2)
	}
}

func TestNewS3StoreValidation(t *testing.T) {
	if _, err := NewS3Store(S3Config{Region: "r"}); err == nil {
		t.Fatal("缺少 bucket 应报错")
	}
}
