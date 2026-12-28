package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 登录失败锁定（第 9.2.1 节）：15 分钟窗口内失败 5 次后锁定 15 分钟，只按用户名计数。
const (
	MaxLoginFailures = 5
	FailureWindow    = 15 * time.Minute
	LockDuration     = 15 * time.Minute
	mfaTTL           = 5 * time.Minute
)

// 会话与重新认证的默认值（配置文件 security.*，第 15.1.2 节）。
const (
	DefaultIdleTimeout     = 8 * time.Hour
	DefaultAbsoluteTimeout = 7 * 24 * time.Hour
	DefaultReauthWindow    = 5 * time.Minute
)

// platform.setting 中覆盖配置文件默认值的键（第 9.2、9.2.1 节）。
const (
	SettingSessionIdleTimeout     = "security.session_idle_timeout"
	SettingSessionAbsoluteTimeout = "security.session_absolute_timeout"
	SettingPasswordPolicy         = "security.password_policy"
)

// FirstPartyClientID 是浏览器会话 Principal 的 ClientID（第 8.2 节：web-console 会话视为拥有全部 scope）。
const FirstPartyClientID = "web-console"

// 认证方式（web_session.auth_methods）。
const (
	MethodPassword = "pwd"
	MethodTOTP     = "totp"
)

// Options 是认证服务的依赖与配置（由 cmd/zeokeel 注入）。
type Options struct {
	DB        store.Beginner  // runtime 连接池（zeokeel_platform_rw）
	Keyring   *crypto.Keyring // 解密 TOTP 种子
	Signer    *crypto.Signer  // 平台签名密钥（keyring.PlatformSigner()），签名 MFA 临时 Cookie
	PublicURL string          // server.public_url：站点 origin，用于 Origin 校验
	// IdleTimeout / AbsoluteTimeout / ReauthWindow 为配置文件中的默认值（0 表示规格默认值）。
	IdleTimeout     time.Duration
	AbsoluteTimeout time.Duration
	ReauthWindow    time.Duration
	// TOTPKeyID 是加密 TOTP 种子的 DEK（默认 dek_platform_secrets，第 4.4 节）。
	TOTPKeyID string
	// TrustedProxies 是 server.trusted_proxies：来自这些地址的请求按 X-Forwarded-For 识别客户端 IP（限流、会话 ip）。
	TrustedProxies []netip.Prefix
	// LoginRate / LoginBurst 是认证端点按 IP 的限流（0 表示默认 20 次/分钟、突发 30）。
	LoginRate  rate.Limit
	LoginBurst int
	// Outbound 用于上游 OIDC 的发现、JWKS、令牌与 UserInfo 请求（第 16.6 节）；为 nil 时不支持 OIDC 登录。
	Outbound *outbound.Client
	// IM 是企业微信、钉钉、飞书的协议客户端（ADR-083）；为 nil 时不支持 IM 登录。
	IM *imapi.Clients
	// LDAPRootCAs 是校验 LDAP 服务器证书的 CA（ldaps:// 与 StartTLS）；nil 使用系统根证书。
	LDAPRootCAs *x509.CertPool
	// LoginPath 是前端登录页，默认 /login；OIDC 登录失败时重定向到 LoginPath?error=<原因>。
	LoginPath string
	Now       func() time.Time
	Logger    *slog.Logger
	// SessionCacheTTL 是浏览器会话校验的进程内缓存时长（ADR-251，生产 5 秒）；0 = 不缓存。
	// auth_revoked 事件、登出、重新认证与改密码会立即失效本实例缓存；其它实例上最多滞后 TTL。
	SessionCacheTTL time.Duration
}

// Service 提供本地登录、TOTP、重新认证、BFF 会话（第 9.2 节），实现 contract.SessionVerifier。
type Service struct {
	o      Options
	origin string
	// httpSite：public_url 是 http（未配置 HTTPS 的站点），经非回环地址的纯 HTTP 访问时会话 Cookie 不带 __Host- 与 Secure（ADR-521）。
	httpSite bool
	limiter  *httpx.IPLimiter
	oidc     oidcCache
	wa       *webauthn.WebAuthn

	sessMu    sync.Mutex
	sessCache map[string]sessionCacheEntry // id_hash → 已校验的会话

	mu       sync.Mutex
	settings *sessionSettings
	dummy    string // 不存在的用户也执行一次哈希校验，使响应时间一致
	dummyErr error
	once     sync.Once
}

