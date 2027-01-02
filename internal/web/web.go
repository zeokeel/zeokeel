package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// dist 是前端构建产物（web/apps/console 的 vite build 输出到 internal/web/dist，规格第 12.2 节；
// web/apps/mobile 输出到 dist/m，站点路径 /m/，第 12.6 节）。
// 目录中始终有占位文件 .keep（由构建配置在每次构建后写回），因此未构建前端时 go build 仍可编译；
// 此时只有占位文件，Handler 对页面请求返回 503 "前端未构建"。
//
//go:embed all:dist
var dist embed.FS

// Dist 返回内嵌的前端构建产物（根目录含 index.html；未构建前端时只有 .keep）。
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// fs.Sub 只在目录名非法时出错，"dist" 是常量。
		panic(fmt.Sprintf("web: 内嵌目录无效: %v", err))
	}
	return sub
}

// CheckBuild 检查构建产物是否完整（第 17.5 节）：桌面端（index.html）与移动端（m/index.html）要么都已构建，
// 要么都未构建（只有占位文件，开发与单元测试）。只构建其中之一时返回错误——否则移动端路由 /m/* 会在运行时
// 一律返回 503「移动端前端未构建」，问题直到用户打开手机才暴露。make build 与 go test 都会做这项检查。
func CheckBuild(fsys fs.FS) error {
	_, errDesktop := fs.Stat(fsys, indexFile)
	_, errMobile := fs.Stat(fsys, mobileIndex)
	switch {
	case errDesktop == nil && errMobile != nil:
		return errors.New("web: 已构建桌面端但缺少移动端产物 dist/m/index.html：请用 make web-build 同时构建桌面端与移动端")
	case errDesktop != nil && errMobile == nil:
		return errors.New("web: 已构建移动端但缺少桌面端产物 dist/index.html：请用 make web-build 同时构建桌面端与移动端")
	}
	return nil
}

// Options 配置前端静态资源 Handler。
type Options struct {
	// FS 是前端构建产物的根目录（含 index.html）；nil 时使用 Dist()。
	FS fs.FS
	// FilesPublicURL 是 files.public_url（可空）；配置时加入 CSP 的 connect-src 与 form-action（第 16.2 节）。
	FilesPublicURL string
}

const (
	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
	cacheNoStore    = "no-store"
	indexFile       = "index.html"
	// mobilePrefix 是移动端 H5 的站点路径前缀（web/apps/mobile 构建到 dist/m，第 12.6 节）。
	mobilePrefix = "/m"
	mobileIndex  = "m/index.html"
)

// contentTypes 是不依赖系统 mime.types 的类型（Go 内置表没有 .webmanifest，第 12.14 节、ADR-433）。
// bounded: 只读常量表，初始化后不再写入。
var contentTypes = map[string]string{".webmanifest": "application/manifest+json"}

// backendPrefixes 是后端路由前缀（第 10.12 节）：这些路径不回退到 index.html。
var backendPrefixes = []string{"/api", "/mcp", "/oauth", "/auth", "/files", "/.well-known", "/healthz", "/readyz", "/metrics", "/hooks"}

// shellID 是确认页、授权页路由中的 ID：单个路径段，字母、数字、- 与 _。
var shellID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type asset struct {
	data         []byte
	etag         string
	contentType  string
	compressible bool   // 类型可压缩且不小于 minCompressSize
	pre          []byte // 构建时预压缩的 gzip 表示（同名 .gz），可空
	gzOnce       sync.Once
	gz           []byte // gzip 表示；nil 表示不压缩
}

// Handler 提供前端静态资源、SPA 路由回退，以及 /confirm/{id}、/consent/{id} 页面外壳（规格第 12.2 节、第 10.12 节）。
// 所有响应都带主站安全响应头（第 16.2 节）。
type Handler struct {
	assets   map[string]*asset // 键为不带前导斜杠的路径
	index    *asset            // nil 表示前端未构建
	mobile   *asset            // 移动端 index.html；nil 表示移动端未构建
	security http.Handler
}

