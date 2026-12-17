package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

var pngBytes = func() []byte {
	b, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	return b
}()

func codeOf(err error) contract.Code {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// put 发送 PUT <uploadUrl>（Authorization: Upload <token>）。
func put(t *testing.T, h http.Handler, uploadURL, tok string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, uploadURL, bytes.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Upload "+tok)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func (f *fixture) upload(t *testing.T, user uuid.UUID, field, name, mime string, body []byte) uuid.UUID {
	t.Helper()
	res, err := f.svc.Upload(context.Background(), f.app, f.principal(user), UploadInput{Object: "contract", Field: field, Name: name, Size: int64(len(body)), MIME: mime})
	if err != nil {
		t.Fatal(err)
	}
	if w := put(t, f.svc.Handler(), res.UploadURL, res.UploadToken, body); w.Code != http.StatusNoContent {
		t.Fatalf("上传失败 %d: %s", w.Code, w.Body)
	}
	return res.FileID
}

func TestUploadDeclareAndPut(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	body := []byte("合同正文 hello")
	res, err := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "../合同.txt", Size: int64(len(body)), MIME: "text/plain", SHA256: sumHex(body)})
	if err != nil {
		t.Fatal(err)
	}
	if res.UploadURL != "/files/"+f.app+"/"+res.FileID.String() {
		t.Errorf("同源 uploadUrl: %s", res.UploadURL)
	}
	if !res.ExpiresAt.Equal(f.clock.Now().Add(time.Hour)) {
		t.Errorf("上传令牌 1 小时: %v", res.ExpiresAt)
	}
	if st, _, _, _ := f.fileRow(t, res.FileID); st != "uploading" {
		t.Fatalf("声明后状态 uploading: %s", st)
	}
	h := f.svc.Handler()
	// 无令牌、篡改令牌、其他文件的令牌 → 401。
	if w := put(t, h, res.UploadURL, "", body); w.Code != http.StatusUnauthorized {
		t.Errorf("无令牌: %d", w.Code)
	}
	if w := put(t, h, res.UploadURL, res.UploadToken+"x", body); w.Code != http.StatusUnauthorized {
		t.Errorf("篡改令牌: %d", w.Code)
	}
	other, _ := IssueToken(f.svc.d.Signer, uuid.Must(uuid.NewV7()), f.user, KindUpload, f.clock.Now())
	if w := put(t, h, res.UploadURL, other, body); w.Code != http.StatusUnauthorized {
		t.Errorf("其他文件的令牌: %d", w.Code)
	}
	// 令牌中的用户不是上传者 → 401。
	wrongUser, _ := IssueToken(f.svc.d.Signer, res.FileID, f.other, KindUpload, f.clock.Now())
	if w := put(t, h, res.UploadURL, wrongUser, body); w.Code != http.StatusUnauthorized {
		t.Errorf("非上传者: %d", w.Code)
	}
	if w := put(t, h, res.UploadURL, res.UploadToken, body); w.Code != http.StatusNoContent {
		t.Fatalf("上传: %d %s", w.Code, w.Body)
	}
	st, sha, mime, ts := f.fileRow(t, res.FileID)
	if st != "ready" || sha != sumHex(body) || mime != "text/plain" || ts != TextPending {
		t.Fatalf("上传完成: %s %s %s %s", st, sha, mime, ts)
	}
	if ok, _ := f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: sha}); !ok {
		t.Fatal("对象应写入存储")
	}
	// 已 ready 后再次 PUT → 401（要求 status = uploading）。
	if w := put(t, h, res.UploadURL, res.UploadToken, body); w.Code != http.StatusUnauthorized {
		t.Errorf("重复上传: %d", w.Code)
	}
	// 上传令牌过期 → 401。
	res2, _ := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "a.txt", Size: 1, MIME: "text/plain"})
	f.clock.Add(time.Hour + time.Second)
	if w := put(t, h, res2.UploadURL, res2.UploadToken, []byte("a")); w.Code != http.StatusUnauthorized {
		t.Errorf("过期令牌: %d", w.Code)
	}
}