type sessionSettings struct {
	idle, absolute time.Duration
	loadedAt       time.Time
}

var _ contract.SessionVerifier = (*Service)(nil)

// New 创建认证服务。
func New(o Options) (*Service, error) {
	if o.DB == nil || o.Signer == nil || o.PublicURL == "" {
		return nil, errors.New("auth: DB、Signer、PublicURL 必填")
	}
	origin, err := siteOrigin(o.PublicURL)
	if err != nil {
		return nil, err
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = DefaultIdleTimeout
	}
	if o.AbsoluteTimeout <= 0 {
		o.AbsoluteTimeout = DefaultAbsoluteTimeout
	}
	if o.ReauthWindow <= 0 {
		o.ReauthWindow = DefaultReauthWindow
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.TOTPKeyID == "" {
		o.TOTPKeyID = DefaultTOTPKeyID
	}
	if o.LoginRate <= 0 {
		o.LoginRate = DefaultLoginRate
	}
	if o.LoginBurst <= 0 {
		o.LoginBurst = DefaultLoginBurst
	}
	if o.LoginPath == "" {
		o.LoginPath = "/login"
	}
	wa, err := newWebAuthn(o.PublicURL, origin)
	if err != nil {
		return nil, fmt.Errorf("auth: WebAuthn 配置: %w", err)
	}
	return &Service{o: o, origin: origin, httpSite: strings.HasPrefix(origin, "http://"), wa: wa, limiter: httpx.NewIPLimiter(o.LoginRate, o.LoginBurst), oidc: oidcCache{m: map[string]*oidcClient{}}}, nil
}

// Register 注册 /auth/* 路由（第 10.12 节）。
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /auth/login", s.limited(s.handleLogin))
	mux.HandleFunc("POST /auth/mfa", s.limited(s.handleMFA))
	mux.HandleFunc("POST /auth/reauth", s.limited(s.handleReauth))
	mux.HandleFunc("POST /auth/logout", s.handleLogout)
	mux.HandleFunc("GET /auth/session", s.handleSession)
	mux.HandleFunc("POST /auth/password", s.limited(s.handlePasswordChange))
	mux.HandleFunc("POST /auth/totp/setup", s.limited(s.handleTOTPSetup))
	mux.HandleFunc("POST /auth/totp/enable", s.limited(s.handleTOTPEnable))
	mux.HandleFunc("POST /auth/totp/disable", s.limited(s.handleTOTPDisable))
	mux.HandleFunc("POST /auth/totp/recovery-codes", s.limited(s.handleRecoveryCodes))
	mux.HandleFunc("GET /auth/idps", s.handleListIdPs)
	mux.HandleFunc("GET /auth/oidc/{idp}/login", s.limited(s.handleOIDCStart("login")))
	mux.HandleFunc("GET /auth/oidc/{idp}/reauth", s.limited(s.handleOIDCStart("reauth")))
	mux.HandleFunc("GET /auth/oidc/{idp}/callback", s.limited(s.handleOIDCCallback))
	mux.HandleFunc("GET /auth/im/{idp}/login", s.limited(s.handleIMStart("login")))
	mux.HandleFunc("GET /auth/im/{idp}/reauth", s.limited(s.handleIMStart("reauth")))
	mux.HandleFunc("GET /auth/im/{idp}/callback", s.limited(s.handleIMCallback))
	mux.HandleFunc("POST /auth/webauthn/{ceremony}/begin", s.limited(s.handleWebAuthnBegin))
	mux.HandleFunc("POST /auth/webauthn/{ceremony}/finish", s.limited(s.handleWebAuthnFinish))
}

