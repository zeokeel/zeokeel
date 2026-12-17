package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// OAuth 客户端类型（platform.oauth_client.kind，第 9.3.3 节）。
const (
	ClientKindFirstParty = "first_party"
	ClientKindRegistered = "registered"
	ClientKindCIMD       = "cimd"
	ClientKindService    = "service"
)

// 令牌端点的客户端认证方式（保存在 oauth_client.metadata.token_endpoint_auth_method）。
const (
	authMethodNone       = "none"
	authMethodSecret     = "client_secret_basic"
	authMethodPrivateJWT = "private_key_jwt"
)

type oauthClientOut struct {
	ID                      string     `json:"id"`
	Kind                    string     `json:"kind"`
	Name                    string     `json:"name"`
	RedirectURIs            []string   `json:"redirectUris"`
	Status                  string     `json:"status"`
	TokenEndpointAuthMethod string     `json:"tokenEndpointAuthMethod"`
	ServiceUserID           *uuid.UUID `json:"serviceUserId,omitempty"`
	CreatedBy               *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt               time.Time  `json:"createdAt"`
	// ClientSecret 只在 create 的结果中出现一次（第 9.3.3 节），不保存到幂等行与审计。
	ClientSecret string `json:"clientSecret,omitempty"`
}

const oauthClientProps = `"id":{"type":"string"},"kind":{"type":"string","enum":["first_party","registered","cimd","service"]},"name":{"type":"string"},` +
	`"redirectUris":{"type":"array","items":{"type":"string"}},"status":{"type":"string","enum":["active","revoked"]},` +
	`"tokenEndpointAuthMethod":{"type":"string","enum":["none","client_secret_basic","private_key_jwt"]},` +
	`"serviceUserId":{"type":"string","format":"uuid"},"createdBy":{"type":"string","format":"uuid"},"createdAt":` + dateTime

var oauthClientSchema = outSchema(oauthClientProps, "id", "kind", "name", "redirectUris", "status", "tokenEndpointAuthMethod")