func TestUploadDeclareRejects(t *testing.T) {
	f := newFixture(t, nil, func(d *Deps) {
		d.Allowlist = func(context.Context) ([]string, error) { return []string{"application/pdf"}, nil }
	})
	ctx := context.Background()
	p := f.principal(f.user)
	cases := map[string]struct {
		in   UploadInput
		code contract.Code
	}{
		"无权上传":         {UploadInput{Object: "contract", Field: "nope", Name: "a", Size: 1, MIME: "application/pdf"}, contract.CodeForbidden},
		"超过字段 maxSize": {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: 2 << 20, MIME: "application/pdf"}, contract.CodeValidationFailed},
		"超过平台上限":       {UploadInput{Object: "contract", Field: "files", Name: "a", Size: 11 << 20, MIME: "application/pdf"}, contract.CodeValidationFailed},
		"不在 accept 中":  {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: 1, MIME: "application/zip"}, contract.CodeValidationFailed},
		"不在平台白名单":      {UploadInput{Object: "contract", Field: "files", Name: "a", Size: 1, MIME: "text/plain"}, contract.CodeValidationFailed},
		"SVG 不在白名单":    {UploadInput{Object: "contract", Field: "files", Name: "a.svg", Size: 1, MIME: "image/svg+xml"}, contract.CodeValidationFailed},
		"负大小":          {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: -1, MIME: "application/pdf"}, contract.CodeInvalidInput},
		"sha256 格式错":   {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: 1, MIME: "application/pdf", SHA256: "xyz"}, contract.CodeInvalidInput},
		"内容超过 5 MiB":   {UploadInput{Object: "contract", Field: "files", Name: "a", Size: 6 << 20, MIME: "application/pdf", ContentBase64: base64.StdEncoding.EncodeToString(make([]byte, 6<<20))}, contract.CodeValidationFailed},
		"内容与 size 不符":  {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: 3, MIME: "text/plain", ContentBase64: base64.StdEncoding.EncodeToString([]byte("ab"))}, contract.CodeValidationFailed},
		"base64 非法":    {UploadInput{Object: "contract", Field: "scan", Name: "a", Size: 3, MIME: "text/plain", ContentBase64: "!!!"}, contract.CodeInvalidInput},
	}
	for name, c := range cases {
		_, err := f.svc.Upload(ctx, f.app, p, c.in)
		if codeOf(err) != c.code {
			t.Errorf("%s: 期望 %s，得到 %v", name, c.code, err)
		}
	}
	// 字段 accept 支持 image/*。
	if _, err := f.svc.Upload(ctx, f.app, p, UploadInput{Object: "contract", Field: "scan", Name: "a.png", Size: 10, MIME: "image/png"}); err != nil {
		t.Errorf("image/* 应接受 image/png: %v", err)
	}
}

func TestUploadContentMismatch(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	h := f.svc.Handler()
	body := []byte("plain text body")
	cases := map[string]struct {
		in   UploadInput
		body []byte
		code int
	}{
		"长度大于声明":  {UploadInput{Size: 3, MIME: "text/plain"}, body, http.StatusUnprocessableEntity},
		"长度小于声明":  {UploadInput{Size: 100, MIME: "text/plain"}, body, http.StatusUnprocessableEntity},
		"哈希不符":    {UploadInput{Size: int64(len(body)), MIME: "text/plain", SHA256: sumHex([]byte("x"))}, body, http.StatusUnprocessableEntity},
		"MIME 不符": {UploadInput{Size: int64(len(body)), MIME: "image/png"}, body, http.StatusUnprocessableEntity},
		"伪装成 PDF": {UploadInput{Size: int64(len(pngBytes)), MIME: "application/pdf"}, pngBytes, http.StatusUnprocessableEntity},
	}
	for name, c := range cases {
		c.in.Object, c.in.Field, c.in.Name = "contract", "scan", "x"
		res, err := f.svc.Upload(ctx, f.app, f.principal(f.user), c.in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w := put(t, h, res.UploadURL, res.UploadToken, c.body); w.Code != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if st, _, _, _ := f.fileRow(t, res.FileID); st != "uploading" {
			t.Errorf("%s: 拒绝后不应变为 ready: %s", name, st)
		}
	}
	if ok, _ := f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: sumHex(body)}); ok {
		t.Error("拒绝的内容不应写入存储")
	}
	// 声明 image/png 且内容确为 PNG → 成功；检测的类型写入 mime。
	id := f.upload(t, f.user, "scan", "a.png", "image/png", pngBytes)
	if _, _, mime, ts := f.fileRow(t, id); mime != "image/png" || ts != TextUnsupported {
		t.Errorf("PNG: %s %s", mime, ts)
	}
}