// Handler 返回只包含 /auth/* 路由的 http.Handler。
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return mux
}

func (s *Service) now() time.Time { return s.o.Now().UTC() }

func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW}, fn)
}

// HandleEvent 处理 zeokeel_events：settings_changed 使会话时长设置缓存失效。
func (s *Service) HandleEvent(e store.Event) {
	if e.Type == store.EventSettingsChanged && (e.Key == "" || strings.HasPrefix(e.Key, "security.")) {
		s.InvalidateAll()
	}
	if e.Type == store.EventAuthRevoked {
		if id, err := uuid.Parse(e.User); err == nil {
			s.forgetUserSessions(id)
		} else if e.Client == "" {
			s.forgetAllSessions()
		}
	}
}

// InvalidateAll 清空缓存（listen 连接重连后）。
func (s *Service) InvalidateAll() {
	s.mu.Lock()
	s.settings = nil
	s.mu.Unlock()
	s.forgetAllSessions()
}

// ---- 会话缓存（ADR-251）----

type sessionCacheEntry struct {
	row sessionRow
	at  time.Time
}

// sessionCacheMax 是缓存条数上限：超过时先清掉过期条目，仍超过则整体清空（防止大量一次性 Cookie 撑大内存）。
const sessionCacheMax = 20000

func (s *Service) cachedSession(idHash string, now time.Time) (*sessionRow, bool) {
	if s.o.SessionCacheTTL <= 0 {
		return nil, false
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	e, ok := s.sessCache[idHash]
	if !ok || now.Sub(e.at) >= s.o.SessionCacheTTL || now.Before(e.at) {
		return nil, false
	}
	row := e.row
	return &row, true
}

func (s *Service) rememberSession(row *sessionRow, now time.Time) {
	if s.o.SessionCacheTTL <= 0 {
		return
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if s.sessCache == nil {
		s.sessCache = map[string]sessionCacheEntry{}
	}
	if len(s.sessCache) >= sessionCacheMax {
		for k, e := range s.sessCache {
			if now.Sub(e.at) >= s.o.SessionCacheTTL {
				delete(s.sessCache, k)
			}
		}
		if len(s.sessCache) >= sessionCacheMax {
			s.sessCache = map[string]sessionCacheEntry{}
		}
	}
	s.sessCache[row.idHash] = sessionCacheEntry{row: *row, at: now}
}

func (s *Service) forgetSession(idHash string) {
	s.sessMu.Lock()
	delete(s.sessCache, idHash)
	s.sessMu.Unlock()
}

func (s *Service) forgetUserSessions(userID uuid.UUID) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	for k, e := range s.sessCache {
		if e.row.userID == userID {
			delete(s.sessCache, k)
		}
	}
}

func (s *Service) forgetAllSessions() {
	s.sessMu.Lock()
	s.sessCache = nil
	s.sessMu.Unlock()
}

// timeouts 返回会话闲置与绝对有效期：platform.setting 中的同名键覆盖配置文件默认值（缓存 60 秒）。
func (s *Service) timeouts(ctx context.Context) (idle, absolute time.Duration, err error) {
	s.mu.Lock()
	st := s.settings
	s.mu.Unlock()
	if st != nil && time.Since(st.loadedAt) < time.Minute {
		return st.idle, st.absolute, nil
	}
	st = &sessionSettings{idle: s.o.IdleTimeout, absolute: s.o.AbsoluteTimeout, loadedAt: time.Now()}
	err = store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		for key, dst := range map[string]*time.Duration{SettingSessionIdleTimeout: &st.idle, SettingSessionAbsoluteTimeout: &st.absolute} {
			raw, err := store.GetSetting(ctx, tx, key)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			d, err := parseDurationSetting(raw)
			if err != nil {
				s.o.Logger.WarnContext(ctx, "会话时长设置无效，使用默认值", "key", key, "err", err)
				continue
			}
			*dst = d
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("读取会话设置: %w", err)
	}
	s.mu.Lock()
	s.settings = st
	s.mu.Unlock()
	return st.idle, st.absolute, nil
}

// ---- 会话 ----

func hashID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

type sessionRow struct {
	idHash      string
	userID      uuid.UUID
	authTime    time.Time
	authMethods []string
}

// lookupSession 读取并校验 Cookie 对应的会话（过期、闲置、用户状态），必要时更新 last_seen。
func (s *Service) lookupSession(r *http.Request) (*sessionRow, error) {
	sid := s.sessionCookieValue(r)
	if sid == "" {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未登录")
	}
	ctx := r.Context()
	idle, absolute, err := s.timeouts(ctx)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "读取会话设置失败")
	}
	now := s.now()
	if cached, ok := s.cachedSession(hashID(sid), now); ok {
		return cached, nil
	}
	row := &sessionRow{idHash: hashID(sid)}
	valid := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var created, lastSeen, expires time.Time
		var status string
		var service bool
		err := tx.QueryRow(ctx, q("get_session"), row.idHash).Scan(&row.userID, &row.authTime, &row.authMethods, &created, &lastSeen, &expires, &status, &service)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !expires.After(now) || now.Sub(created) >= absolute || now.Sub(lastSeen) >= idle {
			_, err := tx.Exec(ctx, q("delete_session"), row.idHash)
			return err
		}
		if status != "active" || service {
			return nil
		}
		valid = true
		if now.Sub(lastSeen) >= time.Minute {
			_, err = tx.Exec(ctx, q("touch_session"), row.idHash, now)
		}
		return err
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "读取会话失败", "err", err)
		return nil, contract.Errorf(contract.CodeUnavailable, "读取会话失败")
	}
	if !valid {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "会话已失效，请重新登录")
	}
	s.rememberSession(row, now)
	return row, nil
}

