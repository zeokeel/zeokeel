package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 客户端类型（第 9.3.3 节）。
const (
	KindFirstParty = "first_party"
	KindCIMD       = "cimd"
	KindRegistered = "registered"
	KindService    = "service"
)

// client 是 platform.oauth_client 的一行，实现 op.Client。
type client struct {
	id           string
	kind         string
	name         string
	redirectURIs []string
	secretHash   string
	serviceUser  *uuid.UUID
	metadata     json.RawMessage
	status       string
}

var _ op.Client = (*client)(nil)

func (c *client) GetID() string                    { return c.id }
func (c *client) RedirectURIs() []string           { return c.redirectURIs }
func (c *client) PostLogoutRedirectURIs() []string { return nil }

// ApplicationType：精确匹配 redirect_uri 由本包在 VerifyAuthRequest 中完成；
// native 类型使 op 接受精确匹配的本机 http 回调。
func (c *client) ApplicationType() op.ApplicationType { return op.ApplicationTypeNative }

func (c *client) AuthMethod() oidc.AuthMethod {
	switch method, _, _ := c.authConfig(); method {
	case AuthPrivateKeyJWT:
		return oidc.AuthMethodPrivateKeyJWT
	case AuthClientSecretBasic:
		return oidc.AuthMethodBasic
	}
	return oidc.AuthMethodNone
}

func (c *client) ResponseTypes() []oidc.ResponseType {
	if c.canAuthorize() {
		return []oidc.ResponseType{oidc.ResponseTypeCode}
	}
	return nil
}

func (c *client) GrantTypes() []oidc.GrantType {
	switch {
	case c.kind == KindService:
		return []oidc.GrantType{oidc.GrantTypeClientCredentials}
	case c.canAuthorize():
		return []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken}
	}
	return nil
}

func (c *client) LoginURL(string) string                                   { return "" }
func (c *client) AccessTokenType() op.AccessTokenType                      { return op.AccessTokenTypeJWT }
func (c *client) IDTokenLifetime() time.Duration                           { return 0 }
func (c *client) DevMode() bool                                            { return false }
func (c *client) RestrictAdditionalIdTokenScopes() func([]string) []string { return nil }
func (c *client) RestrictAdditionalAccessTokenScopes() func([]string) []string {
	return nil
}

// IsScopeAllowed 一律返回 true：scope 由本包按资源校验（第 9.3.4 节），避免 op 静默丢弃未知 scope。
func (c *client) IsScopeAllowed(string) bool           { return true }
func (c *client) IDTokenUserinfoClaimsAssertion() bool { return false }
func (c *client) ClockSkew() time.Duration             { return 0 }

// canAuthorize：只有 cimd 与 registered 客户端使用授权码流程。
func (c *client) canAuthorize() bool {
	return c.status == "active" && (c.kind == KindCIMD || c.kind == KindRegistered)
}

// HashClientSecret 返回客户端密钥的 SHA-256（十六进制，存入 oauth_client.secret_hash，第 16.3 节）。
func HashClientSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (c *client) checkSecret(secret string) bool {
	return subtle.ConstantTimeCompare([]byte(HashClientSecret(secret)), []byte(c.secretHash)) == 1
}

var errNoClient = errors.New("客户端不存在")

func getClient(ctx context.Context, tx pgx.Tx, id string) (*client, error) {
	c := &client{}
	err := tx.QueryRow(ctx, q("get_client"), id).Scan(&c.id, &c.kind, &c.name, &c.redirectURIs, &c.secretHash, &c.serviceUser, &c.metadata, &c.status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoClient
	}
	if err != nil {
		return nil, fmt.Errorf("读取客户端: %w", err)
	}
	return c, nil
}

// cimdCache 是 CIMD 客户端在 oauth_client.metadata 中保存的缓存。
type cimdCache struct {
	Document  cimdDocument `json:"document"`
	FetchedAt time.Time    `json:"fetched_at"`
	ExpiresAt time.Time    `json:"expires_at"`
}

// loadClient 读取客户端；fetch 为 true 且 client_id 是 CIMD URL 时，按缓存规则拉取元数据（第 9.3.3 节）。
func (s *Server) loadClient(ctx context.Context, id string, fetch bool) (*client, error) {
	var c *client
	var allowed []string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = getClient(ctx, tx, id)
		if err != nil && !errors.Is(err, errNoClient) {
			return err
		}
		if fetch && isCIMDClientID(id) {
			allowed, err = s.cimdAllowedDomains(ctx, tx)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !fetch || !isCIMDClientID(id) || (c != nil && c.kind != KindCIMD) {
		if c == nil {
			return nil, errNoClient
		}
		return c, nil
	}
	if !domainAllowed(id, allowed) {
		return nil, fmt.Errorf("%w: client_id 的域名不在允许的 CIMD 域名白名单中", errCIMD)
	}
	if c != nil {
		var cache cimdCache
		if json.Unmarshal(c.metadata, &cache) == nil && cache.ExpiresAt.After(s.now()) {
			return c, nil
		}
	}
	doc, ttl, err := s.fetchCIMD(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.now()
	meta, err := json.Marshal(cimdCache{Document: doc, FetchedAt: now, ExpiresAt: now.Add(ttl)})
	if err != nil {
		return nil, err
	}
	name := doc.ClientName
	if name == "" {
		name = id
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, q("upsert_cimd_client"), id, name, doc.RedirectURIs, meta, now); err != nil {
			return fmt.Errorf("保存 CIMD 客户端: %w", err)
		}
		c, err = getClient(ctx, tx, id)
		return err
	})
	return c, err
}

func (s *Server) cimdAllowedDomains(ctx context.Context, tx pgx.Tx) ([]string, error) {
	raw, err := store.GetSetting(ctx, tx, SettingCIMDAllowedDomains)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("设置 %s 不是字符串数组: %w", SettingCIMDAllowedDomains, err)
	}
	return out, nil
}

// fetchCIMD 通过出站客户端拉取并校验元数据文档。
func (s *Server) fetchCIMD(ctx context.Context, id string) (cimdDocument, time.Duration, error) {
	if s.o.Outbound == nil {
		return cimdDocument{}, 0, fmt.Errorf("%w: 未配置出站客户端，不支持 CIMD", errCIMD)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return cimdDocument{}, 0, fmt.Errorf("%w: %v", errCIMD, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.o.Outbound.Do(ctx, req)
	if err != nil {
		return cimdDocument{}, 0, fmt.Errorf("%w: 拉取失败: %v", errCIMD, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cimdDocument{}, 0, fmt.Errorf("%w: 拉取返回 HTTP %d", errCIMD, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return cimdDocument{}, 0, fmt.Errorf("%w: 读取失败: %v", errCIMD, err)
	}
	var doc cimdDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return cimdDocument{}, 0, fmt.Errorf("%w: 不是合法 JSON: %v", errCIMD, err)
	}
	if err := doc.validate(id); err != nil {
		return cimdDocument{}, 0, err
	}
	return doc, cacheLifetime(resp.Header, s.now()), nil
}

func containsExact(list []string, v string) bool { return slices.Contains(list, v) }
