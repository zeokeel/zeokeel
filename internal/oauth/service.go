package oauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 令牌端点的客户端认证方式（RFC 7591 token_endpoint_auth_method，第 9.3.2 节）。
const (
	AuthNone              = "none"
	AuthClientSecretBasic = "client_secret_basic"
	AuthClientSecretPost  = "client_secret_post"
	AuthPrivateKeyJWT     = "private_key_jwt"
)

// clientMetadata 是 registered / service 客户端在 oauth_client.metadata 中保存的认证配置。
// CIMD 客户端的 metadata 是 cimdCache（文档本身）。
type clientMetadata struct {
	TokenEndpointAuthMethod string          `json:"token_endpoint_auth_method,omitempty"`
	JWKS                    json.RawMessage `json:"jwks,omitempty"`
	JWKSURI                 string          `json:"jwks_uri,omitempty"`
	// Dynamic 标记由动态客户端注册（DCR）创建的客户端。
	Dynamic bool `json:"dynamic,omitempty"`
}

// ServiceClientInput 是 platform.oauth.client.create（kind = service）的输入（第 9.3.3、9.5 节）。
type ServiceClientInput struct {
	Name      string
	CreatedBy *uuid.UUID
	// AuthMethod：client_secret_basic（默认，生成一次性显示的密钥）或 private_key_jwt（登记 JWKS 或 JWKSURI，二选一）。
	AuthMethod string
	JWKS       json.RawMessage
	JWKSURI    string
}

// ServiceClient 是创建结果。ClientSecret 只在创建时返回一次（只存 SHA-256，第 16.3 节）。
type ServiceClient struct {
	ClientID      string
	ServiceUserID uuid.UUID
	ClientSecret  string
	AuthMethod    string
}

// ErrInvalidClientInput 表示客户端登记参数不合法（调用方转换为 invalid_input）。
var ErrInvalidClientInput = errors.New("客户端参数不合法")

func invalidInput(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidClientInput, fmt.Sprintf(format, a...))
}

var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// randomID 返回 prefix + 20 个小写 base32 字符（100 位随机数）。
func randomID(prefix string) (string, error) {
	b := make([]byte, 13)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机 ID: %w", err)
	}
	return prefix + lowerBase32.EncodeToString(b)[:20], nil
}

// newClientSecret 生成 32 字节随机客户端密钥（Base64URL）。
func newClientSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成客户端密钥: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateServiceClient 创建服务账号客户端（kind = service）及其服务用户（is_service = true，用户名 = client_id，
// 无密码、不能登录界面，第 9.5 节）。在调用方事务中执行（zeokeel_platform_rw）。
func CreateServiceClient(ctx context.Context, db store.DBTX, in ServiceClientInput, now time.Time) (*ServiceClient, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 200 {
		return nil, invalidInput("名称不能为空且不超过 200 字")
	}
	method := in.AuthMethod
	if method == "" {
		method = AuthClientSecretBasic
	}
	meta := clientMetadata{TokenEndpointAuthMethod: method}
	switch method {
	case AuthClientSecretBasic:
		if len(in.JWKS) > 0 || in.JWKSURI != "" {
			return nil, invalidInput("client_secret_basic 客户端不能登记 JWKS")
		}
	case AuthPrivateKeyJWT:
		if err := validateKeySource(in.JWKS, in.JWKSURI); err != nil {
			return nil, err
		}
		meta.JWKS, meta.JWKSURI = in.JWKS, in.JWKSURI
	default:
		return nil, invalidInput("服务账号只支持 client_secret_basic 或 private_key_jwt")
	}
	id, err := randomID("svc-")
	if err != nil {
		return nil, err
	}
	out := &ServiceClient{ClientID: id, ServiceUserID: uuid.Must(uuid.NewV7()), AuthMethod: method}
	var secretHash *string
	if method == AuthClientSecretBasic {
		if out.ClientSecret, err = newClientSecret(); err != nil {
			return nil, err
		}
		h := HashClientSecret(out.ClientSecret)
		secretHash = &h
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, q("insert_service_user"), out.ServiceUserID, id, name, now); err != nil {
		return nil, fmt.Errorf("创建服务用户: %w", err)
	}
	if _, err := db.Exec(ctx, q("insert_client"), id, KindService, name, []string{}, secretHash, out.ServiceUserID, metaJSON, in.CreatedBy, now); err != nil {
		return nil, fmt.Errorf("创建服务账号客户端: %w", err)
	}
	return out, nil
}

// validateKeySource 校验 private_key_jwt 的公钥来源：jwks 与 jwks_uri 恰好一个。
func validateKeySource(jwks json.RawMessage, jwksURI string) error {
	switch {
	case len(jwks) > 0 && jwksURI != "":
		return invalidInput("jwks 与 jwks_uri 只能提供一个")
	case len(jwks) > 0:
		_, err := parsePublicJWKS(jwks)
		return err
	case jwksURI != "":
		u, err := url.Parse(jwksURI)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Fragment != "" {
			return invalidInput("jwks_uri 必须是 https 地址")
		}
		return nil
	}
	return invalidInput("private_key_jwt 需要登记 jwks 或 jwks_uri")
}

// parsePublicJWKS 解析客户端公钥集合：至少一个密钥；只允许 EC P-256/P-384/P-521、RSA（≥ 2048 位）、Ed25519 公钥；
// 拒绝私钥与对称密钥。
func parsePublicJWKS(raw json.RawMessage) (*jose.JSONWebKeySet, error) {
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, invalidInput("jwks 不是合法的 JWK Set: %v", err)
	}
	if len(set.Keys) == 0 {
		return nil, invalidInput("jwks 中没有密钥")
	}
	for _, k := range set.Keys {
		if !k.IsPublic() {
			return nil, invalidInput("jwks 只能包含公钥")
		}
		switch pk := k.Key.(type) {
		case *ecdsa.PublicKey:
			if pk.Curve != elliptic.P256() && pk.Curve != elliptic.P384() && pk.Curve != elliptic.P521() {
				return nil, invalidInput("不支持的椭圆曲线")
			}
		case *rsa.PublicKey:
			if pk.N.BitLen() < 2048 {
				return nil, invalidInput("RSA 密钥至少 2048 位")
			}
		case ed25519.PublicKey:
		default:
			return nil, invalidInput("不支持的密钥类型")
		}
	}
	return &set, nil
}