func (s *Service) oauthClientSpecs() []contract.CapabilitySpec {
	idIn := prop("id", `{"type":"string","minLength":1,"maxLength":2048}`)
	list := querySpec("platform.oauth.client.list", "OAuth 客户端列表",
		"列出 OAuth 客户端（内置、自动登记的 CIMD、管理员登记的客户端与服务账号），可按类型与状态过滤。不返回密钥。",
		prop("kind", `{"type":"string","enum":["first_party","registered","cimd","service"]}`)+","+prop("status", `{"type":"string","enum":["active","revoked"]}`),
		outSchema(`"items":{"type":"array","items":`+oauthClientSchema+`}`, "items"), s.oauthClientList,
		ex("全部服务账号", `{"kind":"service"}`, ""))
	get := querySpec("platform.oauth.client.get", "OAuth 客户端详情", "按 client_id 读取 OAuth 客户端（不含密钥）。",
		idIn, oauthClientSchema, s.oauthClientGet, ex("读取客户端", `{"id":"`+exClientAgent+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))

	jwksS := `{"type":"object","description":"service 客户端的公钥集（JWKS），登记后以 private_key_jwt 认证，不生成密钥","properties":{"keys":{"type":"array","minItems":1,"maxItems":10,"items":{"type":"object"}}},"required":["keys"]}`
	create := mutationSpec("platform.oauth.client.create", "登记 OAuth 客户端",
		"登记 MCP 客户端（registered，需要回调地址；confidential 为 true 时生成密钥）或服务账号（service，client_credentials，自动创建对应的服务用户）。"+
			"密钥只在本次结果中显示一次；service 客户端可改为登记 JWKS 使用 private_key_jwt。服务账号的权限 = 它在各应用中被绑定的角色。",
		contract.RiskHigh, false,
		prop("kind", `{"type":"string","enum":["registered","service"]}`)+","+prop("name", `{"type":"string","minLength":1,"maxLength":100}`)+","+
			prop("redirectUris", `{"type":"array","maxItems":10,"items":{"type":"string","maxLength":2048},"description":"registered 必填：https 地址或本机回调（localhost、127.0.0.1、[::1]）"}`)+","+
			prop("confidential", `{"type":"boolean","default":false}`)+","+prop("jwks", jwksS),
		outSchema(oauthClientProps+`,"clientSecret":{"type":"string"}`, "id", "kind", "name", "status", "tokenEndpointAuthMethod"),
		[]string{"kind", "name"}, s.oauthClientCreate,
		ex("登记桌面 Agent", `{"kind":"registered","name":"桌面助手","redirectUris":["http://127.0.0.1:33418/callback"]}`, ""),
		ex("创建 ERP 同步服务账号", `{"kind":"service","name":"ERP 同步"}`, ""))
	create.Annotations = contract.Annotations{}
	create.SecretOutput = []string{"clientSecret"}
	revoke := mutationSpec("platform.oauth.client.revoke", "吊销 OAuth 客户端",
		"吊销客户端：不再签发令牌，吊销其全部刷新令牌；已签发的访问令牌在 60 秒内被拒绝。service 客户端同时停用其服务用户（serviceUserDisabled）。内置客户端不能吊销。",
		contract.RiskHigh, true, idIn, outSchema(`"id":{"type":"string"},"status":{"type":"string","enum":["revoked"]},"serviceUserDisabled":{"type":"string","format":"uuid"}`, "id", "status"),
		[]string{"id"}, s.oauthClientRevoke,
		ex("吊销不再使用的客户端", `{"id":"`+exClientAgent+`"}`, `{"id":"`+exClientAgent+`","status":"revoked"}`))

	policyS := `{"type":"object","properties":{"apps":{"type":"array","maxItems":200,"items":{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"},"description":"允许访问的应用；省略表示全部"},` +
		`"maxStage":{"type":"string","enum":["off","readonly","write_confirm","write"]}},"required":["maxStage"],"additionalProperties":false}`
	policyGet := querySpec("platform.oauth.client.policy.get", "客户端策略",
		"读取 MCP 客户端策略（平台设置 mcp.client_policy）：每个客户端允许访问的应用与最高接入阶段。给出 clientId 时只返回该客户端。",
		prop("clientId", `{"type":"string","minLength":1,"maxLength":2048}`),
		outSchema(`"policies":{"type":"object","additionalProperties":`+policyS+`}`, "policies"), s.oauthPolicyGet,
		ex("全部客户端策略", `{}`, ""), ex("某个客户端", `{"clientId":"`+exClientAgent+`"}`, ""))
	policyUpdate := mutationSpec("platform.oauth.client.policy.update", "修改客户端策略",
		"设置某个 OAuth 客户端允许访问的应用与最高接入阶段（实际阶段 = min(应用阶段, 客户端策略)）；policy 为 null 表示删除该客户端的策略。",
		contract.RiskHigh, true,
		prop("clientId", `{"type":"string","minLength":1,"maxLength":2048}`)+","+prop("policy", `{"anyOf":[`+policyS+`,{"type":"null"}]}`),
		outSchema(`"clientId":{"type":"string"},"policy":{"anyOf":[`+policyS+`,{"type":"null"}]}`, "clientId", "policy"),
		[]string{"clientId", "policy"}, s.oauthPolicyUpdate,
		ex("限制报表助手只读访问 CRM", `{"clientId":"`+exClientAgent+`","policy":{"apps":["crm"],"maxStage":"readonly"}}`,
			`{"clientId":"`+exClientAgent+`","policy":{"apps":["crm"],"maxStage":"readonly"}}`))
	return []contract.CapabilitySpec{list, get, create, revoke, policyGet, policyUpdate}
}

