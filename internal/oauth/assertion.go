package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// private_key_jwt 客户端认证（RFC 7523 第 2.2 节，第 9.3.2 节）。
const (
	// MaxAssertionLifetime 是断言 exp 距当前时间的上限：jti 只需在此期间内防重放。
	MaxAssertionLifetime = 5 * time.Minute
	assertionLeeway      = 30 * time.Second
	jwksCacheTTL         = 5 * time.Minute
	jwksRefetchInterval  = 10 * time.Second
)

// AssertionAlgorithms 是客户端断言接受的签名算法（拒绝 none 与 HMAC）。
var AssertionAlgorithms = []jose.SignatureAlgorithm{jose.ES256, jose.ES384, jose.ES512, jose.RS256, jose.PS256, jose.EdDSA}

func algNames() []string {
	out := make([]string, len(AssertionAlgorithms))
	for i, a := range AssertionAlgorithms {
		out[i] = string(a)
	}
	return out
}

// authConfig 返回客户端的令牌端点认证方式与公钥来源。
func (c *client) authConfig() (method string, jwks json.RawMessage, jwksURI string) {
	if c.kind == KindCIMD {
		var cache cimdCache
		_ = json.Unmarshal(c.metadata, &cache)
		d := cache.Document
		if d.TokenEndpointAuthMethod == AuthPrivateKeyJWT {
			return AuthPrivateKeyJWT, d.JWKS, d.JWKSURI
		}
		return AuthNone, nil, ""
	}
	var m clientMetadata
	_ = json.Unmarshal(c.metadata, &m)
	if m.TokenEndpointAuthMethod == AuthPrivateKeyJWT {
		return AuthPrivateKeyJWT, m.JWKS, m.JWKSURI
	}
	if c.secretHash != "" {
		return AuthClientSecretBasic, nil, ""
	}
	return AuthNone, nil, ""
}

// jwksCache 缓存 jwks_uri 拉取的公钥集合。
type jwksCache struct {
	mu      sync.Mutex
	entries map[string]jwksEntry
}

type jwksEntry struct {
	set *jose.JSONWebKeySet
	at  time.Time
}

// clientKeys 返回客户端的公钥集合；refresh 为 true 时（断言的 kid 未知）在冷却期外重新拉取 jwks_uri。
func (s *Server) clientKeys(ctx context.Context, jwks json.RawMessage, uri string, refresh bool) (*jose.JSONWebKeySet, error) {
	if len(jwks) > 0 {
		return parsePublicJWKS(jwks)
	}
	if uri == "" {
		return nil, errors.New("客户端未登记公钥")
	}
	now := s.now()
	s.jwks.mu.Lock()
	e, ok := s.jwks.entries[uri]
	s.jwks.mu.Unlock()
	if ok && now.Sub(e.at) < jwksCacheTTL && !(refresh && now.Sub(e.at) >= jwksRefetchInterval) {
		return e.set, nil
	}
	set, err := s.fetchJWKS(ctx, uri)
	if err != nil {
		if ok && now.Sub(e.at) < jwksCacheTTL {
			return e.set, nil
		}
		return nil, err
	}
	s.jwks.mu.Lock()
	s.jwks.entries[uri] = jwksEntry{set: set, at: now}
	s.jwks.mu.Unlock()
	return set, nil
}

// fetchJWKS 通过出站客户端拉取 jwks_uri（第 16.6 节）。
func (s *Server) fetchJWKS(ctx context.Context, uri string) (*jose.JSONWebKeySet, error) {
	if s.o.Outbound == nil {
		return nil, errors.New("未配置出站客户端，不能拉取 jwks_uri")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.o.Outbound.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("拉取 jwks_uri: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取 jwks_uri 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 jwks_uri: %w", err)
	}
	return parsePublicJWKS(body)
}

// verifyAssertionClient 以 private_key_jwt 认证客户端：iss = sub = client_id；aud 含 AS 的 issuer；exp 必须存在且
// 不晚于当前时间 + 5 分钟；jti 必须存在且未使用过；签名由客户端登记的公钥验证（第 9.3.2 节）。
func (s *Server) verifyAssertionClient(ctx context.Context, cc *op.ClientCredentials) (op.Client, error) {
	tok, err := jwt.ParseSigned(cc.ClientAssertion, AssertionAlgorithms)
	if err != nil || len(tok.Headers) != 1 {
		return nil, invalidClient("客户端断言格式错误")
	}
	var unverified jwt.Claims
	if err := tok.UnsafeClaimsWithoutVerification(&unverified); err != nil || unverified.Subject == "" {
		return nil, invalidClient("客户端断言格式错误")
	}
	id := unverified.Subject
	if cc.ClientID != "" && cc.ClientID != id {
		return nil, invalidClient("client_id 与断言不一致")
	}
	c, err := s.loadClient(ctx, id, isCIMDClientID(id))
	if errors.Is(err, errNoClient) || errors.Is(err, errCIMD) {
		return nil, invalidClient("客户端认证失败")
	}
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	if c.status != "active" {
		return nil, invalidClient("客户端已吊销")
	}
	method, jwks, uri := c.authConfig()
	if method != AuthPrivateKeyJWT {
		return nil, invalidClient("该客户端未登记 private_key_jwt")
	}
	kid := tok.Headers[0].KeyID
	var claims jwt.Claims
	verified := false
	for attempt := 0; attempt < 2 && !verified; attempt++ {
		set, err := s.clientKeys(ctx, jwks, uri, attempt > 0)
		if err != nil {
			s.o.Logger.WarnContext(ctx, "读取客户端公钥失败", "client", id, "err", err)
			return nil, invalidClient("客户端认证失败")
		}
		for _, k := range candidateKeys(set, kid) {
			if tok.Claims(k.Key, &claims) == nil {
				verified = true
				break
			}
		}
		if len(jwks) > 0 {
			break
		}
	}
	if !verified {
		return nil, invalidClient("客户端断言签名无效")
	}
	now := s.now()
	if claims.Issuer != id || claims.Expiry == nil || claims.ID == "" {
		return nil, invalidClient("客户端断言缺少必需的声明")
	}
	if err := claims.ValidateWithLeeway(jwt.Expected{Issuer: id, Subject: id, AnyAudience: jwt.Audience{s.issuer}, Time: now}, assertionLeeway); err != nil {
		return nil, invalidClient("客户端断言无效")
	}
	if claims.Expiry.Time().Sub(now) > MaxAssertionLifetime {
		return nil, invalidClient("客户端断言有效期过长")
	}
	fresh := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q("insert_assertion_jti"), id, claims.ID, now)
		fresh = err == nil && tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	if !fresh {
		return nil, invalidClient("客户端断言已使用")
	}
	return c, nil
}

// candidateKeys 返回可用于验证的公钥：有 kid 时按 kid 匹配，否则全部。
func candidateKeys(set *jose.JSONWebKeySet, kid string) []jose.JSONWebKey {
	if kid == "" {
		return set.Keys
	}
	return set.Key(kid)
}