// VerifySession 实现 contract.SessionVerifier：非 GET 请求先校验 Origin（403），再校验会话 Cookie（401）。
func (s *Service) VerifySession(r *http.Request) (*contract.Principal, error) {
	if !s.originOK(r) {
		return nil, contract.Errorf(contract.CodeForbidden, "请求来源不允许")
	}
	row, err := s.lookupSession(r)
	if err != nil {
		return nil, err
	}
	return &contract.Principal{UserID: row.userID, ClientID: FirstPartyClientID, Channel: contract.ChannelUI, AuthTime: row.authTime.UTC(),
		SessionHash: row.idHash}, nil
}

// ReauthRequired 判断会话的 auth_time 是否超出 security.reauth_window（第 9.2.4 节）。
func (s *Service) ReauthRequired(p *contract.Principal) bool {
	return p == nil || s.now().Sub(p.AuthTime) > s.o.ReauthWindow
}

func newSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成会话 ID: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// createSession 在 tx 中清除失败计数、创建会话、记录最近登录时间；返回会话 ID（只在 Cookie 中出现）。
// authTime 是本次认证时间（本地登录为当前时间；OIDC 取 ID Token 的 auth_time）。
func (s *Service) createSession(ctx context.Context, tx pgx.Tx, r *http.Request, userID uuid.UUID, username string, methods []string, authTime time.Time) (string, error) {
	_, absolute, err := s.timeouts(ctx)
	if err != nil {
		return "", err
	}
	id, err := newSessionID()
	if err != nil {
		return "", err
	}
	now := s.now()
	if _, err := tx.Exec(ctx, q("clear_failures"), failureKey(username)); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, q("insert_session"), hashID(id), userID, authTime.UTC(), now, methods, now.Add(absolute), httpx.ClientIP(r, s.o.TrustedProxies), r.UserAgent()); err != nil {
		return "", fmt.Errorf("创建会话: %w", err)
	}
	if _, err := tx.Exec(ctx, q("update_login"), userID, now); err != nil {
		return "", err
	}
	return id, nil
}

// RevokeUserSessions 删除用户的全部会话并通知各实例（platform.user.revoke_sessions、停用用户，第 9.2 节）。
// 在调用方事务中执行，NOTIFY 随提交送达。
func RevokeUserSessions(ctx context.Context, db store.DBTX, userID string) error {
	if _, err := db.Exec(ctx, q("delete_user_sessions"), userID); err != nil {
		return fmt.Errorf("删除用户会话: %w", err)
	}
	return store.NotifyEvent(ctx, db, store.Event{Type: store.EventAuthRevoked, User: userID})
}