const oauthClientCols = `id, kind, name, redirect_uris, status, coalesce(metadata->>'token_endpoint_auth_method', CASE WHEN secret_hash IS NULL THEN 'none' ELSE 'client_secret_basic' END),
       service_user_id, created_by, created_at`

func scanOAuthClient(row pgx.Row) (*oauthClientOut, error) {
	var c oauthClientOut
	err := row.Scan(&c.ID, &c.Kind, &c.Name, &c.RedirectURIs, &c.Status, &c.TokenEndpointAuthMethod, &c.ServiceUserID, &c.CreatedBy, &c.CreatedAt)
	if c.RedirectURIs == nil {
		c.RedirectURIs = []string{}
	}
	return &c, err
}

func loadOAuthClient(ctx context.Context, tx pgx.Tx, id string, lock bool) (*oauthClientOut, error) {
	q := `SELECT ` + oauthClientCols + ` FROM platform.oauth_client WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	c, err := scanOAuthClient(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("OAuth 客户端")
	}
	return c, err
}

func (s *Service) oauthClientList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	items := []*oauthClientOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+oauthClientCols+` FROM platform.oauth_client
WHERE ($1 = '' OR kind = $1) AND ($2 = '' OR status = $2) ORDER BY created_at DESC, id LIMIT 1000`, in.Kind, in.Status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cl, err := scanOAuthClient(rows)
			if err != nil {
				return err
			}
			items = append(items, cl)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) oauthClientGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var out *oauthClientOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = loadOAuthClient(ctx, tx, in.ID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

// randomToken 返回 n 字节随机数的 Base64URL（无填充）。
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// newClientID 生成 client_id：<前缀>-<16 位小写 base32>。服务账号的服务用户以同一字符串为用户名。
func newClientID(prefix string) string {
	return prefix + "-" + strings.ToLower(rand.Text()[:16])
}

// hashClientSecret 与 oauth.HashClientSecret 相同：SHA-256 十六进制（第 16.3 节）。
func hashClientSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// validRedirectURI：https，或本机回调 http://localhost|127.0.0.1|[::1]；不得带片段（OAuth 2.1）。
func validRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

func (s *Service) oauthClientCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind         string          `json:"kind"`
		Name         string          `json:"name"`
		RedirectURIs []string        `json:"redirectUris"`
		Confidential bool            `json:"confidential"`
		JWKS         json.RawMessage `json:"jwks"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	method := authMethodNone
	switch in.Kind {
	case ClientKindRegistered:
		if len(in.RedirectURIs) == 0 {
			return nil, validation("redirectUris", reasonRequired, "registered 客户端必须登记回调地址")
		}
		for _, r := range in.RedirectURIs {
			if !validRedirectURI(r) {
				return nil, validation("redirectUris", reasonInvalid, "回调地址必须是 https 或本机回调（localhost、127.0.0.1、[::1]），且不带片段: "+r)
			}
		}
		if len(in.JWKS) > 0 {
			return nil, validation("jwks", reasonInvalid, "只有 service 客户端可以登记 JWKS")
		}
		if in.Confidential {
			method = authMethodSecret
		}
	case ClientKindService:
		if len(in.RedirectURIs) > 0 {
			return nil, validation("redirectUris", reasonInvalid, "service 客户端使用 client_credentials，不登记回调地址")
		}
		method = authMethodSecret
		if len(in.JWKS) > 0 {
			method = authMethodPrivateJWT
		}
	}
	var secret, secretHash string
	if method == authMethodSecret {
		var err error
		if secret, err = randomToken(32); err != nil {
			return nil, err
		}
		secretHash = hashClientSecret(secret)
	}
	meta := map[string]any{"token_endpoint_auth_method": method}
	if len(in.JWKS) > 0 {
		meta["jwks"] = in.JWKS
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("编码客户端元数据: %w", err)
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		prefix := "cli"
		var serviceUser *uuid.UUID
		if in.Kind == ClientKindService {
			prefix = "svc"
		}
		id := newClientID(prefix)
		if in.Kind == ClientKindService {
			uid := s.d.NewID()
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, is_service, created_at, updated_at)
VALUES ($1, $2, $3, 'active', true, $4, $4)`, uid, id, in.Name, now); err != nil {
				return nil, fmt.Errorf("创建服务用户: %w", err)
			}
			serviceUser = &uid
		}
		redirects := in.RedirectURIs
		if redirects == nil {
			redirects = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, secret_hash, service_user_id, metadata, status, created_by, created_at)
VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, 'active', $8, $9)`,
			id, in.Kind, in.Name, redirects, secretHash, serviceUser, metaJSON, c.Principal.UserID, now); err != nil {
			return nil, fmt.Errorf("登记客户端: %w", err)
		}
		cl, err := loadOAuthClient(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: cl, Ident: map[string]any{"id": id, "serviceUserId": serviceUser}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	res.Value.(*oauthClientOut).ClientSecret = secret
	return res, nil
}

func (s *Service) oauthClientRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if s.d.Revoker == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "令牌吊销服务未启用")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cl, err := loadOAuthClient(ctx, tx, in.ID, true)
		if err != nil {
			return nil, err
		}
		if cl.Kind == ClientKindFirstParty {
			return nil, contract.Errorf(contract.CodeInvalidInput, "内置客户端不能吊销")
		}
		if err := s.d.Revoker.RevokeClient(ctx, tx, in.ID, s.d.Now()); err != nil {
			return nil, err
		}
		out := map[string]any{"id": in.ID, "status": "revoked"}
		// service 客户端：同一事务停用对应的服务用户并吊销其会话与令牌（第 9.5 节），结果与审计中注明
		if cl.Kind == ClientKindService && cl.ServiceUserID != nil {
			if _, err := tx.Exec(ctx, `UPDATE platform.users SET status = 'disabled', updated_at = $2 WHERE id = $1`, *cl.ServiceUserID, s.d.Now()); err != nil {
				return nil, fmt.Errorf("停用服务用户: %w", err)
			}
			if _, err := s.revokeUserAuth(ctx, tx, *cl.ServiceUserID); err != nil {
				return nil, err
			}
			out["serviceUserDisabled"] = *cl.ServiceUserID
		}
		return &outcome{Value: out}, nil
	})
}

