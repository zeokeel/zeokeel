package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// authRequest 是 platform.oauth_auth_request 的一行。
type authRequest struct {
	ID          uuid.UUID
	ClientID    string
	RedirectURI string
	Scopes      []string
	Resource    string
	State       string
	Challenge   string
	Nonce       string
	UserID      *uuid.UUID
}

type principalKey struct{}

// handleAuthorize 是 /oauth/authorize 的外层：识别浏览器会话；带 auth_request_id 时恢复登录前的授权请求，
// 否则交给 op 解析与校验。
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	p, _ := s.o.Sessions.VerifySession(r)
	ctx := op.ContextWithIssuer(r.Context(), s.issuer)
	if p != nil {
		ctx = context.WithValue(ctx, principalKey{}, p)
	}
	r = r.WithContext(ctx)
	if id := r.URL.Query().Get("auth_request_id"); id != "" {
		s.resumeAuthorize(w, r, id, p)
		return
	}
	s.opH.ServeHTTP(w, r)
}

func principalFrom(ctx context.Context) *contract.Principal {
	p, _ := ctx.Value(principalKey{}).(*contract.Principal)
	return p
}

// VerifyAuthRequest 读取客户端（CIMD 按需拉取）并精确匹配 redirect_uri。此处的错误直接显示，不重定向。
func (s *Server) VerifyAuthRequest(ctx context.Context, r *op.Request[oidc.AuthRequest]) (*op.ClientRequest[oidc.AuthRequest], error) {
	if r.Data.ClientID == "" {
		return nil, oidc.ErrInvalidRequest().WithDescription("缺少 client_id")
	}
	c, err := s.loadClient(ctx, r.Data.ClientID, true)
	switch {
	case errors.Is(err, errNoClient):
		return nil, oidc.ErrInvalidClient().WithDescription("客户端不存在")
	case errors.Is(err, errCIMD):
		return nil, oidc.ErrInvalidClient().WithDescription("%s", err.Error())
	case err != nil:
		return nil, s.serverError(ctx, err)
	}
	if !c.canAuthorize() {
		return nil, oidc.ErrUnauthorizedClient().WithDescription("该客户端不能使用授权码流程")
	}
	if !containsExact(c.redirectURIs, r.Data.RedirectURI) {
		return nil, oidc.ErrInvalidRequestRedirectURI().WithDescription("redirect_uri 未登记（必须完全一致）")
	}
	return &op.ClientRequest[oidc.AuthRequest]{Request: r, Client: c}, nil
}

// Authorize 在 redirect_uri 已校验后执行其余检查（错误回调给客户端并带 iss），写入授权请求，
// 然后跳转登录页、确认页，或在已同意时直接签发授权码。
func (s *Server) Authorize(ctx context.Context, r *op.ClientRequest[oidc.AuthRequest]) (*op.Redirect, error) {
	d := r.Data
	if d.RequestParam != "" {
		return nil, oidc.ErrRequestNotSupported()
	}
	if d.ResponseType != oidc.ResponseTypeCode {
		return nil, &oidc.Error{ErrorType: "unsupported_response_type", Description: "只支持 response_type=code"}
	}
	// PKCE 对所有客户端必须，只接受 S256（第 9.3.2 节）。
	if d.CodeChallenge == "" {
		return nil, oidc.ErrInvalidRequest().WithDescription("缺少 code_challenge（PKCE 必须）")
	}
	if d.CodeChallengeMethod != oidc.CodeChallengeMethodS256 {
		return nil, oidc.ErrInvalidRequest().WithDescription("code_challenge_method 必须为 S256")
	}
	if !validCodeChallenge(d.CodeChallenge) {
		return nil, oidc.ErrInvalidRequest().WithDescription("code_challenge 格式错误")
	}
	ep, oerr := s.checkResource(ctx, r.Form["resource"])
	if oerr != nil {
		return nil, oerr
	}
	scopes := []string(d.Scopes)
	if err := ep.CheckScopes(scopes); err != nil {
		return nil, oidc.ErrInvalidScope().WithDescription("%s", err.Error())
	}
	now := s.now()
	req := authRequest{
		ID: uuid.Must(uuid.NewV7()), ClientID: r.Client.GetID(), RedirectURI: d.RedirectURI, Scopes: scopes,
		Resource: ep.URL, State: d.State, Challenge: d.CodeChallenge, Nonce: d.Nonce,
	}
	p := principalFrom(ctx)
	if p != nil {
		uid := p.UserID
		req.UserID = &uid
	}
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("insert_auth_request"), req.ID, req.ClientID, req.RedirectURI, req.Scopes, req.Resource,
			req.State, req.Challenge, req.Nonce, req.UserID, now.Add(AuthRequestTTL), now)
		return err
	})
	if err != nil {
		return nil, s.serverError(ctx, fmt.Errorf("写入授权请求: %w", err))
	}
	if p == nil {
		return op.NewRedirect(s.loginURL(req.ID)), nil
	}
	target, err := s.continueAuthorize(ctx, req.ID, p)
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	return op.NewRedirect(target), nil
}