// New 创建 Handler：启动时读入全部构建产物并计算 ETag（内嵌后不可变）；gzip 表示见 compress.go。
func New(opts Options) (*Handler, error) {
	fsys := opts.FS
	if fsys == nil {
		fsys = Dist()
	}
	mw, err := SecurityHeaders(opts.FilesPublicURL)
	if err != nil {
		return nil, err
	}
	h := &Handler{assets: map[string]*asset{}}
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || hidden(p) {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("读取 %s: %w", p, err)
		}
		sum := sha256.Sum256(b)
		ct := contentTypes[path.Ext(p)]
		if ct == "" {
			ct = mime.TypeByExtension(path.Ext(p))
		}
		if ct == "" {
			ct = http.DetectContentType(b)
		}
		h.assets[p] = &asset{
			data: b, etag: `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`, contentType: ct,
			compressible: len(b) >= minCompressSize && compressibleType(ct),
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("web: 加载前端构建产物: %w", err)
	}
	// 构建时预压缩的 x.gz 挂到 x 上，不单独对外提供
	for p, a := range h.assets {
		orig, ok := h.assets[strings.TrimSuffix(p, precompressedExt)]
		if !strings.HasSuffix(p, precompressedExt) || !ok {
			continue
		}
		orig.pre = a.data
		delete(h.assets, p)
	}
	if idx, ok := h.assets[indexFile]; ok {
		idx.contentType = "text/html; charset=utf-8"
		h.index = idx
	}
	if idx, ok := h.assets[mobileIndex]; ok {
		idx.contentType = "text/html; charset=utf-8"
		h.mobile = idx
	}
	h.security = mw(http.HandlerFunc(h.serve))
	return h, nil
}

// hidden 报告路径中是否有以 "." 开头的段（占位文件等不对外提供）。
func hidden(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") && seg != "." {
			return true
		}
	}
	return false
}