// EncryptTOTPSecret 按第 4.4 节格式加密 TOTP 种子（Base32），写入 users.totp_secret。
func EncryptTOTPSecret(kr *crypto.Keyring, dekID, secret string) (string, error) {
	return kr.Encrypt(dekID, []byte(secret))
}

// ---- 失败计数 ----

func failureKey(username string) string { return "user:" + strings.ToLower(username) }

// locked 判断用户名当前是否处于锁定期。
func (s *Service) locked(ctx context.Context, tx pgx.Tx, username string) (bool, error) {
	var until *time.Time
	err := tx.QueryRow(ctx, q("locked_until"), failureKey(username)).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return until != nil && until.After(s.now()), nil
}

func (s *Service) recordFailure(ctx context.Context, username string) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("record_failure"), failureKey(username), s.now(), FailureWindow, MaxLoginFailures, LockDuration)
		return err
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "记录登录失败计数失败", "err", err)
	}
}

// ---- 用户与凭据 ----

type userRow struct {
	id       uuid.UUID
	username string
	status   string
	service  bool
	pwHash   string
	totpEnc  string
}

func (u *userRow) canLogin() bool {
	return u != nil && u.status == "active" && !u.service && u.pwHash != ""
}

func (s *Service) dummyHash() string {
	s.once.Do(func() { s.dummy, s.dummyErr = crypto.HashPassword("zeokeel-dummy-password") })
	return s.dummy
}

// checkPassword 校验密码；用户不存在或不能登录时仍执行一次哈希计算。
func (s *Service) checkPassword(u *userRow, password string) bool {
	if !u.canLogin() {
		_, _ = crypto.VerifyPassword(password, s.dummyHash())
		return false
	}
	ok, err := crypto.VerifyPassword(password, u.pwHash)
	return err == nil && ok
}

func (s *Service) maybeRehash(ctx context.Context, u *userRow, password string) {
	if !crypto.NeedsRehash(u.pwHash) {
		return
	}
	h, err := crypto.HashPassword(password)
	if err != nil {
		return
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("rehash_password"), u.id, h, s.now())
		return err
	})
	if err != nil {
		s.o.Logger.WarnContext(ctx, "更新密码哈希参数失败", "err", err)
	}
}

// ---- HTTP ----

const maxBody = 64 << 10

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpx.WriteJSON(w, status, v, httpx.JSONOptions{CacheControl: "no-store"})
}

func writeErr(w http.ResponseWriter, e *contract.Error) { writeJSON(w, e.Code.HTTPStatus(), e) }

// errLoginFailed 是所有登录失败（密码错误、锁定、用户不存在、停用、服务账号）共用的响应，不泄露账号是否存在。
func errLoginFailed() *contract.Error {
	return contract.Errorf(contract.CodeUnauthenticated, "用户名或密码错误")
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody)).Decode(v)
}

func (s *Service) checkOrigin(w http.ResponseWriter, r *http.Request) bool {
	if s.originOK(r) {
		return true
	}
	writeErr(w, contract.Errorf(contract.CodeForbidden, "请求来源不允许"))
	return false
}