func TestUploadInlineBase64(t *testing.T) {
	f := newFixture(t, nil)
	body := []byte("一步上传")
	res, err := f.svc.Upload(context.Background(), f.app, f.principal(f.user), UploadInput{
		Object: "contract", Field: "scan", Name: "a.txt", Size: int64(len(body)), MIME: "text/plain",
		ContentBase64: base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	if st, sha, _, _ := f.fileRow(t, res.FileID); st != "ready" || sha != sumHex(body) {
		t.Fatalf("一步上传后应 ready: %s", st)
	}
	if res.UploadToken != "" || res.UploadURL != "" {
		t.Error("一步上传不返回上传令牌")
	}
	// 内容 MIME 与声明不符时拒绝，文件行保持 uploading。
	_, err = f.svc.Upload(context.Background(), f.app, f.principal(f.user), UploadInput{
		Object: "contract", Field: "scan", Name: "a.png", Size: int64(len(body)), MIME: "image/png",
		ContentBase64: base64.StdEncoding.EncodeToString(body),
	})
	if codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("MIME 不符: %v", err)
	}
}

func download(t *testing.T, h http.Handler, method, u, tok string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(method, u, strings.NewReader(url.Values{"token": {tok}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, u, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Download "+tok)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestGetAndDownload(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	body := []byte("纯文本附件内容")
	id := f.upload(t, f.user, "scan", "说明.txt", "text/plain", body)

	// 未关联：只有上传者可读；其他人 not_found（不泄露存在性）。
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.other), id); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("其他人读取未关联文件: %v", err)
	}
	g, err := f.svc.Get(ctx, f.app, f.principal(f.user), id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "说明.txt" || g.Size != int64(len(body)) || g.MIME != "text/plain" || !g.ExpiresAt.Equal(f.clock.Now().Add(60*time.Second)) {
		t.Fatalf("%+v", g)
	}
	if g.PreviewURL != "" {
		t.Error("文本不提供预览")
	}
	h := f.svc.Handler()
	w := download(t, h, http.MethodGet, g.DownloadURL, g.DownloadToken)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) {
		t.Fatalf("下载: %d", w.Code)
	}
	want := map[string]string{
		"Content-Disposition":          "attachment; filename*=UTF-8''%E8%AF%B4%E6%98%8E.txt",
		"Content-Type":                 "text/plain",
		"X-Content-Type-Options":       "nosniff",
		"Content-Security-Policy":      "sandbox; default-src 'none'",
		"Cross-Origin-Resource-Policy": "same-site",
		"Cache-Control":                "private, no-store",
	}
	for k, v := range want {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s: %q", k, got)
		}
	}
	// POST 表单提交令牌。
	if w := download(t, h, http.MethodPost, g.DownloadURL, g.DownloadToken); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) {
		t.Errorf("POST 下载: %d", w.Code)
	}
	// 上传令牌不能用于下载；令牌过期 → 401。
	up, _ := IssueToken(f.svc.d.Signer, id, f.user, KindUpload, f.clock.Now())
	if w := download(t, h, http.MethodGet, g.DownloadURL, up); w.Code != http.StatusUnauthorized {
		t.Errorf("上传令牌下载: %d", w.Code)
	}
	if w := download(t, h, http.MethodGet, g.DownloadURL, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("无令牌: %d", w.Code)
	}
	f.clock.Add(61 * time.Second)
	if w := download(t, h, http.MethodGet, g.DownloadURL, g.DownloadToken); w.Code != http.StatusUnauthorized {
		t.Errorf("过期令牌: %d", w.Code)
	}

	// 关联后：按记录可读性判定；上传者若对记录不可读同样不可读。
	rec := uuid.Must(uuid.NewV7())
	f.link(t, id, rec, "fld_scan")
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.other), id); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("对记录不可读: %v", err)
	}
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.user), id); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("关联后上传者对记录不可读: %v", err)
	}
	f.vis.allow(rec, f.other)
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.other), id); err != nil {
		t.Fatalf("对记录可读: %v", err)
	}
	// 不存在的文件。
	if _, err := f.svc.Get(ctx, f.app, f.principal(f.user), uuid.Must(uuid.NewV7())); codeOf(err) != contract.CodeNotFound {
		t.Fatal(err)
	}
}

