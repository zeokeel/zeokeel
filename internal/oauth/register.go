package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// SettingDCREnabled 是动态客户端注册的开关（platform.setting，JSON 布尔，默认 false = 关闭，第 9.3.1 节）。
const SettingDCREnabled = "oauth.dcr_enabled"

const maxRegistrationBody = 64 << 10

// registrationRequest 是 RFC 7591 注册请求中平台使用的字段。
type registrationRequest struct {
	RedirectURIs            []string        `json:"redirect_uris"`
	ClientName              string          `json:"client_name"`
	TokenEndpointAuthMethod string          `json:"token_endpoint_auth_method"`
	GrantTypes              []string        `json:"grant_types"`
	ResponseTypes           []string        `json:"response_types"`
	JWKS                    json.RawMessage `json:"jwks"`
	JWKSURI                 string          `json:"jwks_uri"`
}

type registrationResponse struct {
	ClientID                string          `json:"client_id"`
	ClientSecret            string          `json:"client_secret,omitempty"`
	ClientIDIssuedAt        int64           `json:"client_id_issued_at"`
	ClientSecretExpiresAt   *int64          `json:"client_secret_expires_at,omitempty"`
	ClientName              string          `json:"client_name,omitempty"`
	RedirectURIs            []string        `json:"redirect_uris"`
	TokenEndpointAuthMethod string          `json:"token_endpoint_auth_method"`
	GrantTypes              []string        `json:"grant_types"`
	ResponseTypes           []string        `json:"response_types"`
	JWKS                    json.RawMessage `json:"jwks,omitempty"`
	JWKSURI                 string          `json:"jwks_uri,omitempty"`
}

func (s *Server) dcrEnabled(ctx context.Context) (bool, error) {
	var on bool
	err := store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		raw, err := store.GetSetting(ctx, tx, SettingDCREnabled)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, &on) != nil {
			s.o.Logger.WarnContext(ctx, "设置不是布尔值，按关闭处理", "key", SettingDCREnabled)
			on = false
		}
		return nil
	})
	return on, err
}

func registrationError(w http.ResponseWriter, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}

// validRegisteredRedirect：DCR 客户端的 redirect_uri 必须是绝对地址、无 fragment；https，或指向本机回环地址的 http。
func validRegisteredRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || strings.Contains(raw, "#") || u.Host == "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		if h == "localhost" {
			return true
		}
		ip := net.ParseIP(h)
		return ip != nil && ip.IsLoopback()
	}
	return false
}

// handleRegister：POST /oauth/register（RFC 7591，P1，默认关闭；DCR 已弃用，仅为兼容旧客户端保留，第 9.3.1 节）。
// 关闭时返回 404。注册的客户端 kind = registered，只能使用授权码 + PKCE 与刷新令牌。
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	on, err := s.dcrEnabled(ctx)
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "读取 DCR 开关失败", "err", err)
		http.Error(w, "内部错误", http.StatusInternalServerError)
		return
	}
	if !on {
		http.NotFound(w, r)
		return
	}
	if !s.limitRegister(w, r) {
		return
	}
	var in registrationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRegistrationBody)).Decode(&in); err != nil {
		registrationError(w, "invalid_client_metadata", "请求体不是合法的 JSON")
		return
	}
	if len(in.RedirectURIs) == 0 {
		registrationError(w, "invalid_redirect_uri", "缺少 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRegisteredRedirect(u) {
			registrationError(w, "invalid_redirect_uri", fmt.Sprintf("redirect_uri %q 不合法（只允许 https 或本机 http，且不得含 fragment）", u))
			return
		}
	}
	if in.TokenEndpointAuthMethod == "" {
		in.TokenEndpointAuthMethod = AuthClientSecretBasic // RFC 7591 第 2 节的默认值
	}
	if len(in.GrantTypes) == 0 {
		in.GrantTypes = []string{"authorization_code"}
	}
	if len(in.ResponseTypes) == 0 {
		in.ResponseTypes = []string{"code"}
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			registrationError(w, "invalid_client_metadata", fmt.Sprintf("不支持的 grant_type %q", g))
			return
		}
	}
	if !slices.Equal(in.ResponseTypes, []string{"code"}) {
		registrationError(w, "invalid_client_metadata", "response_types 只能为 [\"code\"]")
		return
	}
	if len([]rune(in.ClientName)) > 200 {
		registrationError(w, "invalid_client_metadata", "client_name 过长")
		return
	}
	meta := clientMetadata{TokenEndpointAuthMethod: in.TokenEndpointAuthMethod, Dynamic: true}
	var secret string
	var secretHash *string
	switch in.TokenEndpointAuthMethod {
	case AuthNone:
	case AuthClientSecretBasic, AuthClientSecretPost:
		if secret, err = newClientSecret(); err != nil {
			s.o.Logger.ErrorContext(ctx, "生成客户端密钥失败", "err", err)
			http.Error(w, "内部错误", http.StatusInternalServerError)
			return
		}
		h := HashClientSecret(secret)
		secretHash = &h
	case AuthPrivateKeyJWT:
		if err := validateKeySource(in.JWKS, in.JWKSURI); err != nil {
			registrationError(w, "invalid_client_metadata", err.Error())
			return
		}
		meta.JWKS, meta.JWKSURI = in.JWKS, in.JWKSURI
	default:
		registrationError(w, "invalid_client_metadata", fmt.Sprintf("不支持的 token_endpoint_auth_method %q", in.TokenEndpointAuthMethod))
		return
	}
	if (len(in.JWKS) > 0 || in.JWKSURI != "") && in.TokenEndpointAuthMethod != AuthPrivateKeyJWT {
		registrationError(w, "invalid_client_metadata", "只有 private_key_jwt 客户端可以登记 jwks")
		return
	}
	id, err := randomID("dcr-")
	if err != nil {
		http.Error(w, "内部错误", http.StatusInternalServerError)
		return
	}
	name := strings.TrimSpace(in.ClientName)
	if name == "" {
		name = id
	}
	metaJSON, _ := json.Marshal(meta)
	now := s.now()
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("insert_client"), id, KindRegistered, name, in.RedirectURIs, secretHash, nil, metaJSON, nil, now)
		return err
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "保存动态注册的客户端失败", "err", err)
		http.Error(w, "内部错误", http.StatusInternalServerError)
		return
	}
	s.o.Logger.InfoContext(ctx, "动态注册客户端", "client", id, "auth_method", in.TokenEndpointAuthMethod)
	resp := registrationResponse{
		ClientID: id, ClientSecret: secret, ClientIDIssuedAt: now.Unix(), ClientName: name, RedirectURIs: in.RedirectURIs,
		TokenEndpointAuthMethod: in.TokenEndpointAuthMethod, GrantTypes: in.GrantTypes, ResponseTypes: in.ResponseTypes,
		JWKS: in.JWKS, JWKSURI: in.JWKSURI,
	}
	if secret != "" {
		zero := int64(0)
		resp.ClientSecretExpiresAt = &zero
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}
