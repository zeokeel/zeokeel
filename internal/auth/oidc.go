package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 上游 OIDC 登录（第 9.2.2 节）与 OIDC 用户的重新认证（第 9.2.4 节）。
var oidcCookieName = "__Host-" + brand.ID + "_oidc"

const (
	// oidcStatePurpose 是 state / nonce / PKCE verifier 临时 Cookie 的签名用途标签。
	oidcStatePurpose crypto.Purpose = "oidc_state"
	oidcStateTTL                    = 5 * time.Minute
	oidcProviderTTL                 = time.Hour
	// MethodOIDC 是 web_session.auth_methods 中的 OIDC 登录方式。
	MethodOIDC = "oidc"
)

// 回调失败时重定向到登录页的 error 参数（重新认证失败时为发起页的 reauth_error 参数）。
const (
	oidcErrFailed      = "oidc_failed"     // 协议或校验失败（state、nonce、签名、令牌交换等）
	oidcErrDenied      = "access_denied"   // 用户在 IdP 拒绝或 IdP 返回错误
	oidcErrNotAllowed  = "not_allowed"     // 不能映射为可登录的平台用户（第 9.1 节）
	oidcErrMismatch    = "mismatch"        // 重新认证：sub 与会话用户的身份不一致
	oidcErrUnavailable = "idp_unavailable" // 连不上 IdP：地址、证书或发现文档有问题（ADR-550）
	oidcErrStale       = "stale"           // 重新认证：auth_time 早于发起时间
	oidcErrNoAuthTime  = "no_auth_time"    // 重新认证：IdP 没有返回 auth_time（ADR-550）
)

// defaultIDTokenAlgs 是手工配置端点且未声明算法时接受的 ID Token 签名算法（不含 none 与 HMAC）。
var defaultIDTokenAlgs = []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512", "EdDSA"}