// ServeHTTP 实现 http.Handler。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.security.ServeHTTP(w, r) }

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		h.plain(w, http.StatusMethodNotAllowed, "方法不允许")
		return
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") {
		h.notFound(w)
		return
	}
	for _, pre := range backendPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			h.notFound(w)
			return
		}
	}
	if p == mobilePrefix || strings.HasPrefix(p, mobilePrefix+"/") {
		h.serveMobile(w, r, p)
		return
	}
	if p == publicPrefix || strings.HasPrefix(p, publicPrefix+"/") {
		h.servePublic(w, r, p)
		return
	}
	// 确认页与授权页外壳：数据通过能力加载（第 12.4 节）。
	for _, pre := range []string{"/confirm", "/consent"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			id := strings.TrimPrefix(p, pre+"/")
			if p == pre || !shellID.MatchString(id) {
				h.notFound(w)
				return
			}
			if pre == "/confirm" {
				// 确认链接（confirmUrl）是站点根路径：移动设备转到移动端确认页（第 12.6 节）
				w.Header().Set("Vary", "User-Agent")
				if h.mobile != nil && isMobileUA(r.UserAgent()) {
					target := mobilePrefix + "/confirm/" + id
					if r.URL.RawQuery != "" {
						target += "?" + r.URL.RawQuery
					}
					w.Header().Set("Cache-Control", cacheNoStore)
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
			}
			h.serveIndex(w, r, cacheNoStore)
			return
		}
	}
	clean := path.Clean(p)
	if clean != p && clean+"/" != p {
		// 含 . / .. 段或重复斜杠的路径不做解析，避免歧义。
		h.notFound(w)
		return
	}
	if isSitePath(p) || isMobileMirrorPath(p) {
		// 应用站点（以及通知直达的助理对话、待我处理，ADR-245）：移动设备转到移动端（第 10.12 节、第 12.12.5 节）；未构建移动端时仍用桌面端。
		// 用户在手机上主动选择桌面版（?desktop=1，移动端 "打开桌面版"）时不跳转，并记入会话 Cookie。
		w.Header().Set("Vary", "User-Agent, Cookie")
		if h.mobile != nil && isMobileUA(r.UserAgent()) {
			switch r.URL.Query().Get(desktopParam) {
			case "1":
				http.SetCookie(w, &http.Cookie{Name: desktopCookie, Value: "1", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
				h.serveIndex(w, r, cacheNoStore)
				return
			case "0":
				http.SetCookie(w, &http.Cookie{Name: desktopCookie, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
			default:
				if c, err := r.Cookie(desktopCookie); err == nil && c.Value == "1" {
					h.serveIndex(w, r, cacheNoStore)
					return
				}
			}
			target := mobilePrefix + p
			if q := withoutDesktopParam(r.URL.RawQuery); q != "" {
				target += "?" + q
			}
			w.Header().Set("Cache-Control", cacheNoStore)
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		h.serveIndex(w, r, cacheRevalidate)
		return
	}
	name := strings.TrimPrefix(clean, "/")
	if name == "" || name == indexFile {
		h.serveIndex(w, r, cacheRevalidate)
		return
	}
	if a, ok := h.assets[name]; ok && !strings.HasSuffix(p, "/") {
		cc := cacheRevalidate
		if strings.HasPrefix(name, "assets/") {
			// vite 输出到 assets/ 的文件名带内容哈希，可以永久缓存。
			cc = cacheImmutable
		}
		h.write(w, r, a, cc)
		return
	}
	// 资源目录或带扩展名的路径不存在时返回 404，不回退到 index.html（避免把 HTML 当脚本返回）。
	if name == "assets" || strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
		h.notFound(w)
		return
	}
	h.serveIndex(w, r, cacheRevalidate)
}

// serveMobile 提供移动端 H5：/m/assets/* 为带哈希的资源，其余非资源路径回退到 m/index.html（第 12.6 节）。
func (h *Handler) serveMobile(w http.ResponseWriter, r *http.Request, p string) {
	clean := path.Clean(p)
	if clean != p && clean+"/" != p {
		h.notFound(w)
		return
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(clean, mobilePrefix), "/")
	if rel == "confirm" || strings.HasPrefix(rel, "confirm/") {
		if rel == "confirm" || !shellID.MatchString(strings.TrimPrefix(rel, "confirm/")) || strings.HasSuffix(p, "/") {
			h.notFound(w)
			return
		}
		h.serveMobileIndex(w, r, cacheNoStore)
		return
	}
	if rel == "" || rel == indexFile {
		h.serveMobileIndex(w, r, cacheRevalidate)
		return
	}
	if a, ok := h.assets["m/"+rel]; ok && !strings.HasSuffix(p, "/") && rel != indexFile {
		cc := cacheRevalidate
		if strings.HasPrefix(rel, "assets/") {
			cc = cacheImmutable
		}
		h.write(w, r, a, cc)
		return
	}
	if rel == "assets" || strings.HasPrefix(rel, "assets/") || path.Ext(rel) != "" {
		h.notFound(w)
		return
	}
	h.serveMobileIndex(w, r, cacheRevalidate)
}

// publicPrefix 是公开表单页的前缀（ADR-086，第 12.13 节）：/p/{app}/{form} 与进度页 /p/s/{token}。
const publicPrefix = "/p"

var (
	publicFormPath   = regexp.MustCompile(`^/p/[a-z][a-z0-9]{1,23}/[a-z][a-z0-9_]{0,62}$`)
	publicStatusPath = regexp.MustCompile(`^/p/s/[A-Za-z0-9._~-]{1,1000}$`)
)

// servePublic 以移动端产物提供公开表单页：无论桌面还是手机都用同一页面（响应式），不跳转；
// 地址中含进度令牌，页面不缓存。
func (h *Handler) servePublic(w http.ResponseWriter, r *http.Request, p string) {
	if !publicFormPath.MatchString(p) && !publicStatusPath.MatchString(p) {
		h.notFound(w)
		return
	}
	h.serveMobileIndex(w, r, cacheNoStore)
}

func (h *Handler) serveMobileIndex(w http.ResponseWriter, r *http.Request, cacheControl string) {
	if h.mobile == nil {
		h.plain(w, http.StatusServiceUnavailable, "移动端前端未构建：请先在 web/ 下执行 pnpm build")
		return
	}
	h.write(w, r, h.mobile, cacheControl)
}

// isSitePath 报告路径是否属于应用站点 /a/<key>…（正式版）或 /t/<key>…（测试版，第 12.12.1 节）。
func isSitePath(p string) bool {
	for _, pre := range []string{"/a/", "/t/"} {
		if strings.HasPrefix(p, pre) && len(p) > len(pre) {
			return true
		}
	}
	return false
}

// isMobileMirrorPath 报告控制台路径是否在移动端有同构页面、移动设备打开时应转到 /m（ADR-245）：
// 通知与 IM 工作通知里的助理对话深链 /assistant/c/<id> 与待我处理 /todo。
func isMobileMirrorPath(p string) bool {
	return p == "/todo" || (strings.HasPrefix(p, "/assistant/c/") && len(p) > len("/assistant/c/"))
}

const (
	// desktopParam 是应用站点地址上 "在手机上使用桌面版" 的查询参数：1 选择桌面版，0 取消（第 12.12.5 节）。
	desktopParam = "desktop"
	// desktopCookie 记录本次会话选择了桌面版（会话 Cookie，只影响界面选择，不涉及安全判定）。
	desktopCookie = "zeokeel_desktop"
)

// withoutDesktopParam 返回去掉 desktop 参数后的原始查询串；其余参数保持原样与顺序。
func withoutDesktopParam(raw string) string {
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, "&")
	kept := parts[:0]
	for _, kv := range parts {
		if k, _, _ := strings.Cut(kv, "="); k != desktopParam {
			kept = append(kept, kv)
		}
	}
	return strings.Join(kept, "&")
}

// mobileUA 匹配手机浏览器与企业微信、钉钉、飞书、微信的内置浏览器。
var mobileUA = regexp.MustCompile(`(?i)mobi|android|iphone|ipod|harmonyos|wxwork|micromessenger|dingtalk|lark|feishu`)

// isMobileUA 报告 User-Agent 是否来自移动设备（只用于选择界面，不涉及安全判定）。
func isMobileUA(ua string) bool { return ua != "" && mobileUA.MatchString(ua) }

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request, cacheControl string) {
	if h.index == nil {
		h.plain(w, http.StatusServiceUnavailable, "前端未构建：请先在 web/ 下执行 pnpm build")
		return
	}
	h.write(w, r, h.index, cacheControl)
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, a *asset, cacheControl string) {
	hd := w.Header()
	hd.Set("Content-Type", a.contentType)
	hd.Set("Cache-Control", cacheControl)
	body, etag := a.data, a.etag
	if a.compressible {
		// 可压缩资源总是声明 Vary，共享缓存才不会把 gzip 表示发给不支持的客户端
		hd.Add("Vary", "Accept-Encoding")
		if z := a.gzipped(); z != nil && acceptsGzip(r.Header.Get("Accept-Encoding")) {
			body, etag = z, a.gzipETag()
			hd.Set("Content-Encoding", "gzip")
		}
	}
	if cacheControl != cacheNoStore {
		hd.Set("ETag", etag)
	}
	// ServeContent 处理 If-None-Match、Range 与 HEAD（Range 作用于所选表示的字节）。
	// 内嵌文件没有修改时间：只用 ETag 做条件请求。
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func (h *Handler) notFound(w http.ResponseWriter) { h.plain(w, http.StatusNotFound, "未找到") }

func (h *Handler) plain(w http.ResponseWriter, status int, msg string) {
	hd := w.Header()
	hd.Set("Content-Type", "text/plain; charset=utf-8")
	hd.Set("Cache-Control", cacheNoStore)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg + "\n"))
}