func TestPreview(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	id := f.upload(t, f.user, "scan", "a.png", "image/png", pngBytes)
	g, err := f.svc.Get(ctx, f.app, f.principal(f.user), id)
	if err != nil {
		t.Fatal(err)
	}
	if g.PreviewURL == "" || !strings.Contains(g.PreviewURL, "/preview?token=") {
		t.Fatalf("图片应提供预览 URL: %q", g.PreviewURL)
	}
	w := download(t, f.svc.Handler(), http.MethodGet, g.PreviewURL, "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") != "inline; filename*=UTF-8''a.png" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("预览: %d %v", w.Code, w.Header())
	}
	// 文本文件经预览路径仍为 attachment。
	tid := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("hello"))
	tok, _ := IssueToken(f.svc.d.Signer, tid, f.user, KindDownload, f.clock.Now())
	w = download(t, f.svc.Handler(), http.MethodGet, "/files/"+f.app+"/"+tid.String()+"/preview?token="+tok, "")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("文本预览应为 attachment: %d %v", w.Code, w.Header())
	}
}

func TestDownloadAudit(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.d.Audit = TableAuditor{DB: f.env.Runtime, Now: f.clock.Now}
	id := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("hello"))
	g, _ := f.svc.Get(context.Background(), f.app, f.principal(f.user), id)
	if w := download(t, f.svc.Handler(), http.MethodGet, g.DownloadURL, g.DownloadToken); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		var user uuid.UUID
		err := tx.QueryRow(ctx, `SELECT count(*), min(user_id::text)::uuid FROM `+f.names.SysSchema+`.audit
			WHERE capability_id = $1 AND outcome = 'ok' AND args->>'fileId' = $2`, f.app+".file.get", id.String()).Scan(&n, &user)
		if err != nil || n != 1 || user != f.user {
			t.Errorf("下载审计: %d %v %v", n, user, err)
		}
		// 接入应用审计哈希链（第 10.8.1 节）。
		chain, _ := store.AppAuditChain(f.app)
		r, err := store.VerifyAuditChain(ctx, tx, chain, store.VerifyOptions{})
		if err != nil || !r.OK() || r.HeadSeq != 1 || r.Unchained != 0 {
			t.Errorf("下载审计哈希链: %+v %v", r, err)
		}
		return nil
	})
}