// checkResource 校验 RFC 8707 resource：必须恰好一个，且是本平台已存在的端点。
func (s *Server) checkResource(ctx context.Context, values []string) (Endpoint, *oidc.Error) {
	if len(values) != 1 {
		return Endpoint{}, oidc.ErrInvalidTarget().WithDescription("必须提供且只能提供一个 resource 参数")
	}
	ep, ok := s.res.Parse(values[0])
	if !ok {
		return Endpoint{}, oidc.ErrInvalidTarget().WithDescription("resource 不是本平台的 MCP 端点")
	}
	if ep.App != "" {
		exists, err := s.appActive(ctx, ep.App, ep.Env)
		if err != nil {
			return Endpoint{}, s.serverError(ctx, err)
		}
		if !exists {
			return Endpoint{}, oidc.ErrInvalidTarget().WithDescription("应用 %s 不存在或不可用", ep.App)
		}
	}
	return ep, nil
}

func (s *Server) loginURL(id uuid.UUID) string {
	ret := "/oauth/authorize?" + url.Values{"auth_request_id": {id.String()}}.Encode()
	return s.o.LoginPath + "?" + url.Values{"return_to": {ret}}.Encode()
}

// resumeAuthorize 处理登录后的 /oauth/authorize?auth_request_id=…：绑定当前用户后继续。
func (s *Server) resumeAuthorize(w http.ResponseWriter, r *http.Request, rawID string, p *contract.Principal) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		op.WriteError(w, r, oidc.ErrInvalidRequest().WithDescription("授权请求不存在或已过期"), nil)
		return
	}
	if p == nil {
		http.Redirect(w, r, s.loginURL(id), http.StatusFound)
		return
	}
	ctx := r.Context()
	found := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		req, err := getAuthRequest(ctx, tx, id, s.now())
		if err != nil || req == nil {
			return err
		}
		if req.UserID == nil {
			if _, err := tx.Exec(ctx, q("bind_auth_request_user"), id, p.UserID); err != nil {
				return err
			}
		} else if *req.UserID != p.UserID {
			return nil
		}
		found = true
		return nil
	})
	if err != nil {
		op.WriteError(w, r, s.serverError(ctx, err), nil)
		return
	}
	if !found {
		op.WriteError(w, r, oidc.ErrInvalidRequest().WithDescription("授权请求不存在或已过期"), nil)
		return
	}
	target, err := s.continueAuthorize(ctx, id, p)
	if err != nil {
		op.WriteError(w, r, s.serverError(ctx, err), nil)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func getAuthRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (*authRequest, error) {
	var a authRequest
	err := tx.QueryRow(ctx, q("get_auth_request"), id, now).Scan(&a.ID, &a.ClientID, &a.RedirectURI, &a.Scopes, &a.Resource,
		&a.State, &a.Challenge, &a.Nonce, &a.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取授权请求: %w", err)
	}
	return &a, nil
}

// continueAuthorize：同一客户端、同一资源已同意且 scope 不扩大时直接签发授权码，否则跳转确认页（第 9.3.6 节）。
func (s *Server) continueAuthorize(ctx context.Context, id uuid.UUID, p *contract.Principal) (string, error) {
	var target string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		req, err := getAuthRequest(ctx, tx, id, s.now())
		if err != nil {
			return err
		}
		if req == nil {
			return errors.New("授权请求已过期")
		}
		var granted []string
		err = tx.QueryRow(ctx, q("get_consent_scopes"), p.UserID, req.ClientID, req.Resource).Scan(&granted)
		if errors.Is(err, pgx.ErrNoRows) {
			target = s.o.ConsentPath + id.String()
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取授权记录: %w", err)
		}
		if !subset(req.Scopes, granted) {
			target = s.o.ConsentPath + id.String()
			return nil
		}
		target, err = s.issueCode(ctx, tx, req, p)
		return err
	})
	return target, err
}

