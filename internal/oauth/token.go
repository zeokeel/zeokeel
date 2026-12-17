package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// grant 是 platform.oauth_grant 的一行（授权码或刷新令牌）。
type grant struct {
	Kind        string
	UserID      uuid.UUID
	ClientID    string
	Resource    string
	Scopes      []string
	Challenge   string
	RedirectURI string
	AuthTime    *time.Time
	FamilyID    uuid.UUID
	ExpiresAt   time.Time
	UsedAt      *time.Time
	RevokedAt   *time.Time
}

func lockGrant(ctx context.Context, tx pgx.Tx, id string) (*grant, error) {
	var g grant
	err := tx.QueryRow(ctx, q("lock_grant"), id).Scan(&g.Kind, &g.UserID, &g.ClientID, &g.Resource, &g.Scopes, &g.Challenge,
		&g.RedirectURI, &g.AuthTime, &g.FamilyID, &g.ExpiresAt, &g.UsedAt, &g.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取授权: %w", err)
	}
	return &g, nil
}

func invalidClient(desc string) error {
	return op.NewStatusError(oidc.ErrInvalidClient().WithDescription("%s", desc), http.StatusUnauthorized)
}

// VerifyClient 认证令牌端点与吊销端点的客户端：带 client_assertion 时按 private_key_jwt（RFC 7523）认证；
// 登记了 private_key_jwt 的客户端必须使用断言；机密客户端用 client_secret_basic/post；公共客户端不得带密钥。
func (s *Server) VerifyClient(ctx context.Context, r *op.Request[op.ClientCredentials]) (op.Client, error) {
	cc := r.Data
	if cc.ClientAssertion != "" {
		return s.verifyAssertionClient(ctx, cc)
	}
	c, err := s.loadClient(ctx, cc.ClientID, false)
	if errors.Is(err, errNoClient) {
		return nil, invalidClient("客户端认证失败")
	}
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	if c.status != "active" {
		return nil, invalidClient("客户端已吊销")
	}
	switch method, _, _ := c.authConfig(); method {
	case AuthPrivateKeyJWT:
		return nil, invalidClient("该客户端必须使用 private_key_jwt 认证")
	case AuthClientSecretBasic:
		if cc.ClientSecret == "" || !c.checkSecret(cc.ClientSecret) {
			return nil, invalidClient("客户端认证失败")
		}
	default:
		if cc.ClientSecret != "" {
			return nil, invalidClient("公共客户端不得使用密钥")
		}
	}
	return c, nil
}

// tokenOutcome 是事务内的结果；错误在提交后返回（重用检测的族吊销必须提交）。
type tokenOutcome struct {
	resp *oidc.AccessTokenResponse
	err  error
}

// CodeExchange 兑换授权码（第 9.3.2、9.3.5 节）：授权码只能使用一次，重放时吊销整个令牌族；
// redirect_uri 逐字节相同；PKCE S256；resource 与授权时绑定的资源一致。
func (s *Server) CodeExchange(ctx context.Context, r *op.ClientRequest[oidc.AccessTokenRequest]) (*op.Response, error) {
	var out tokenOutcome
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.now()
		g, err := lockGrant(ctx, tx, hashToken(r.Data.Code))
		if err != nil {
			return err
		}
		if g == nil || g.Kind != "code" || g.ClientID != r.Client.GetID() {
			out.err = oidc.ErrInvalidGrant().WithDescription("授权码无效")
			return nil
		}
		if g.UsedAt != nil {
			// 授权码重放：吊销该授权码签发的全部令牌（OAuth 2.1 第 4.1.3 节）。
			if _, err := tx.Exec(ctx, q("revoke_family"), g.FamilyID, now); err != nil {
				return err
			}
			out.err = oidc.ErrInvalidGrant().WithDescription("授权码已使用")
			return nil
		}
		if g.RevokedAt != nil || !g.ExpiresAt.After(now) {
			out.err = oidc.ErrInvalidGrant().WithDescription("授权码已过期或已吊销")
			return nil
		}
		if g.RedirectURI != r.Data.RedirectURI {
			out.err = oidc.ErrInvalidGrant().WithDescription("redirect_uri 与授权请求不一致")
			return nil
		}
		if !verifyPKCE(g.Challenge, r.Data.CodeVerifier) {
			out.err = oidc.ErrInvalidGrant().WithDescription("code_verifier 校验失败")
			return nil
		}
		if oerr := s.matchResource(r.Form["resource"], g.Resource); oerr != nil {
			out.err = oerr
			return nil
		}
		if _, err := tx.Exec(ctx, q("use_grant"), hashToken(r.Data.Code), now); err != nil {
			return err
		}
		if oerr := s.checkUserActive(ctx, tx, g.UserID); oerr != nil {
			out.err = oerr
			return nil
		}
		out.resp, err = s.issueTokens(ctx, tx, g, g.Scopes, now, now.Add(RefreshTokenTTL))
		return err
	})
	return s.finish(ctx, out, err)
}

