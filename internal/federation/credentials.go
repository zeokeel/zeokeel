package federation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 外部授权的时间参数（规格第 10.14.4 节）。
const (
	stateTTL      = 10 * time.Minute
	refreshMargin = 60 * time.Second
)

func hashState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

// ConnectURL 是员工为外部服务完成本人授权的站内页面（/me/connections 中该服务的 "去授权"，第 12.11.5 节）。
func ConnectURL(serverID uuid.UUID) string {
	return "/me/connections?connect=" + serverID.String()
}

func needConnect(srv serverRef) *contract.Error {
	link := ConnectURL(srv.ID)
	var e *contract.Error
	if srv.Auth.Type == AuthAPIKey {
		e = contract.Errorf(contract.CodeForbidden, "尚未设置外部服务 %q 的个人 API key", srv.Title)
		e.Hint = fmt.Sprintf("请先调用 platform.federation.set_api_key（id = %s）设置本人在外部服务的 API key；或请用户打开 %s 自行设置", srv.ID, link)
	} else {
		e = contract.Errorf(contract.CodeForbidden, "尚未授权外部服务 %q，或授权已失效", srv.Title)
		e.Hint = fmt.Sprintf("请先调用 platform.federation.connect（id = %s）完成本人对外部服务的授权；或请用户打开 %s 点 \"去授权\"", srv.ID, link)
	}
	// 直达地址：助理回答与界面据此给出 "去授权" 链接（ADR-236）
	e.Details = map[string]any{"connectUrl": link, "serverId": srv.ID.String(), "serverTitle": srv.Title}
	return e
}

// credentialFor 返回调用者访问 srv 所用的外部凭据（规格第 10.14.4 节）。
func (s *Service) credentialFor(ctx context.Context, c *contract.Call, srv serverRef) (credential, error) {
	switch srv.Auth.Type {
	case AuthOAuth2:
		t, err := s.accessToken(ctx, c, srv)
		return bearer(t), err
	case AuthAPIKey:
		a := srv.Auth
		if a.Per == PerServer {
			if srv.APIKey == "" {
				return credential{}, contract.Errorf(contract.CodeUnavailable, "外部服务 %q 尚未设置 API key", srv.Title)
			}
			k, err := s.decrypt(srv.APIKey)
			return credential{Key: k, In: a.In, Name: a.Name, Scheme: a.Scheme}, err
		}
		if c.Principal == nil {
			return credential{}, needConnect(srv)
		}
		var enc string
		err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT access_token FROM platform.fed_credential WHERE server_id = $1 AND user_id = $2`,
				srv.ID, c.Principal.UserID).Scan(&enc)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return credential{}, needConnect(srv)
		}
		if err != nil {
			return credential{}, err
		}
		k, err := s.decrypt(enc)
		return credential{Key: k, In: a.In, Name: a.Name, Scheme: a.Scheme}, err
	}
	return credential{}, nil
}

func (s *Service) decrypt(c string) (string, error) {
	b, err := s.d.Cipher.Decrypt(c)
	if err != nil {
		return "", fmt.Errorf("解密外部凭据: %w", err)
	}
	return string(b), nil
}

func (s *Service) encrypt(p string) (string, error) {
	c, err := s.d.Cipher.Encrypt([]byte(p))
	if err != nil {
		return "", fmt.Errorf("加密外部凭据: %w", err)
	}
	return c, nil
}

func (s *Service) clientSecret(srv serverRef) (string, error) {
	if srv.ClientSecret == "" {
		return "", nil
	}
	return s.decrypt(srv.ClientSecret)
}

// accessToken 返回调用者对 srv 的外部访问令牌；type none 时为空。过期（提前 60 秒）时刷新并保存。
func (s *Service) accessToken(ctx context.Context, c *contract.Call, srv serverRef) (string, error) {
	if srv.Auth.Type != AuthOAuth2 {
		return "", nil
	}
	if c.Principal == nil {
		return "", needConnect(srv)
	}
	var token string
	revoked := false
	err := s.inTx(ctx, c, false, func(ctx context.Context, tx pgx.Tx) error {
		token, revoked = "", false
		var at string
		var rt *string
		var exp *time.Time
		err := tx.QueryRow(ctx, `SELECT access_token, refresh_token, expires_at FROM platform.fed_credential
WHERE server_id = $1 AND user_id = $2 FOR UPDATE`, srv.ID, c.Principal.UserID).Scan(&at, &rt, &exp)
		if errors.Is(err, pgx.ErrNoRows) {
			revoked = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取外部凭据: %w", err)
		}
		if exp == nil || exp.After(s.d.Now().Add(refreshMargin)) {
			token, err = s.decrypt(at)
			return err
		}
		if rt == nil {
			revoked = true
			return deleteCredential(ctx, tx, srv.ID, c.Principal.UserID)
		}
		refresh, err := s.decrypt(*rt)
		if err != nil {
			return err
		}
		secret, err := s.clientSecret(srv)
		if err != nil {
			return err
		}
		tr, err := refreshToken(ctx, s.d.HTTP, srv.Auth, secret, refresh, srv.URL)
		if errors.Is(err, errInvalidGrant) {
			revoked = true
			return deleteCredential(ctx, tx, srv.ID, c.Principal.UserID)
		}
		if err != nil {
			return externalError("刷新外部授权失败", err)
		}
		if tr.RefreshToken == "" {
			tr.RefreshToken = refresh
		}
		token = tr.AccessToken
		return s.saveCredential(ctx, tx, srv.ID, c.Principal.UserID, tr)
	})
	if err != nil {
		return "", err
	}
	if revoked {
		return "", needConnect(srv)
	}
	return token, nil
}

func deleteCredential(ctx context.Context, tx pgx.Tx, serverID, user uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM platform.fed_credential WHERE server_id = $1 AND user_id = $2`, serverID, user); err != nil {
		return fmt.Errorf("删除外部凭据: %w", err)
	}
	return nil
}

