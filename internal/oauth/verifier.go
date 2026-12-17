package oauth

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

func unauthenticated(msg string) error {
	return contract.Errorf(contract.CodeUnauthenticated, "%s", msg)
}

// VerifyBearer 实现 contract.TokenVerifier（第 9.3.4 节）：校验签名、iss、过期、aud 精确等于本次请求端点的归一化 URL、
// 用户 status = 'active'、客户端 status = 'active'（两者缓存 ≤ 60 秒）。失败返回 unauthenticated。
// zkp_ / zks_ 前缀的长期令牌走 verifyAPIToken（ADR-080）。
func (s *Server) VerifyBearer(ctx context.Context, token, resource string) (*contract.Principal, error) {
	if crypto.IsAPIToken(token) {
		return s.verifyAPIToken(ctx, token, resource)
	}
	var c accessClaims
	if err := verifyJWT(token, func(kid string) *signingKey { return s.lookupKey(ctx, kid) }, &c); err != nil {
		return nil, unauthenticated("令牌无效")
	}
	now := s.now()
	if c.Issuer != s.issuer {
		return nil, unauthenticated("令牌签发方不符")
	}
	if c.Expiry <= now.Unix() {
		return nil, unauthenticated("令牌已过期")
	}
	aud, err := NormalizeResource(resource)
	if err != nil || c.Audience != aud {
		return nil, unauthenticated("令牌的受众与端点不符")
	}
	uid, err := uuid.Parse(c.Subject)
	if err != nil || uid.String() == store.SystemUserID {
		return nil, unauthenticated("令牌主体无效")
	}
	ok, err := s.userActive(ctx, uid)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "校验用户状态失败")
	}
	if !ok {
		return nil, unauthenticated("用户不可用")
	}
	ok, err = s.clientActive(ctx, c.ClientID)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "校验客户端状态失败")
	}
	if !ok {
		return nil, unauthenticated("客户端已吊销")
	}
	return &contract.Principal{
		UserID:   uid,
		ClientID: c.ClientID,
		Scopes:   strings.Fields(c.Scope),
		Channel:  contract.ChannelMCP,
		AuthTime: time.Unix(c.AuthTime, 0).UTC(),
	}, nil
}

func (s *Server) cachedStatus(ctx context.Context, key string, load func(ctx context.Context, tx pgx.Tx) (bool, error)) (bool, error) {
	now := s.now()
	s.status.mu.Lock()
	e, hit := s.status.entries[key]
	s.status.mu.Unlock()
	if hit && now.Sub(e.at) < StatusCacheTTL {
		return e.ok, nil
	}
	var ok bool
	err := store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ok, err = load(ctx, tx)
		return err
	})
	if err != nil {
		return false, err
	}
	s.status.mu.Lock()
	s.status.entries[key] = statusEntry{ok: ok, at: now}
	s.status.mu.Unlock()
	return ok, nil
}

// HandleEvent 处理 zeokeel_events（第 4.3 节）：auth_revoked 清除对应用户或客户端的状态缓存。
func (s *Server) HandleEvent(e store.Event) {
	if e.Type != store.EventAuthRevoked {
		return
	}
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	if e.User != "" {
		delete(s.status.entries, "u:"+e.User)
	}
	if e.Client != "" {
		delete(s.status.entries, "c:"+e.Client)
		if id, ok := strings.CutPrefix(e.Client, PATClientPrefix); ok { // 长期令牌吊销（ADR-080）
			if tid, err := uuid.Parse(id); err == nil {
				s.apiTokens.mu.Lock()
				delete(s.apiTokens.rows, tid)
				s.apiTokens.mu.Unlock()
			}
		}
	}
}

// InvalidateAll 清空全部缓存（listen 连接重连后，第 4.3 节）。
func (s *Server) InvalidateAll() {
	s.status.mu.Lock()
	s.status.entries = map[string]statusEntry{}
	s.status.mu.Unlock()
	s.apiTokens.mu.Lock()
	s.apiTokens.rows = map[uuid.UUID]apiTokenEntry{}
	s.apiTokens.mu.Unlock()
	s.keys.mu.Lock()
	s.keys.byKID = nil
	s.keys.mu.Unlock()
}