// CSP 返回主站 Content-Security-Policy（第 16.2 节）。filesPublicURL 非空时把它的 origin 加入 connect-src 与 form-action；
// img-src 不包含文件域名。
func CSP(filesPublicURL string) (string, error) {
	files := ""
	if filesPublicURL != "" {
		o, err := originOf(filesPublicURL)
		if err != nil {
			return "", err
		}
		files = " " + o
	}
	return "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
		"connect-src 'self'" + files + "; frame-ancestors 'none'; worker-src 'self' blob:; base-uri 'none'; " +
		"form-action 'self'" + files, nil
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$|^\[[0-9A-Fa-f:.]+\](:[0-9]{1,5})?$`)

func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("web: files.public_url %q 无效: %w", raw, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || !hostPattern.MatchString(u.Host) {
		return "", errors.New("web: files.public_url 必须是 http(s) 绝对地址: " + raw)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// Permissions-Policy 取值（第 16.2 节、ADR-098）：站点页面（移动端 /m、应用站点 /a、测试版 /t、公开表单 /p）
// 开放摄像头与定位给本站（扫码、拍照、定位控件），控制台其他页面与 API 保持禁用。
const (
	permissionsDefault = "camera=(), microphone=(), geolocation=()"
	permissionsDevice  = "camera=(self), microphone=(), geolocation=(self)"
)

func permissionsPolicy(p string) string {
	if p == "/m" || strings.HasPrefix(p, "/m/") || isSitePath(p) ||
		(strings.HasPrefix(p, "/p/") && len(p) > len("/p/")) {
		return permissionsDevice
	}
	return permissionsDefault
}

// SecurityHeaders 返回为响应添加主站安全响应头的中间件（第 16.2 节）。cmd/zeokeel 用它包装整个站点的路由。
func SecurityHeaders(filesPublicURL string) (func(http.Handler) http.Handler, error) {
	csp, err := CSP(filesPublicURL)
	if err != nil {
		return nil, err
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hd := w.Header()
			hd.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			hd.Set("Content-Security-Policy", csp)
			hd.Set("X-Content-Type-Options", "nosniff")
			hd.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			hd.Set("Permissions-Policy", permissionsPolicy(r.URL.Path))
			// same-origin-allow-popups：本页打开的授权弹窗（个人 MCP 登录授权等）跳到对方站点后仍保留 opener 关系，
			// 原页面能判断弹窗是否关闭、回调页能通知原页面；same-origin 会切断关系，弹窗一跳走就被当作已关闭（ADR-484）
			hd.Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
			next.ServeHTTP(w, r)
		})
	}, nil
}