func TestS3Download302(t *testing.T) {
	_, s3s := newFakeS3(t)
	f := newFixture(t, s3s)
	id := f.upload(t, f.user, "scan", "合同.pdf", "text/plain", []byte("s3 content"))
	g, err := f.svc.Get(context.Background(), f.app, f.principal(f.user), id)
	if err != nil {
		t.Fatal(err)
	}
	w := download(t, f.svc.Handler(), http.MethodGet, g.DownloadURL, g.DownloadToken)
	if w.Code != http.StatusFound {
		t.Fatalf("S3 后端应 302: %d", w.Code)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if loc.Query().Get("X-Amz-Expires") != "60" || !strings.HasPrefix(loc.Query().Get("response-content-disposition"), "attachment") {
		t.Fatalf("预签名 URL: %s", loc)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Error("302 也不缓存")
	}
}

func TestFileDomainAndCORS(t *testing.T) {
	f := newFixture(t, nil, func(d *Deps) {
		d.PublicURL = "https://files.example.com"
		d.ServerURL = "https://app.example.com"
	})
	res, err := f.svc.Upload(context.Background(), f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "a.txt", Size: 2, MIME: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.UploadURL, "https://files.example.com/files/"+f.app+"/") {
		t.Fatalf("uploadUrl 指向文件域名: %s", res.UploadURL)
	}
	h := f.svc.Handler()
	// 预检。
	req := httptest.NewRequest(http.MethodOptions, res.UploadURL, nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "PUT")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	wantCORS := map[string]string{
		"Access-Control-Allow-Origin":  "https://app.example.com",
		"Access-Control-Allow-Methods": "PUT, POST",
		"Access-Control-Allow-Headers": "Authorization, Content-Type",
		"Access-Control-Max-Age":       "600",
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("预检: %d", w.Code)
	}
	for k, v := range wantCORS {
		if w.Header().Get(k) != v {
			t.Errorf("%s: %q", k, w.Header().Get(k))
		}
	}
	if w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("不允许凭据")
	}
	// 其他 Origin 不返回 CORS 头。
	req = httptest.NewRequest(http.MethodOptions, res.UploadURL, nil)
	req.Header.Set("Origin", "https://evil.example.com")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("其他来源不应得到 CORS 头")
	}
	// PUT 带 CORS 头。
	req = httptest.NewRequest(http.MethodPut, res.UploadURL, strings.NewReader("ok"))
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Authorization", "Upload "+res.UploadToken)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("PUT: %d %v", w.Code, w.Header())
	}
	// 配置文件域名后，/files/* 只在文件域名上提供。
	req = httptest.NewRequest(http.MethodGet, "https://app.example.com/files/"+f.app+"/"+res.FileID.String(), nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("主站上的 /files/* 应 404: %d", w.Code)
	}
}

func TestCheckFiles(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	mine := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("mine"))
	otherField := f.upload(t, f.user, "files", "b.txt", "text/plain", []byte("other field"))
	theirs := f.upload(t, f.other, "scan", "c.txt", "text/plain", []byte("theirs"))
	pending, _ := f.svc.Upload(ctx, f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "d", Size: 1, MIME: "text/plain"})
	check := func(ids ...uuid.UUID) error {
		var out error
		f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
			out = f.svc.CheckFiles(ctx, tx, f.app, "obj_contract", "fld_scan", f.user, ids)
			return nil
		})
		return out
	}
	if err := check(mine); err != nil {
		t.Fatalf("本人上传的 ready 文件: %v", err)
	}
	for name, id := range map[string]uuid.UUID{"其他字段": otherField, "他人未关联": theirs, "uploading": pending.FileID, "不存在": uuid.Must(uuid.NewV7())} {
		err := check(mine, id)
		if codeOf(err) != contract.CodeValidationFailed {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 他人上传、已关联到当前用户可读的记录 → 可以关联。
	rec := uuid.Must(uuid.NewV7())
	f.link(t, theirs, rec, "fld_scan")
	f.vis.allow(rec, f.user)
	if err := check(theirs); err != nil {
		t.Fatalf("已对其可读: %v", err)
	}
}

func TestSweep(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	shared := []byte("same content")
	linked := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("linked"))
	f.link(t, linked, uuid.Must(uuid.NewV7()), "fld_scan")
	lonely := f.upload(t, f.user, "scan", "b.txt", "text/plain", []byte("lonely"))
	dupA := f.upload(t, f.user, "scan", "c.txt", "text/plain", shared)
	f.clock.Add(23 * time.Hour)
	if r, err := f.svc.Sweep(ctx, f.app); err != nil || r.Orphaned != 0 {
		t.Fatalf("24 小时内不标记: %+v %v", r, err)
	}
	f.clock.Add(2 * time.Hour)
	dupB := f.upload(t, f.user, "scan", "d.txt", "text/plain", shared) // 同内容、较新
	r, err := f.svc.Sweep(ctx, f.app)
	if err != nil || r.Orphaned != 3-1 {
		t.Fatalf("标记孤儿: %+v %v", r, err)
	}
	for id, want := range map[uuid.UUID]string{linked: "ready", lonely: "orphan", dupA: "orphan", dupB: "ready"} {
		if st, _, _, _ := f.fileRow(t, id); st != want {
			t.Errorf("%v: %s，期望 %s", id, st, want)
		}
	}
	f.clock.Add(7*24*time.Hour + time.Minute)
	r, err = f.svc.Sweep(ctx, f.app)
	if err != nil || r.Deleted != 2 {
		t.Fatalf("7 天后删除: %+v %v", r, err)
	}
	if st, _, _, _ := f.fileRow(t, lonely); st != "deleted" {
		t.Error(st)
	}
	if ok, _ := f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: sumHex([]byte("lonely"))}); ok {
		t.Error("无其他引用的对象应物理删除")
	}
	// dupB 当时为 ready（本轮也被标记为孤儿），dupA 的对象不能删。
	if ok, _ := f.store.Exists(ctx, ObjectKey{App: f.app, SHA256: sumHex(shared)}); !ok {
		t.Error("仍被引用的对象不能删除")
	}
	if st, _, _, _ := f.fileRow(t, dupB); st != "orphan" {
		t.Errorf("dupB: %s", st)
	}
}

