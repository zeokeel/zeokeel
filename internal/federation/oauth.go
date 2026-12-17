package federation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// errInvalidGrant 表示外部授权服务器拒绝了授权码或刷新令牌（凭据应删除，用户需重新授权）。
var errInvalidGrant = errors.New("外部授权已失效（invalid_grant）")

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newPKCE 生成 PKCE verifier 与 S256 challenge。
func newPKCE() (verifier, challenge string) {
	verifier = randomToken(32)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizeURL 生成外部授权地址（授权码 + PKCE，带 RFC 8707 resource）。
func authorizeURL(a AuthConfig, redirectURI, state, challenge, resource string) (string, error) {
	u, err := url.Parse(a.AuthorizationEndpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("授权端点无效: %q", a.AuthorizationEndpoint)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", a.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if len(a.Scopes) > 0 {
		q.Set("scope", strings.Join(a.Scopes, " "))
	}
	if resource != "" {
		q.Set("resource", resource)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// tokenResponse 是令牌端点的响应。
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

func exchangeCode(ctx context.Context, doer HTTPDoer, a AuthConfig, secret, code, verifier, redirectURI, resource string) (*tokenResponse, error) {
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirectURI}}
	return postToken(ctx, doer, a, secret, resource, f)
}

func refreshToken(ctx context.Context, doer HTTPDoer, a AuthConfig, secret, refresh, resource string) (*tokenResponse, error) {
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	return postToken(ctx, doer, a, secret, resource, f)
}

// postToken 以 client_secret_post 向令牌端点提交表单。
func postToken(ctx context.Context, doer HTTPDoer, a AuthConfig, secret, resource string, f url.Values) (*tokenResponse, error) {
	f.Set("client_id", a.ClientID)
	if secret != "" {
		f.Set("client_secret", secret)
	}
	if resource != "" {
		f.Set("resource", resource)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenEndpoint, strings.NewReader(f.Encode()))
	if err != nil {
		return nil, fmt.Errorf("令牌端点无效: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := doer.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("请求外部令牌端点: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取外部令牌响应: %w", err)
	}
	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)
	if tr.Error == "invalid_grant" {
		return nil, errInvalidGrant
	}
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		return nil, fmt.Errorf("外部令牌端点返回 HTTP %d（%s）", resp.StatusCode, tr.Error)
	}
	return &tr, nil
}
