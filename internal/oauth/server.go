package oauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 有效期（第 9.3.2、9.3.5 节）。
const (
	AccessTokenTTL     = 10 * time.Minute
	AuthCodeTTL        = 60 * time.Second
	AuthRequestTTL     = 10 * time.Minute
	RefreshTokenTTL    = 30 * 24 * time.Hour // 绝对有效期
	RefreshIdleTimeout = 7 * 24 * time.Hour
	StatusCacheTTL     = 60 * time.Second // 用户与客户端状态缓存（第 9.3.4 节）
	SigningKeyMaxAge   = 90 * 24 * time.Hour
	RetiringKeyTTL     = 24 * time.Hour
)

// SettingCIMDAllowedDomains 是 CIMD 域名白名单的设置键（第 9.3.3 节，默认空 = 允许全部）。
const SettingCIMDAllowedDomains = "oauth.cimd_allowed_domains"

// FirstPartyClientID 是内置的第一方客户端（BFF，第 9.3.3 节）。
const FirstPartyClientID = "web-console"

// Options 是授权服务器的依赖与配置（由 cmd/zeokeel 注入）。
type Options struct {
	DB        store.Beginner  // runtime 连接池（zeokeel_platform_rw）
	Keyring   *crypto.Keyring // 解密签名私钥
	PublicURL string          // server.public_url，即 issuer
	// Sessions 校验浏览器会话（auth 实现，第 3.3 节规则 4）；授权端点用它识别当前用户。
	Sessions contract.SessionVerifier
	// Outbound 用于拉取 CIMD 元数据（第 16.6 节）；为 nil 时不支持 CIMD 客户端。
	Outbound *outbound.Client
	// LoginPath 是前端登录页，默认 /login；登录后回到 return_to。
	LoginPath string
	// ConsentPath 是授权确认页前缀，默认 /consent/。
	ConsentPath string
	// TrustedProxies 是 server.trusted_proxies（按 X-Forwarded-For 识别客户端 IP）。
	TrustedProxies []netip.Prefix
	// RegisterRate / RegisterBurst 是 /oauth/register 按 IP 的限流（0 表示默认 20 次/分钟、突发 30）。
	RegisterRate  rate.Limit
	RegisterBurst int
	Now           func() time.Time
	Logger        *slog.Logger
}

// Server 是 OAuth 2.1 授权服务器（实现 zitadel/oidc 的 op.Server），同时实现 contract.TokenVerifier。
type Server struct {
	op.UnimplementedServer

	o       Options
	res     Resources
	issuer  string
	opH     http.Handler
	encoder httphelper.Encoder
	keys    keyCache
	status  statusCache
	// apiTokens 缓存长期令牌行与 last_used 节流（ADR-080）。
	apiTokens apiTokenCache
	jwks      jwksCache

	regLimiter *httpx.IPLimiter
}

var _ contract.TokenVerifier = (*Server)(nil)

// New 创建授权服务器。
func New(o Options) (*Server, error) {
	if o.DB == nil || o.Keyring == nil || o.PublicURL == "" {
		return nil, errors.New("oauth: DB、Keyring、PublicURL 必填")
	}
	if o.Sessions == nil {
		return nil, errors.New("oauth: 缺少 SessionVerifier")
	}
	if o.LoginPath == "" {
		o.LoginPath = "/login"
	}
	if o.ConsentPath == "" {
		o.ConsentPath = "/consent/"
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.RegisterRate <= 0 {
		o.RegisterRate = DefaultRegisterRate
	}
	if o.RegisterBurst <= 0 {
		o.RegisterBurst = DefaultRegisterBurst
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	res := Resources{PublicURL: o.PublicURL}
	if _, err := NormalizeResource(o.PublicURL); err != nil {
		return nil, fmt.Errorf("oauth: PublicURL 不合法: %w", err)
	}
	s := &Server{o: o, res: res, issuer: res.Issuer(), encoder: oidc.NewEncoder()}
	s.keys.ttl = time.Minute
	s.status.entries = map[string]statusEntry{}
	s.apiTokens.rows = map[uuid.UUID]apiTokenEntry{}
	s.apiTokens.touched = map[uuid.UUID]time.Time{}
	s.jwks.entries = map[string]jwksEntry{}
	s.regLimiter = httpx.NewIPLimiter(o.RegisterRate, o.RegisterBurst)
	s.opH = op.RegisterServer(s, op.Endpoints{
		Authorization: op.NewEndpoint("/oauth/authorize"),
		Token:         op.NewEndpoint("/oauth/token"),
		Revocation:    op.NewEndpoint("/oauth/revoke"),
		JwksURI:       op.NewEndpoint("/oauth/jwks"),
	}, op.WithHTTPMiddleware(s.issuerMiddleware))
	return s, nil
}

// AuthorizationResponseIssParameterSupported 开启 RFC 9207 iss 参数（第 9.3.1 节）。
func (s *Server) AuthorizationResponseIssParameterSupported() bool { return true }

func (s *Server) issuerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(op.ContextWithIssuer(r.Context(), s.issuer)))
	})
}

// Register 在 mux 上注册授权服务器的全部路由（第 9.3.1 节、第 10.12 节）。
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /oauth/authorize", s.handleAuthorize)
	mux.HandleFunc("POST /oauth/authorize", s.handleAuthorize)
	mux.Handle("/oauth/token", s.opH)
	mux.Handle("/oauth/revoke", s.opH)
	mux.Handle("/oauth/jwks", s.opH)
	mux.HandleFunc("POST /oauth/register", s.handleRegister)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.handleASMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.handleASMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.handlePRM)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/api", s.handlePRM) // 开放 API（ADR-080）
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp/platform", s.handlePRM)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp/apps/{app}", s.handlePRM)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp/apps/{app}/test", s.handlePRM) // v2：测试环境端点
}

// Handler 返回只包含授权服务器路由的 http.Handler。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return mux
}

func (s *Server) now() time.Time { return s.o.Now().UTC() }

// tx 以 zeokeel_platform_rw 执行事务。
func (s *Server) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW}, fn)
}

// serverError 把内部错误包装为 server_error（细节只写日志）。
func (s *Server) serverError(ctx context.Context, err error) *oidc.Error {
	s.o.Logger.ErrorContext(ctx, "oauth 内部错误", "err", err)
	return oidc.ErrServerError().WithParent(err)
}

// statusCache 缓存用户与客户端状态（≤ 60 秒，第 9.3.4 节）。
type statusCache struct {
	mu      sync.Mutex
	entries map[string]statusEntry // "u:<id>" / "c:<id>"
}

type statusEntry struct {
	ok bool
	at time.Time
}