// handleLogin：POST /auth/login（第 9.2.1 节）。
func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		// IdP 非空时以该 LDAP 身份提供方的目录账号登录（第 9.1 节）。
		IdP string `json:"idp"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	ctx := r.Context()
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if username == "" {
		writeErr(w, errLoginFailed())
		return
	}
	if in.IdP != "" {
		s.ldapLogin(w, r, in.IdP, username, in.Password)
		return
	}
	var u *userRow
	var isLocked bool
	passwordOn, isAdmin := true, false
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		// 账号密码登录已关闭（ADR-423）时仍照常校验密码（锁定与失败计数不变），密码正确后只放行平台管理员（ADR-551）
		if passwordOn, err = platform.PasswordLoginOn(ctx, tx); err != nil {
			return err
		}
		if isLocked, err = s.locked(ctx, tx, username); err != nil {
			return err
		}
		row := &userRow{username: username}
		err = tx.QueryRow(ctx, q("user_by_username"), username).Scan(&row.id, &row.status, &row.service, &row.pwHash, &row.totpEnc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		u = row
		if !passwordOn {
			return tx.QueryRow(ctx, q("user_is_platform_admin"), row.id).Scan(&isAdmin)
		}
		return nil
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "登录查询失败", "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	if isLocked {
		_, _ = crypto.VerifyPassword(in.Password, s.dummyHash())
		writeErr(w, errLoginFailed())
		return
	}
	if !s.checkPassword(u, in.Password) {
		s.recordFailure(ctx, username)
		writeErr(w, errLoginFailed())
		return
	}
	if !passwordOn && !isAdmin {
		writeErr(w, contract.Errorf(contract.CodeForbidden, "账号密码登录已关闭（仅平台管理员可用），请用登录页上的其他方式登录"))
		return
	}
	s.maybeRehash(ctx, u, in.Password)
	s.passwordVerified(w, r, u)
}

// passwordVerified 是密码（本地或 LDAP 目录）校验通过后的收尾：启用了 TOTP 或注册了 WebAuthn 凭据的用户
// 返回 mfa_required（methods 列出可用的第二因素）并下发 MFA 临时 Cookie，否则创建会话。
func (s *Service) passwordVerified(w http.ResponseWriter, r *http.Request, u *userRow) {
	var methods []string
	if u.totpEnc != "" {
		methods = append(methods, MethodTOTP)
	}
	has, err := s.hasWebAuthn(r.Context(), u.id)
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	if has {
		methods = append(methods, MethodWebAuthn)
	}
	if len(methods) > 0 {
		tok := signMFA(s.o.Signer, mfaState{UserID: u.id.String(), Username: u.username, Expires: s.now().Add(mfaTTL).Unix()})
		s.setMFACookie(w, r, tok, mfaTTL)
		writeJSON(w, http.StatusOK, map[string]any{"status": "mfa_required", "methods": methods})
		return
	}
	s.finishLogin(w, r, u, []string{MethodPassword})
}

func (s *Service) finishLogin(w http.ResponseWriter, r *http.Request, u *userRow, methods []string) {
	var id string
	err := s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = s.createSession(ctx, tx, r, u.id, u.username, methods, s.now())
		return err
	})
	if err != nil {
		s.o.Logger.ErrorContext(r.Context(), "创建会话失败", "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	s.setSessionCookie(w, r, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Service) loadUser(ctx context.Context, id uuid.UUID) (*userRow, bool, error) {
	var u *userRow
	var isLocked bool
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row := &userRow{id: id}
		err := tx.QueryRow(ctx, q("user_by_id"), id).Scan(&row.username, &row.status, &row.service, &row.pwHash, &row.totpEnc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		u = row
		isLocked, err = s.locked(ctx, tx, row.username)
		return err
	})
	return u, isLocked, err
}

// handleMFA：POST /auth/mfa，第二步校验 TOTP。失败计入用户名的失败计数。
func (s *Service) handleMFA(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	var in struct {
		Code         string `json:"code"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	c, err := r.Cookie(s.mfaCookie(r))
	if err != nil {
		writeErr(w, errLoginFailed())
		return
	}
	st, ok := verifyMFA(s.o.Signer, c.Value, s.now())
	uid, perr := uuid.Parse(st.UserID)
	if !ok || perr != nil {
		s.clearMFACookie(w, r)
		writeErr(w, contract.Errorf(contract.CodeUnauthenticated, "验证已过期，请重新登录"))
		return
	}
	ctx := r.Context()
	u, isLocked, err := s.loadUser(ctx, uid)
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	// 密码已在第一步校验（本地或 LDAP 目录），此处只要求用户仍可登录。
	if isLocked || u == nil || u.status != "active" || u.service || u.totpEnc == "" {
		writeErr(w, errLoginFailed())
		return
	}
	if !s.checkSecondFactor(ctx, u, in.Code, in.RecoveryCode) {
		s.recordFailure(ctx, u.username)
		writeErr(w, contract.Errorf(contract.CodeUnauthenticated, "验证码错误"))
		return
	}
	s.clearMFACookie(w, r)
	s.finishLogin(w, r, u, []string{MethodPassword, MethodTOTP})
}