// issueCode 签发授权码：把 redirect_uri、nonce、auth_time、PKCE challenge 写入 oauth_grant，并删除授权请求行。
func (s *Server) issueCode(ctx context.Context, tx pgx.Tx, req *authRequest, p *contract.Principal) (string, error) {
	code, hash, err := newOpaqueToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	authTime := p.AuthTime
	if authTime.IsZero() {
		authTime = now
	}
	if _, err := tx.Exec(ctx, q("insert_grant"), hash, "code", p.UserID, req.ClientID, req.Resource, req.Scopes,
		req.Challenge, req.RedirectURI, req.Nonce, authTime, uuid.Must(uuid.NewV7()), now.Add(AuthCodeTTL)); err != nil {
		return "", fmt.Errorf("写入授权码: %w", err)
	}
	if _, err := tx.Exec(ctx, q("delete_auth_request"), req.ID); err != nil {
		return "", fmt.Errorf("删除授权请求: %w", err)
	}
	return op.AuthResponseURLWithIssuer(req.RedirectURI, oidc.ResponseTypeCode, "", &op.CodeResponseType{Code: code, State: req.State}, s.encoder, s.issuer)
}

func (s *Server) errorRedirect(req *authRequest, e *oidc.Error) (string, error) {
	e.State = req.State
	return op.AuthResponseURLWithIssuer(req.RedirectURI, oidc.ResponseTypeCode, "", e, s.encoder, s.issuer)
}

// ConsentView 是授权确认页显示的数据（platform.consent.get，第 9.3.6 节）。
type ConsentView struct {
	ID           string `json:"id"`
	ClientID     string `json:"clientId"`
	ClientKind   string `json:"clientKind"`
	ClientName   string `json:"clientName"`
	ClientDomain string `json:"clientDomain,omitempty"` // CIMD：client_id 的域名
	RedirectHost string `json:"redirectHost"`
	// LocalhostWarning：全部 redirect_uris 都是本机回调，"该客户端运行在本机，无法验证其发布者"。
	LocalhostWarning bool      `json:"localhostWarning"`
	Resource         string    `json:"resource"`
	App              string    `json:"app,omitempty"`
	Scopes           []string  `json:"scopes"`
	ExpiresAt        time.Time `json:"expiresAt,omitzero"`
}

// ConsentRequest 读取授权请求：未过期且属于当前会话用户，否则 not_found。
func (s *Server) ConsentRequest(ctx context.Context, p *contract.Principal, id string) (*ConsentView, error) {
	rid, err := uuid.Parse(id)
	if err != nil || p == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	var v *ConsentView
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		req, err := getAuthRequest(ctx, tx, rid, s.now())
		if err != nil || req == nil || req.UserID == nil || *req.UserID != p.UserID {
			return err
		}
		c, err := getClient(ctx, tx, req.ClientID)
		if err != nil {
			return err
		}
		v = &ConsentView{ID: id, ClientID: c.id, ClientKind: c.kind, ClientName: c.name, Resource: req.Resource, Scopes: req.Scopes,
			LocalhostWarning: allLocalhost(c.redirectURIs)}
		if ru, err := url.Parse(req.RedirectURI); err == nil {
			v.RedirectHost = ru.Hostname()
		}
		if c.kind == KindCIMD {
			if cu, err := url.Parse(c.id); err == nil {
				v.ClientDomain = cu.Hostname()
			}
		}
		if ep, ok := s.res.Parse(req.Resource); ok {
			v.App = ep.App
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取授权请求: %w", err)
	}
	if v == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	return v, nil
}

// DecideConsent 记录用户的同意或拒绝（platform.consent.decide），返回浏览器应跳转的客户端回调地址。
// 同意时写入 oauth_consent 并签发授权码；拒绝时回调 access_denied。两者都删除授权请求。
func (s *Server) DecideConsent(ctx context.Context, p *contract.Principal, id string, approve bool) (string, error) {
	rid, err := uuid.Parse(id)
	if err != nil || p == nil {
		return "", contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	var target string
	found := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		req, err := getAuthRequest(ctx, tx, rid, s.now())
		if err != nil || req == nil || req.UserID == nil || *req.UserID != p.UserID {
			return err
		}
		found = true
		if !approve {
			if _, err := tx.Exec(ctx, q("delete_auth_request"), req.ID); err != nil {
				return err
			}
			target, err = s.errorRedirect(req, oidc.ErrAccessDenied().WithDescription("用户拒绝授权"))
			return err
		}
		if _, err := tx.Exec(ctx, q("upsert_consent"), p.UserID, req.ClientID, req.Resource, req.Scopes, s.now()); err != nil {
			return fmt.Errorf("写入授权记录: %w", err)
		}
		target, err = s.issueCode(ctx, tx, req, p)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("处理授权确认: %w", err)
	}
	if !found {
		return "", contract.Errorf(contract.CodeNotFound, "授权请求不存在或已过期")
	}
	return target, nil
}

// appActive 判断应用存在且为 active；测试环境另要求测试环境存在且可调用（第 6.20 节）。
func (s *Server) appActive(ctx context.Context, key string, env contract.Env) (bool, error) {
	name := "app_active"
	if env.IsTest() {
		name = "app_test_env_active"
	}
	var exists bool
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, q(name), key).Scan(&exists)
	})
	return exists, err
}