func (s *Service) saveCredential(ctx context.Context, tx pgx.Tx, serverID, user uuid.UUID, tr *tokenResponse) error {
	at, err := s.encrypt(tr.AccessToken)
	if err != nil {
		return err
	}
	var rt *string
	if tr.RefreshToken != "" {
		enc, err := s.encrypt(tr.RefreshToken)
		if err != nil {
			return err
		}
		rt = &enc
	}
	now := s.d.Now()
	var exp *time.Time
	if tr.ExpiresIn > 0 {
		e := now.Add(time.Duration(tr.ExpiresIn) * time.Second)
		exp = &e
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.fed_credential (server_id, user_id, access_token, refresh_token, expires_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $6)
ON CONFLICT (server_id, user_id) DO UPDATE SET access_token = excluded.access_token, refresh_token = excluded.refresh_token,
  expires_at = excluded.expires_at, updated_at = excluded.updated_at`, serverID, user, at, rt, exp, now); err != nil {
		return fmt.Errorf("保存外部凭据: %w", err)
	}
	return nil
}

func (s *Service) connections(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	type conn struct {
		ID          uuid.UUID  `json:"id"`
		Prefix      string     `json:"prefix"`
		Title       string     `json:"title"`
		AuthType    string     `json:"authType"`
		Per         *string    `json:"per"` // apikey 服务的 server | user；其他类型为 null
		Connected   bool       `json:"connected"`
		ConnectedAt *time.Time `json:"connectedAt"`
		// Expired：OAuth 访问令牌已过期且没有刷新令牌，下次调用会要求重新授权（界面显示 "已过期"）。
		Expired bool `json:"expired"`
	}
	out := []conn{}
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, connectionsSQL, c.Principal.UserID, s.d.Now().Add(refreshMargin))
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (conn, error) {
			var x conn
			err := r.Scan(&x.ID, &x.Prefix, &x.Title, &x.AuthType, &x.Per, &x.Connected, &x.ConnectedAt, &x.Expired)
			return x, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []conn{}
	}
	return &contract.Result{Value: map[string]any{"servers": out}}, nil
}

func (s *Service) connect(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		srv, err := loadServer(ctx, tx, in.ID, false)
		if err != nil {
			return nil, err
		}
		if srv.Status != "active" {
			return nil, contract.Errorf(contract.CodeUnavailable, "外部服务已停用")
		}
		if srv.Auth.Type != AuthOAuth2 {
			return nil, validation("id", reasonInvalid, "该外部服务不需要授权")
		}
		state := randomToken(32)
		verifier, challenge := newPKCE()
		encVerifier, err := s.encrypt(verifier)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		exp := now.Add(stateTTL)
		if _, err := tx.Exec(ctx, `DELETE FROM platform.fed_oauth_state WHERE expires_at < $1`, now); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.fed_oauth_state (state_hash, server_id, user_id, code_verifier, expires_at)
VALUES ($1, $2, $3, $4, $5)`, hashState(state), srv.ID, c.Principal.UserID, encVerifier, exp); err != nil {
			return nil, err
		}
		u, err := authorizeURL(srv.Auth, s.redirectURI(), state, challenge, srv.URL)
		if err != nil {
			return nil, validation("auth.authorizationEndpoint", reasonInvalid, err.Error())
		}
		return &outcome{Value: map[string]any{"authorizeUrl": u, "expiresAt": exp.UTC()}}, nil
	})
}