func loadClientPolicies(ctx context.Context, tx pgx.Tx, lock bool) (map[string]ClientPolicy, error) {
	q := `SELECT value FROM platform.setting WHERE key = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var raw []byte
	err := tx.QueryRow(ctx, q, SettingClientPolicy).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]ClientPolicy{}, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := ParseClientPolicy(raw)
	if err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]ClientPolicy{}
	}
	return m, nil
}

func (s *Service) oauthPolicyGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ClientID string `json:"clientId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var m map[string]ClientPolicy
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		m, err = loadClientPolicies(ctx, tx, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	if in.ClientID != "" {
		sub := map[string]ClientPolicy{}
		if p, ok := m[in.ClientID]; ok {
			sub[in.ClientID] = p
		}
		m = sub
	}
	return result(map[string]any{"policies": m}), nil
}

func (s *Service) oauthPolicyUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ClientID string        `json:"clientId"`
		Policy   *ClientPolicy `json:"policy"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadOAuthClient(ctx, tx, in.ClientID, false); err != nil {
			if ce := contract.AsError(err); ce.Code == contract.CodeNotFound {
				return nil, validation("clientId", reasonNotFound, "OAuth 客户端不存在")
			}
			return nil, err
		}
		m, err := loadClientPolicies(ctx, tx, true)
		if err != nil {
			return nil, err
		}
		if in.Policy == nil {
			delete(m, in.ClientID)
		} else {
			m[in.ClientID] = *in.Policy
		}
		if err := store.PutSetting(ctx, tx, SettingClientPolicy, m, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"clientId": in.ClientID, "policy": in.Policy}}, nil
	})
}