// handleReauth：POST /auth/reauth（第 9.2.4 节）。本地用户输入密码（启用 TOTP 时另输入验证码）；
// 成功后更新当前会话的 auth_time 与 auth_methods，不创建新会话。失败计入失败计数。
func (s *Service) handleReauth(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	sess, err := s.lookupSession(r)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			writeErr(w, ce)
		}
		return
	}
	var in struct {
		Password     string `json:"password"`
		TOTP         string `json:"totp"`
		RecoveryCode string `json:"recoveryCode"`
		ReturnTo     string `json:"returnTo"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	ctx := r.Context()
	u, isLocked, err := s.loadUser(ctx, sess.userID)
	if err != nil || u == nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法重新认证"))
		return
	}
	if isLocked {
		writeErr(w, errLoginFailed())
		return
	}
	methods := []string{MethodPassword}
	var ok bool
	if u.pwHash == "" && u.status == "active" && !u.service {
		// 没有本地密码的用户（LDAP 目录账号）用目录密码重新认证。
		ok, err = s.checkDirectoryPassword(ctx, u.id, in.Password)
		if err != nil {
			s.o.Logger.WarnContext(ctx, "目录密码校验出错", "user", u.id, "err", err)
		}
	} else {
		ok = s.checkPassword(u, in.Password)
	}
	if ok && u.totpEnc != "" {
		ok = s.checkSecondFactor(ctx, u, in.TOTP, in.RecoveryCode)
		methods = append(methods, MethodTOTP)
	}
	if !ok {
		s.recordFailure(ctx, u.username)
		writeErr(w, errLoginFailed())
		return
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, q("clear_failures"), failureKey(u.username)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, q("reauth_session"), sess.idHash, s.now(), methods)
		return err
	})
	s.forgetSession(sess.idHash) // 认证时间已变：丢弃会话缓存（ADR-251）
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法重新认证"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "returnTo": SafeReturnTo(in.ReturnTo)})
}

// handleLogout：POST /auth/logout，删除会话并清除 Cookie。
func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	if sid := s.sessionCookieValue(r); sid != "" {
		err := s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q("delete_session"), hashID(sid))
			return err
		})
		s.forgetSession(hashID(sid))
		if err != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "登出失败"))
			return
		}
	}
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// handleSession：GET /auth/session，返回当前会话（前端判断登录状态与是否需要重新认证）。
func (s *Service) handleSession(w http.ResponseWriter, r *http.Request) {
	row, err := s.lookupSession(r)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			writeErr(w, ce)
		}
		return
	}
	out := map[string]any{
		"userId": row.userID.String(), "authTime": row.authTime.UTC(), "authMethods": row.authMethods,
		"reauthRequired": s.now().Sub(row.authTime) > s.o.ReauthWindow, "totpEnabled": false,
	}
	u, _, err := s.loadUser(r.Context(), row.userID)
	if err == nil && u != nil && u.totpEnc != "" {
		out["totpEnabled"] = true
		if d, err := s.decryptTOTP(u.totpEnc); err == nil {
			out["recoveryCodesRemaining"] = len(d.Recovery)
		}
	}
	if err == nil && u != nil {
		// 有本地密码的账号可以在个人设置中修改密码（POST /auth/password，ADR-120）
		out["localPassword"] = u.pwHash != "" && !u.service
		if opts, err := s.reauthOptions(r.Context(), u); err == nil {
			out["reauth"] = opts
		} else {
			s.o.Logger.WarnContext(r.Context(), "读取重新认证方式失败", "user", u.id, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, out)
}