func TestReleaseUnlinked(t *testing.T) {
	f := newFixture(t, nil)
	id := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("x"))
	rec := uuid.Must(uuid.NewV7())
	f.link(t, id, rec, "fld_scan")
	f.rw(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := f.svc.ReleaseUnlinked(ctx, tx, f.app, []uuid.UUID{id}); err != nil {
			return err
		}
		var st string
		tx.QueryRow(ctx, `SELECT status FROM `+f.names.SysSchema+`.files WHERE id = $1`, id).Scan(&st)
		if st != "ready" {
			t.Errorf("仍有关联时不标记: %s", st)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+f.names.SysSchema+`.file_link WHERE file_id = $1`, id); err != nil {
			return err
		}
		return f.svc.ReleaseUnlinked(ctx, tx, f.app, []uuid.UUID{id})
	})
	if st, _, _, _ := f.fileRow(t, id); st != "orphan" {
		t.Errorf("关联全部移除后应为 orphan: %s", st)
	}
}

func TestRunExtractionAndCapability(t *testing.T) {
	var notified []Link
	f := newFixture(t, nil, func(d *Deps) {
		d.OnTextExtracted = func(_ context.Context, app string, fileID uuid.UUID, links []Link) error {
			notified = append(notified, links...)
			return nil
		}
	})
	ctx := context.Background()
	id := f.upload(t, f.user, "scan", "a.txt", "text/plain", []byte("合同 正文内容"))
	rec := uuid.Must(uuid.NewV7())
	f.link(t, id, rec, "fld_scan")
	if err := f.svc.RunExtraction(ctx, f.app, id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ts := f.fileRow(t, id); ts != TextDone {
		t.Fatalf("text_status: %s", ts)
	}
	if len(notified) != 1 || notified[0].RecordID != rec {
		t.Fatalf("提取完成通知检索重建: %+v", notified)
	}
	f.vis.allow(rec, f.user)
	r, err := f.svc.ExtractedText(ctx, f.app, f.principal(f.user), id)
	if err != nil || r.Status != TextDone || r.Text != "合同 正文内容" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := f.svc.ExtractedText(ctx, f.app, f.principal(f.other), id); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("权限与 file.get 相同: %v", err)
	}
	// 不支持的类型不提取。
	pid := f.upload(t, f.user, "scan", "a.png", "image/png", pngBytes)
	if err := f.svc.RunExtraction(ctx, f.app, pid); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ts := f.fileRow(t, pid); ts != TextUnsupported {
		t.Fatal(ts)
	}
	// 对象丢失 → failed。
	lost := f.upload(t, f.user, "scan", "l.txt", "text/plain", []byte("lost"))
	f.store.Delete(ctx, ObjectKey{App: f.app, SHA256: sumHex([]byte("lost"))})
	if err := f.svc.RunExtraction(ctx, f.app, lost); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ts := f.fileRow(t, lost); ts != TextFailed {
		t.Fatal(ts)
	}
}

func TestHTMLDisguisedAsText(t *testing.T) {
	f := newFixture(t, nil)
	body := []byte("<html><script>alert(1)</script></html>")
	res, err := f.svc.Upload(context.Background(), f.app, f.principal(f.user), UploadInput{Object: "contract", Field: "scan", Name: "a.txt", Size: int64(len(body)), MIME: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if w := put(t, f.svc.Handler(), res.UploadURL, res.UploadToken, body); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("HTML 伪装成文本应拒绝: %d", w.Code)
	}
}
