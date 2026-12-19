package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/store"
)

// downloadWriteIdle 是附件下载的空闲写超时：客户端超过该时间没有读走数据时断开下载。
const downloadWriteIdle = 60 * time.Second

// Handler 返回 /files/* 的 HTTP 处理器（第 10.12 节非能力端点，凭签名令牌访问）：
//
//	PUT  /files/{app}/{id}           Authorization: Upload <token>，body 为文件内容（第 13.1.3 节第 2 步）
//	GET  /files/{app}/{id}           Authorization: Download <token>（第 13.1.4 节第 3 步）
//	POST /files/{app}/{id}           表单字段 token（浏览器无法设置请求头时）
//	GET  /files/{app}/{id}/preview   ?token=…（P1 预览；只有图片与 PDF 为 inline）
//	OPTIONS                          CORS 预检（只在配置了独立文件域名时）
//
// 配置了 files.public_url 时只在文件域名上提供（其他 Host 返回 404）。
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /files/{app}/{id}", s.handlePut)
	mux.HandleFunc("GET /files/{app}/{id}", s.handleDownload)
	mux.HandleFunc("POST /files/{app}/{id}", s.handleDownload)
	mux.HandleFunc("GET /files/{app}/{id}/preview", s.handleDownload)
	mux.HandleFunc("OPTIONS /files/{app}/{id}", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.publicHost != "" && !strings.EqualFold(stripPort(r.Host), stripPort(s.publicHost)) {
			http.NotFound(w, r)
			return
		}
		s.cors(w, r)
		mux.ServeHTTP(w, r)
	})
}

func stripPort(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

// cors 只在配置了独立文件域名、且 Origin 等于 server.public_url 时返回 CORS 头（第 13.1.5 节）；不允许凭据。
func (s *Service) cors(w http.ResponseWriter, r *http.Request) {
	if s.d.PublicURL == "" || s.d.ServerURL == "" {
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPost, http.MethodOptions:
	default:
		return
	}
	if r.Header.Get("Origin") != s.d.ServerURL {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", s.d.ServerURL)
	h.Set("Access-Control-Allow-Methods", "PUT, POST")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "600")
	h.Add("Vary", "Origin")
}

func pathID(r *http.Request) (string, uuid.UUID, bool) {
	return pathIDOf(r.PathValue("app"), r.PathValue("id"))
}

// pathIDOf 校验路径中的应用引用（正式版 <key>，测试环境 <key>@test）与文件 ID。
func pathIDOf(app, rawID string) (string, uuid.UUID, bool) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return "", uuid.Nil, false
	}
	if _, err := appDir(app); err != nil {
		return "", uuid.Nil, false
	}
	return app, id, true
}

func bearer(r *http.Request, scheme string) string {
	a := r.Header.Get("Authorization")
	if len(a) > len(scheme)+1 && strings.EqualFold(a[:len(scheme)], scheme) && a[len(scheme)] == ' ' {
		return strings.TrimSpace(a[len(scheme)+1:])
	}
	return ""
}

func writeErr(w http.ResponseWriter, err error) {
	if isBadToken(err) {
		w.Header().Set("WWW-Authenticate", "Upload, Download")
		writeJSONErr(w, http.StatusUnauthorized, contract.Errorf(contract.CodeUnauthenticated, "%s", ErrBadToken.Error()))
		return
	}
	ce := contract.AsError(err)
	if ce.Code == contract.CodeInternal {
		slog.Error("附件请求失败", "err", err)
	}
	writeJSONErr(w, ce.Code.HTTPStatus(), ce)
}

func writeJSONErr(w http.ResponseWriter, status int, e *contract.Error) {
	httpx.WriteJSON(w, status, e, httpx.JSONOptions{Charset: true, CacheControl: "no-store"})
}

func (s *Service) handlePut(w http.ResponseWriter, r *http.Request) {
	app, id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.Receive(r.Context(), app, id, bearer(r, "Upload"), r.Body); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleDownload(w http.ResponseWriter, r *http.Request) {
	app, id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	preview := strings.HasSuffix(r.URL.Path, "/preview")
	var tok string
	switch {
	case preview:
		tok = r.URL.Query().Get("token")
	case r.Method == http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		if err := r.ParseForm(); err == nil {
			tok = r.PostForm.Get("token")
		}
	default:
		tok = bearer(r, "Download")
	}
	c, err := VerifyToken(s.d.Signer, tok, id, KindDownload, s.now())
	if err != nil {
		writeErr(w, err)
		return
	}
	var f *fileRow
	err = s.tx(r.Context(), app, c.UserID, func(ctx context.Context, tx pgx.Tx, sys string) error {
		var err error
		f, err = loadFile(ctx, tx, sys, id, "")
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if f == nil || f.Status != StatusReady {
		writeErr(w, contract.Errorf(contract.CodeNotFound, "文件不存在"))
		return
	}
	if s.d.Audit != nil {
		if err := s.d.Audit.Download(r.Context(), app, DownloadAudit{FileID: f.ID, UserID: c.UserID, Name: f.Name, Size: f.Size, MIME: f.MIME}); err != nil {
			writeErr(w, err)
			return
		}
	}
	inline := preview && Previewable(f.MIME)
	key := ObjectKey{App: app, SHA256: f.SHA256}
	u, err := s.d.Store.PresignGet(r.Context(), key, PresignOptions{Filename: f.Name, ContentType: f.MIME, Inline: inline, TTL: DownloadTokenTTL})
	switch {
	case err == nil:
		// S3：校验后 302 到 60 秒的预签名 URL（第 13.1.4 节第 4 步）。
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, u, http.StatusFound)
		return
	case !errors.Is(err, ErrPresignUnsupported):
		writeErr(w, err)
		return
	}
	rc, err := s.d.Store.Open(r.Context(), key)
	if err != nil {
		writeErr(w, fmt.Errorf("打开附件: %w", err))
		return
	}
	defer rc.Close()
	setDownloadHeaders(w.Header(), inline, f.Name, f.MIME)
	w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		// 每块写出前续期写截止时间：客户端停止读取时按时断开，不长期占用连接与对象存储读句柄（ADR-474）。
		_, _ = httpx.CopyWithWriteIdle(w, rc, downloadWriteIdle)
	}
}

// TableAuditor 把下载审计写入 app_<key>_sys.audit（capability_id = <app>.file.get，outcome = ok）。
type TableAuditor struct {
	DB  store.Beginner
	Now func() time.Time
}

// Download 写一条审计（参数不含文件内容）。
func (a TableAuditor) Download(ctx context.Context, app string, d DownloadAudit) error {
	names, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	args, _ := json.Marshal(map[string]any{"fileId": d.FileID})
	sum, _ := json.Marshal(map[string]any{"event": "download", "name": d.Name, "size": d.Size, "mime": d.MIME})
	chain, err := store.AppAuditChain(app)
	if err != nil {
		return err
	}
	uid, ch := d.UserID, "http"
	return store.InTx(ctx, a.DB, store.TxOptions{Role: names.RWRole, Session: store.Session{UserID: d.UserID.String()}}, func(ctx context.Context, tx pgx.Tx) error {
		// 接入应用审计哈希链（第 10.8.1 节）。
		_, err := store.AppendAudit(ctx, tx, chain, store.AuditEntry{ID: uuid.Must(uuid.NewV7()), At: now(), UserID: &uid, Channel: &ch,
			CapabilityID: app + ".file.get", Outcome: "ok", Args: args, ResultSummary: sum})
		if err != nil {
			return fmt.Errorf("写下载审计: %w", err)
		}
		return nil
	})
}