// RefreshToken 刷新并轮换（第 9.3.2 节）：旧令牌被重用时吊销整个令牌族。
// 绝对有效期 30 天（随族继承），闲置 7 天失效（当前令牌签发时刻 = 族内最近一次使用时刻）。
func (s *Server) RefreshToken(ctx context.Context, r *op.ClientRequest[oidc.RefreshTokenRequest]) (*op.Response, error) {
	var out tokenOutcome
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.now()
		id := hashToken(r.Data.RefreshToken)
		g, err := lockGrant(ctx, tx, id)
		if err != nil {
			return err
		}
		if g == nil || g.Kind != "refresh" || g.ClientID != r.Client.GetID() {
			out.err = oidc.ErrInvalidGrant().WithDescription("刷新令牌无效")
			return nil
		}
		if g.RevokedAt != nil {
			out.err = oidc.ErrInvalidGrant().WithDescription("刷新令牌已吊销")
			return nil
		}
		if g.UsedAt != nil {
			if _, err := tx.Exec(ctx, q("revoke_family"), g.FamilyID, now); err != nil {
				return err
			}
			s.o.Logger.WarnContext(ctx, "检测到刷新令牌重用，已吊销令牌族", "family", g.FamilyID, "client", g.ClientID)
			out.err = oidc.ErrInvalidGrant().WithDescription("刷新令牌已使用")
			return nil
		}
		var lastUse *time.Time
		if err := tx.QueryRow(ctx, q("family_last_use"), g.FamilyID).Scan(&lastUse); err != nil {
			return err
		}
		if !g.ExpiresAt.After(now) || (lastUse != nil && now.Sub(*lastUse) > RefreshIdleTimeout) {
			out.err = oidc.ErrInvalidGrant().WithDescription("刷新令牌已过期")
			return nil
		}
		if oerr := s.matchResource(r.Form["resource"], g.Resource); oerr != nil {
			out.err = oerr
			return nil
		}
		scopes := g.Scopes
		if len(r.Data.Scopes) > 0 {
			if !subset(r.Data.Scopes, g.Scopes) {
				out.err = oidc.ErrInvalidScope().WithDescription("刷新时不能扩大 scope")
				return nil
			}
			scopes = r.Data.Scopes
		}
		if _, err := tx.Exec(ctx, q("use_grant"), id, now); err != nil {
			return err
		}
		if oerr := s.checkUserActive(ctx, tx, g.UserID); oerr != nil {
			out.err = oerr
			return nil
		}
		// 刷新令牌保持原 scope（便于之后再次缩小或恢复）；access token 使用本次请求的 scope。
		out.resp, err = s.issueTokensScoped(ctx, tx, g, scopes, g.Scopes, now, g.ExpiresAt)
		return err
	})
	return s.finish(ctx, out, err)
}

// ClientCredentialsExchange 为 kind = service 的客户端签发令牌（第 9.3.2、9.5 节），sub 为其服务用户；不签发刷新令牌。
func (s *Server) ClientCredentialsExchange(ctx context.Context, r *op.ClientRequest[oidc.ClientCredentialsRequest]) (*op.Response, error) {
	c, ok := r.Client.(*client)
	if !ok || c.kind != KindService || c.serviceUser == nil {
		return nil, oidc.ErrUnauthorizedClient().WithDescription("只有服务账号客户端可以使用 client_credentials")
	}
	ep, oerr := s.checkResource(ctx, r.Form["resource"])
	if oerr != nil {
		return nil, oerr
	}
	scopes := []string(r.Data.Scope)
	if slices.Contains(scopes, "offline_access") {
		return nil, oidc.ErrInvalidScope().WithDescription("client_credentials 不签发刷新令牌")
	}
	if err := ep.CheckScopes(scopes); err != nil {
		return nil, oidc.ErrInvalidScope().WithDescription("%s", err.Error())
	}
	var out tokenOutcome
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if oerr := s.checkUserActive(ctx, tx, *c.serviceUser); oerr != nil {
			out.err = oerr
			return nil
		}
		now := s.now()
		g := &grant{UserID: *c.serviceUser, ClientID: c.id, Resource: ep.URL, AuthTime: &now}
		var err error
		out.resp, err = s.issueTokensScoped(ctx, tx, g, scopes, nil, now, time.Time{})
		return err
	})
	return s.finish(ctx, out, err)
}