type finishArgs struct {
	State string `json:"state"`
	Code  string `json:"code"`
}

// connectFinish 消费 state、换取外部令牌并保存（同一事务：失败时 state 不被消费）。
func (s *Service) connectFinish(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in finishArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var serverID uuid.UUID
		var encVerifier string
		err := tx.QueryRow(ctx, `DELETE FROM platform.fed_oauth_state WHERE state_hash = $1 AND user_id = $2 AND expires_at > $3
RETURNING server_id, code_verifier`, hashState(in.State), c.Principal.UserID, s.d.Now()).Scan(&serverID, &encVerifier)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, validation("state", reasonInvalid, "授权请求无效或已过期，请重新发起授权")
		}
		if err != nil {
			return nil, err
		}
		srv, err := loadServer(ctx, tx, serverID, false)
		if err != nil {
			return nil, err
		}
		verifier, err := s.decrypt(encVerifier)
		if err != nil {
			return nil, err
		}
		secret, err := s.clientSecret(srv)
		if err != nil {
			return nil, err
		}
		tr, err := exchangeCode(ctx, s.d.HTTP, srv.Auth, secret, in.Code, verifier, s.redirectURI(), srv.URL)
		if errors.Is(err, errInvalidGrant) {
			return nil, validation("code", reasonInvalid, "外部授权码无效或已过期，请重新发起授权")
		}
		if err != nil {
			return nil, externalError("向外部授权服务器换取令牌失败", err)
		}
		if err := s.saveCredential(ctx, tx, srv.ID, c.Principal.UserID, tr); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": srv.ID, "prefix": srv.Prefix, "connected": true}}, nil
	})
}

type apiKeyArgs struct {
	ID     uuid.UUID `json:"id"`
	APIKey string    `json:"apiKey"`
}

// setAPIKey 保存本人对 per = user 的 apikey 服务的 API key（密文存于 fed_credential.access_token）。
func (s *Service) setAPIKey(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in apiKeyArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		srv, err := loadServer(ctx, tx, in.ID, false)
		if err != nil {
			return nil, err
		}
		if srv.Auth.Type != AuthAPIKey || srv.Auth.Per != PerUser {
			return nil, validation("id", reasonInvalid, "该外部服务不使用个人 API key")
		}
		if err := s.saveCredential(ctx, tx, srv.ID, c.Principal.UserID, &tokenResponse{AccessToken: in.APIKey}); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": srv.ID, "connected": true}}, nil
	})
}

func (s *Service) disconnect(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.fed_credential WHERE server_id = $1 AND user_id = $2`, in.ID, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID, "removed": tag.RowsAffected() > 0}}, nil
	})
}
