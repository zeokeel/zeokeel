package files

import (
	"bytes"
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// listingS3 在 fakeS3 之上支持 ListObjectsV2（GET /<bucket>?list-type=2&prefix=…），分页每页 maxKeys 个。
type listingS3 struct {
	*fakeS3
	maxKeys int
}

func (l listingS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method != http.MethodGet || !q.Has("list-type") {
		l.fakeS3.ServeHTTP(w, r)
		return
	}
	bucket := "/" + strings.Trim(r.URL.Path, "/") + "/"
	l.mu.Lock()
	var keys []string
	for p := range l.objects {
		if k, ok := strings.CutPrefix(p, bucket); ok && strings.HasPrefix(k, q.Get("prefix")) {
			keys = append(keys, k)
		}
	}
	l.mu.Unlock()
	sort.Strings(keys)
	start := 0
	if tok := q.Get("continuation-token"); tok != "" {
		start = sort.SearchStrings(keys, tok)
	}
	end := min(start+l.maxKeys, len(keys))
	type content struct {
		Key string `xml:"Key"`
	}
	out := struct {
		XMLName               xml.Name  `xml:"ListBucketResult"`
		Contents              []content `xml:"Contents"`
		IsTruncated           bool      `xml:"IsTruncated"`
		NextContinuationToken string    `xml:"NextContinuationToken,omitempty"`
	}{IsTruncated: end < len(keys)}
	for _, k := range keys[start:end] {
		out.Contents = append(out.Contents, content{Key: k})
	}
	if out.IsTruncated {
		out.NextContinuationToken = keys[end]
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(out)
}

func newListingS3(t *testing.T) (*fakeS3, *S3Store) {
	t.Helper()
	f := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(listingS3{fakeS3: f, maxKeys: 2})
	t.Cleanup(srv.Close)
	s, err := NewS3Store(S3Config{
		Endpoint: srv.URL, Region: "us-east-1", Bucket: "bkt", Prefix: "zeokeel",
		AccessKeyID: "AKIDTEST", SecretAccessKey: "secret", ForcePathStyle: true, HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, s
}

func putAll(t *testing.T, st Store, app string, bodies ...string) []ObjectKey {
	t.Helper()
	var ks []ObjectKey
	for _, b := range bodies {
		k := ObjectKey{App: app, SHA256: sumHex([]byte(b))}
		if err := st.Put(context.Background(), k, bytes.NewReader([]byte(b)), int64(len(b))); err != nil {
			t.Fatal(err)
		}
		ks = append(ks, k)
	}
	return ks
}

// 第 6.19.2 节第 7 步：删除 apps/<key>/ 前缀下的全部对象，其他应用的对象不受影响；重复执行无害。
func testDeleteApp(t *testing.T, st Store) {
	ctx := context.Background()
	gone := putAll(t, st, "crm", "a", "b", "c", "d", "e")
	kept := putAll(t, st, "crm2", "a")
	d, ok := st.(AppDeleter)
	if !ok {
		t.Fatalf("%T 应实现 AppDeleter", st)
	}
	if err := d.DeleteApp(ctx, "crm"); err != nil {
		t.Fatal(err)
	}
	for _, k := range gone {
		if ok, err := st.Exists(ctx, k); err != nil || ok {
			t.Fatalf("对象 %v 应已删除（%v）", k, err)
		}
	}
	if ok, err := st.Exists(ctx, kept[0]); err != nil || !ok {
		t.Fatalf("其他应用的对象不应删除（%v）", err)
	}
	if err := d.DeleteApp(ctx, "crm"); err != nil {
		t.Fatalf("重复删除应无害: %v", err)
	}
	if err := d.DeleteApp(ctx, "../x"); err == nil {
		t.Fatal("非法应用 key 应报错")
	}
}

func TestLocalStoreDeleteApp(t *testing.T) {
	dir := t.TempDir()
	st, err := NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	testDeleteApp(t, st)
	if _, err := os.Stat(filepath.Join(dir, "apps", "crm")); !os.IsNotExist(err) {
		t.Fatalf("目录 apps/crm 应已删除: %v", err)
	}
}

func TestS3StoreDeleteApp(t *testing.T) {
	f, st := newListingS3(t)
	testDeleteApp(t, st)
	f.mu.Lock()
	defer f.mu.Unlock()
	for p := range f.objects {
		if strings.Contains(p, "/apps/crm/") {
			t.Fatalf("残留对象 %s", p)
		}
	}
}