type oidcState struct {
	IdP      string `json:"i"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	ReturnTo string `json:"r"`
	Mode     string `json:"m"` // login | reauth
	User     string `json:"u,omitempty"`
	Started  int64  `json:"t"`
	Expires  int64  `json:"e"`
}

func signState(signer *crypto.Signer, purpose crypto.Purpose, v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(signer.Sign(purpose, b))
}

func verifyState(signer *crypto.Signer, purpose crypto.Purpose, tok string, v any) bool {
	p, m, ok := strings.Cut(tok, ".")
	if !ok {
		return false
	}
	b, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(m)
	if err1 != nil || err2 != nil || !signer.Verify(purpose, b, mac) {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// outboundTransport 让 go-oidc / oauth2 的 HTTP 请求经过统一出站客户端（第 16.6 节：上游 OIDC 发现与 JWKS）。
type outboundTransport struct{ c *outbound.Client }

func (t outboundTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.c.Do(r.Context(), r)
}

// oidcClient 是一个 IdP 的已初始化客户端（发现文档、JWKS 由 go-oidc 缓存）。
type oidcClient struct {
	cfg      OIDCConfig
	provider *oidc.Provider
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	http     *http.Client
	at       time.Time
}

type oidcCache struct {
	mu sync.Mutex
	m  map[string]*oidcClient // 键：idp id + 配置摘要
}

// httpClientWithCA 返回额外信任 caPEM 的出站 HTTP 客户端（身份源配置的企业内部 CA，ADR-550）。
func (s *Service) httpClientWithCA(caPEM string) (*http.Client, error) {
	if s.o.Outbound == nil {
		return nil, errors.New("未配置出站客户端，不能对接上游 OIDC")
	}
	ob, err := s.o.Outbound.WithExtraRootCAs([]byte(caPEM))
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: outboundTransport{ob}}, nil
}

func (s *Service) oidcClientFor(ctx context.Context, row *idpRow) (*oidcClient, error) {
	sum := sha256.Sum256(append(append([]byte{}, row.config...), row.secretEnc...))
	key := row.id.String() + ":" + hex.EncodeToString(sum[:8])
	s.oidc.mu.Lock()
	c := s.oidc.m[key]
	s.oidc.mu.Unlock()
	if c != nil && time.Since(c.at) < oidcProviderTTL {
		return c, nil
	}
	var cfg OIDCConfig
	if err := json.Unmarshal(row.config, &cfg); err != nil {
		return nil, fmt.Errorf("IdP 配置无效: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("IdP 配置无效: %w", err)
	}
	secret, err := s.idpSecret(row)
	if err != nil {
		return nil, err
	}
	hc, err := s.httpClientWithCA(cfg.CACert)
	if err != nil {
		return nil, err
	}
	// Provider 保存该 context 用于之后拉取 JWKS，因此不能使用请求的 context。
	pctx := oidc.ClientContext(context.WithoutCancel(ctx), hc)
	var provider *oidc.Provider
	vcfg := &oidc.Config{ClientID: cfg.ClientID, Now: s.now}
	if e := cfg.Endpoints; e != nil {
		provider = (&oidc.ProviderConfig{IssuerURL: cfg.Issuer, AuthURL: e.AuthorizationEndpoint, TokenURL: e.TokenEndpoint,
			JWKSURL: e.JWKSURI, UserInfoURL: e.UserInfoEndpoint, Algorithms: e.Algorithms}).NewProvider(pctx)
		if len(e.Algorithms) == 0 {
			vcfg.SupportedSigningAlgs = defaultIDTokenAlgs
		}
	} else {
		provider, err = oidc.NewProvider(pctx, cfg.Issuer)
		if err != nil {
			return nil, fmt.Errorf("读取 IdP 发现文档: %w", err)
		}
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	ep := provider.Endpoint()
	ep.AuthStyle = oauth2.AuthStyleInHeader
	if cfg.TokenAuthMethod == "client_secret_post" {
		ep.AuthStyle = oauth2.AuthStyleInParams
	}
	c = &oidcClient{
		cfg: cfg, provider: provider, verifier: provider.Verifier(vcfg), http: hc, at: time.Now(),
		oauth: oauth2.Config{ClientID: cfg.ClientID, ClientSecret: secret, Endpoint: ep, Scopes: scopes,
			RedirectURL: s.origin + "/auth/oidc/" + row.id.String() + "/callback"},
	}
	s.oidc.mu.Lock()
	for k := range s.oidc.m {
		if strings.HasPrefix(k, row.id.String()+":") {
			delete(s.oidc.m, k)
		}
	}
	s.oidc.m[key] = c
	s.oidc.mu.Unlock()
	return c, nil
}

func setOIDCCookie(w http.ResponseWriter, v string) {
	http.SetCookie(w, &http.Cookie{Name: oidcCookieName, Value: v, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: int(oidcStateTTL / time.Second)})
}

func clearOIDCCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: oidcCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// handleOIDCStart：GET /auth/oidc/{idp}/login 与 /auth/oidc/{idp}/reauth。生成 state、nonce 与 PKCE（S256），
// 存入签名的临时 Cookie（5 分钟），重定向到 IdP。重新认证要求当前会话用户在该 IdP 有外部身份，
// 授权请求带 prompt=login&max_age=0。
func (s *Service) handleOIDCStart(mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		row, err := s.loadIdP(ctx, r.PathValue("idp"), IdPKindOIDC)
		if errors.Is(err, errNoIdP) {
			writeErr(w, contract.Errorf(contract.CodeNotFound, "身份提供方不存在或未启用"))
			return
		}
		if err != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "读取身份提供方失败"))
			return
		}
		st := oidcState{IdP: row.id.String(), State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
			ReturnTo: SafeReturnTo(r.URL.Query().Get("returnTo")), Mode: mode, Started: s.now().Unix(), Expires: s.now().Add(oidcStateTTL).Unix()}
		var extra []oauth2.AuthCodeOption
		if mode == "reauth" {
			sess, err := s.lookupSession(r)
			if err != nil {
				writeErr(w, contract.AsError(err))
				return
			}
			subs, err := s.identitySubjects(ctx, row.id, sess.userID)
			if err != nil {
				writeErr(w, contract.Errorf(contract.CodeUnavailable, "读取外部身份失败"))
				return
			}
			if len(subs) == 0 {
				writeErr(w, contract.Errorf(contract.CodeForbidden, "当前用户不是通过该身份提供方登录的"))
				return
			}
			st.User = sess.userID.String()
			extra = append(extra, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
		}
		c, err := s.oidcClientFor(ctx, row)
		if err != nil {
			// 连不上 IdP（地址、证书、发现文档）：回到登录页或确认页提示，不输出 JSON（ADR-550）
			s.o.Logger.ErrorContext(ctx, "初始化上游 OIDC 失败", "idp", row.id, "err", err)
			s.oidcFail(w, r, &st, oidcErrUnavailable, "暂时无法连接身份提供方", err)
			return
		}
		opts := append([]oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(st.Nonce)}, extra...)
		setOIDCCookie(w, signState(s.o.Signer, oidcStatePurpose, st))
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, c.oauth.AuthCodeURL(st.State, opts...), http.StatusFound)
	}
}

func (s *Service) identitySubjects(ctx context.Context, idp, user uuid.UUID) ([]string, error) {
	var out []string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("user_identities"), idp, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sub string
			if err := rows.Scan(&sub); err != nil {
				return err
			}
			out = append(out, sub)
		}
		return rows.Err()
	})
	return out, err
}

// oidcFail 结束回调：登录失败回到登录页（?error=），重新认证失败回到发起页（?reauth_error=）。
func (s *Service) oidcFail(w http.ResponseWriter, r *http.Request, st *oidcState, code, reason string, err error) {
	s.o.Logger.WarnContext(r.Context(), "OIDC 回调失败", "idp", r.PathValue("idp"), "code", code, "reason", reason, "err", err)
	w.Header().Set("Cache-Control", "no-store")
	if st != nil && st.Mode == "reauth" {
		u, err := url.Parse("/")
		if isLocalURL(st.ReturnTo) {
			if parsed, perr := url.Parse(st.ReturnTo); perr == nil {
				u = parsed
			}
		}
		if err != nil {
			u = &url.URL{Path: "/"}
		}
		q := u.Query()
		q.Set("reauth_error", code)
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	}
	http.Redirect(w, r, s.o.LoginPath+"?error="+url.QueryEscape(code), http.StatusFound)
}

// isLocalURL 是站内相对路径校验的布尔形式；函数名符合重定向前安全检查的命名约定（ADR-560）。
func isLocalURL(s string) bool {
	return s != "" && SafeReturnTo(s) == s
}

// handleOIDCCallback：GET /auth/oidc/{idp}/callback。校验 state Cookie、用授权码 + PKCE verifier 换取令牌、
// 用 go-oidc 校验 ID Token（签名、iss、aud、exp）与 nonce，然后按第 9.1 节映射用户并创建会话（auth_methods = ["oidc"]，
// auth_time 取 ID Token 的 auth_time，缺失时取当前时间）；重新认证时更新当前会话。
func (s *Service) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	clearOIDCCookie(w)
	var st oidcState
	c, err := r.Cookie(oidcCookieName)
	if err != nil || !verifyState(s.o.Signer, oidcStatePurpose, c.Value, &st) || st.Expires <= s.now().Unix() || st.IdP != r.PathValue("idp") {
		s.oidcFail(w, r, nil, oidcErrFailed, "状态 Cookie 缺失、无效、过期或不属于该 IdP", nil)
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		s.oidcFail(w, r, &st, oidcErrFailed, "state 不匹配", nil)
		return
	}
	if e := q.Get("error"); e != "" {
		s.oidcFail(w, r, &st, oidcErrDenied, "IdP 返回错误", errors.New(e))
		return
	}
	row, err := s.loadIdP(ctx, st.IdP, IdPKindOIDC)
	if err != nil {
		s.oidcFail(w, r, &st, oidcErrFailed, "读取 IdP 失败", err)
		return
	}
	oc, err := s.oidcClientFor(ctx, row)
	if err != nil {
		s.oidcFail(w, r, &st, oidcErrFailed, "初始化上游 OIDC 失败", err)
		return
	}
	ext, authTime, err := s.oidcExchange(ctx, oc, q.Get("code"), &st)
	if err != nil {
		s.oidcFail(w, r, &st, oidcErrFailed, "令牌交换或 ID Token 校验失败", err)
		return
	}
	if st.Mode == "reauth" {
		s.oidcFinishReauth(w, r, row, &st, ext, authTime)
		return
	}
	u, err := s.resolveExternal(ctx, row, oc.cfg.LinkRules, ext)
	if errors.Is(err, errNotAllowed) {
		s.oidcFail(w, r, &st, oidcErrNotAllowed, "外部身份不能映射为可登录的用户", nil)
		return
	}
	if err != nil {
		s.oidcFail(w, r, &st, oidcErrFailed, "映射用户失败", err)
		return
	}
	at := s.now()
	if authTime != nil {
		at = *authTime
	}
	var id string
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = s.createSession(ctx, tx, r, u.id, u.username, []string{MethodOIDC}, at)
		return err
	})
	if err != nil {
		s.oidcFail(w, r, &st, oidcErrFailed, "创建会话失败", err)
		return
	}
	s.setSessionCookie(w, r, id)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, SafeReturnTo(st.ReturnTo), http.StatusFound)
}

func (s *Service) oidcFinishReauth(w http.ResponseWriter, r *http.Request, row *idpRow, st *oidcState, ext externalUser, authTime *time.Time) {
	ctx := r.Context()
	sess, err := s.lookupSession(r)
	if err != nil || sess.userID.String() != st.User {
		s.oidcFail(w, r, st, oidcErrFailed, "会话已失效或与发起重新认证的用户不同", err)
		return
	}
	subs, err := s.identitySubjects(ctx, row.id, sess.userID)
	if err != nil || !containsStr(subs, ext.Subject) {
		s.oidcFail(w, r, st, oidcErrMismatch, "ID Token 的 sub 与会话用户的身份不一致", err)
		return
	}
	if authTime == nil {
		// IdP 没有按 max_age 返回 auth_time，无法确认刚刚重新登录过；不放宽，单独给出原因（ADR-550）
		s.oidcFail(w, r, st, oidcErrNoAuthTime, "ID Token 缺少 auth_time", nil)
		return
	}
	if authTime.Unix() < st.Started {
		s.oidcFail(w, r, st, oidcErrStale, "auth_time 早于发起重新认证的时间", nil)
		return
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("reauth_session"), sess.idHash, authTime.UTC(), []string{MethodOIDC})
		return err
	})
	s.forgetSession(sess.idHash) // 认证时间已变：丢弃会话缓存（ADR-251）
	if err != nil {
		s.oidcFail(w, r, st, oidcErrFailed, "更新会话失败", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, SafeReturnTo(st.ReturnTo), http.StatusFound)
}

// oidcExchange 兑换授权码并校验 ID Token，返回外部身份与 auth_time（缺失时为 nil）。
func (s *Service) oidcExchange(ctx context.Context, oc *oidcClient, code string, st *oidcState) (externalUser, *time.Time, error) {
	if code == "" {
		return externalUser{}, nil, errors.New("缺少授权码")
	}
	hctx := context.WithValue(ctx, oauth2.HTTPClient, oc.http)
	tok, err := oc.oauth.Exchange(hctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return externalUser{}, nil, fmt.Errorf("兑换授权码: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return externalUser{}, nil, errors.New("令牌响应缺少 id_token")
	}
	idt, err := oc.verifier.Verify(ctx, raw)
	if err != nil {
		return externalUser{}, nil, fmt.Errorf("校验 ID Token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(st.Nonce)) != 1 {
		return externalUser{}, nil, errors.New("nonce 不匹配")
	}
	if idt.Subject == "" {
		return externalUser{}, nil, errors.New("ID Token 缺少 sub")
	}
	claims := map[string]any{}
	if err := idt.Claims(&claims); err != nil {
		return externalUser{}, nil, err
	}
	if oc.cfg.UseUserInfo && oc.provider.UserInfoEndpoint() != "" {
		ui, err := oc.provider.UserInfo(oidc.ClientContext(ctx, oc.http), oauth2.StaticTokenSource(tok))
		if err != nil {
			return externalUser{}, nil, fmt.Errorf("读取 UserInfo: %w", err)
		}
		if ui.Subject != idt.Subject {
			return externalUser{}, nil, errors.New("UserInfo 的 sub 与 ID Token 不一致")
		}
		extra := map[string]any{}
		if err := ui.Claims(&extra); err != nil {
			return externalUser{}, nil, err
		}
		for k, v := range extra {
			if _, ok := claims[k]; !ok {
				claims[k] = v
			}
		}
	}
	m := oc.cfg.Claims
	pick := func(name, def string) string {
		if name == "" {
			name = def
		}
		return name
	}
	subject := idt.Subject
	if sc := oc.cfg.SubjectClaim(); sc != platform.DefaultOIDCSubject {
		if subject = claimString(claims, sc); subject == "" {
			return externalUser{}, nil, fmt.Errorf("ID Token / UserInfo 缺少外部身份声明 %s", sc)
		}
	}
	ext := externalUser{
		Subject:       subject,
		Username:      claimString(claims, pick(m.Username, "preferred_username")),
		Email:         claimString(claims, pick(m.Email, "email")),
		EmailVerified: claimBool(claims, pick(m.EmailVerified, "email_verified")),
		Name:          claimString(claims, pick(m.Name, "name")),
	}
	var authTime *time.Time
	if v, ok := claims["auth_time"].(float64); ok && v > 0 {
		t := time.Unix(int64(v), 0).UTC()
		authTime = &t
	}
	return ext, authTime, nil
}

func claimString(c map[string]any, name string) string {
	s, _ := c[name].(string)
	return strings.TrimSpace(s)
}

// claimBool 接受布尔值或字符串 "true"（部分 IdP 以字符串返回 email_verified）。
func claimBool(c map[string]any, name string) bool {
	switch v := c[name].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	}
	return false
}