// Revocation 吊销刷新令牌（RFC 7009）：吊销其所在的令牌族。access token 不单独吊销（第 9.3.5 节），
// 未知令牌同样返回 200。
func (s *Server) Revocation(ctx context.Context, r *op.ClientRequest[oidc.RevocationRequest]) (*op.Response, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		g, err := lockGrant(ctx, tx, hashToken(r.Data.Token))
		if err != nil || g == nil || g.Kind != "refresh" || g.ClientID != r.Client.GetID() {
			return err
		}
		_, err = tx.Exec(ctx, q("revoke_family"), g.FamilyID, s.now())
		return err
	})
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	return op.NewResponse(struct{}{}), nil
}

func (s *Server) finish(ctx context.Context, out tokenOutcome, err error) (*op.Response, error) {
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	if out.err != nil {
		return nil, out.err
	}
	resp := op.NewResponse(out.resp)
	resp.Header.Set("Cache-Control", "no-store")
	return resp, nil
}

// matchResource：令牌请求中的 resource 可省略（使用授权时绑定的资源）；提供时归一化后必须相同。
func (s *Server) matchResource(values []string, bound string) *oidc.Error {
	if len(values) == 0 {
		return nil
	}
	if len(values) > 1 {
		return oidc.ErrInvalidTarget().WithDescription("只能提供一个 resource 参数")
	}
	n, err := NormalizeResource(values[0])
	if err != nil || n != bound {
		return oidc.ErrInvalidTarget().WithDescription("resource 与授权时的资源不一致")
	}
	return nil
}

func (s *Server) checkUserActive(ctx context.Context, tx pgx.Tx, id uuid.UUID) *oidc.Error {
	var status string
	var service bool
	err := tx.QueryRow(ctx, q("user_status"), id).Scan(&status, &service)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s.serverError(ctx, err)
	}
	if status != "active" {
		return oidc.ErrInvalidGrant().WithDescription("用户不可用")
	}
	return nil
}

func (s *Server) issueTokens(ctx context.Context, tx pgx.Tx, g *grant, scopes []string, now, refreshExpiry time.Time) (*oidc.AccessTokenResponse, error) {
	return s.issueTokensScoped(ctx, tx, g, scopes, scopes, now, refreshExpiry)
}

// issueTokensScoped 签发 access token（scope = accessScopes）；refreshScopes 含 offline_access 时签发同族的刷新令牌。
func (s *Server) issueTokensScoped(ctx context.Context, tx pgx.Tx, g *grant, accessScopes, refreshScopes []string, now, refreshExpiry time.Time) (*oidc.AccessTokenResponse, error) {
	authTime := now
	if g.AuthTime != nil {
		authTime = *g.AuthTime
	}
	at, err := s.signAccessToken(ctx, g.UserID.String(), g.ClientID, g.Resource, accessScopes, authTime, now)
	if err != nil {
		return nil, err
	}
	resp := &oidc.AccessTokenResponse{AccessToken: at, TokenType: oidc.BearerToken, ExpiresIn: uint64(AccessTokenTTL / time.Second), Scope: accessScopes}
	if slices.Contains(refreshScopes, "offline_access") {
		rt, hash, err := newOpaqueToken()
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, q("insert_grant"), hash, "refresh", g.UserID, g.ClientID, g.Resource, refreshScopes,
			"", "", "", authTime, g.FamilyID, refreshExpiry); err != nil {
			return nil, fmt.Errorf("写入刷新令牌: %w", err)
		}
		resp.RefreshToken = rt
	}
	return resp, nil
}

func (s *Server) signAccessToken(ctx context.Context, sub, clientID, aud string, scopes []string, authTime, now time.Time) (string, error) {
	k, err := s.currentKey(ctx)
	if err != nil {
		return "", err
	}
	return signJWT(k, accessClaims{
		Issuer: s.issuer, Subject: sub, Audience: aud, IssuedAt: now.Unix(), Expiry: now.Add(AccessTokenTTL).Unix(),
		JTI: uuid.Must(uuid.NewV7()).String(), ClientID: clientID, Scope: strings.Join(scopes, " "), AuthTime: authTime.Unix(),
	})
}
