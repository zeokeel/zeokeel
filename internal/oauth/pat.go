package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 长期令牌：个人访问令牌（zkp_）与服务账号密钥（zks_）（第 9.9 节，ADR-080）。

// 设置键（第 15.1.2 节）。
const (
	SettingAPITokenEnabled  = "api_token.enabled"   // 默认 true：false 时全部长期令牌失效
	SettingAPITokenAllowMCP = "api_token.allow_mcp" // 默认 true：长期令牌可用于 MCP 端点
)

// APITokenTouchInterval 是 last_used_at / last_used_ip 的最短更新间隔。
const APITokenTouchInterval = 5 * time.Minute

// PATClientPrefix 是个人访问令牌的 ClientID 前缀（"pat:<令牌 ID>"）；吊销任一长期令牌时以
// auth_revoked {client: "pat:<令牌 ID>"} 通知各实例清除缓存。
const PATClientPrefix = "pat:"

// apiTokenRow 是 platform.api_token 中校验需要的列（缓存 ≤ 60 秒）。
type apiTokenRow struct {
	found     bool
	kind      string
	userID    uuid.UUID
	clientID  string
	hash      string
	scopes    []string
	expiresAt time.Time
	revoked   bool
	createdAt time.Time
}

type apiTokenEntry struct {
	row apiTokenRow
	at  time.Time
}

// apiTokenCache 缓存令牌行与 last_used 的节流时间。
type apiTokenCache struct {
	mu      sync.Mutex
	rows    map[uuid.UUID]apiTokenEntry
	touched map[uuid.UUID]time.Time
}

// verifyAPIToken 校验长期令牌：按 ID 取行 → 常量时间比较哈希 → 未吊销、未过期、类型与前缀一致 → 用户 active，
// 服务密钥另要求客户端 active。资源不是开放 API（即 MCP 端点）时还要求 api_token.allow_mcp。
func (s *Server) verifyAPIToken(ctx context.Context, token, resource string) (*contract.Principal, error) {
	prefix, id, ok := crypto.ParseAPIToken(token)
	if !ok {
		return nil, unauthenticated("令牌无效")
	}
	if on, err := s.cachedSetting(ctx, SettingAPITokenEnabled); err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "读取令牌设置失败")
	} else if !on {
		return nil, unauthenticated("长期令牌已停用")
	}
	if ep, ok := s.res.Parse(resource); !ok || !ep.API {
		on, err := s.cachedSetting(ctx, SettingAPITokenAllowMCP)
		if err != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "读取令牌设置失败")
		}
		if !on {
			return nil, unauthenticated("长期令牌不能用于 MCP 端点")
		}
	}
	row, err := s.apiTokenRow(ctx, id)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "读取令牌失败")
	}
	now := s.now()
	wantKind := "personal"
	if prefix == crypto.APITokenService {
		wantKind = "service"
	}
	if !row.found || !crypto.APITokenHashEqual(row.hash, crypto.HashAPIToken(token)) || row.kind != wantKind {
		return nil, unauthenticated("令牌无效")
	}
	if row.revoked {
		return nil, unauthenticated("令牌已吊销")
	}
	if !row.expiresAt.After(now) {
		return nil, unauthenticated("令牌已过期")
	}
	if ok, err := s.userActive(ctx, row.userID); err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "校验用户状态失败")
	} else if !ok {
		return nil, unauthenticated("用户不可用")
	}
	clientID := PATClientPrefix + id.String()
	if row.kind == "service" {
		clientID = row.clientID
		if ok, err := s.clientActive(ctx, clientID); err != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "校验客户端状态失败")
		} else if !ok {
			return nil, unauthenticated("客户端已吊销")
		}
	}
	s.touchAPIToken(ctx, id, now)
	return &contract.Principal{
		UserID:   row.userID,
		ClientID: clientID,
		Scopes:   append([]string(nil), row.scopes...),
		Channel:  contract.ChannelAPI,
		AuthTime: row.createdAt,
	}, nil
}

func (s *Server) apiTokenRow(ctx context.Context, id uuid.UUID) (apiTokenRow, error) {
	now := s.now()
	s.apiTokens.mu.Lock()
	e, hit := s.apiTokens.rows[id]
	s.apiTokens.mu.Unlock()
	if hit && now.Sub(e.at) < StatusCacheTTL {
		return e.row, nil
	}
	var r apiTokenRow
	err := store.InTx(ctx, s.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, q("api_token_get"), id).Scan(&r.kind, &r.userID, &r.clientID, &r.hash, &r.scopes, &r.expiresAt, &r.revoked, &r.createdAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		r.found = err == nil
		return err
	})
	if err != nil {
		return apiTokenRow{}, err
	}
	s.apiTokens.mu.Lock()
	s.apiTokens.rows[id] = apiTokenEntry{row: r, at: now}
	s.apiTokens.mu.Unlock()
	return r, nil
}

// touchAPIToken 异步更新 last_used_at / last_used_ip，每个令牌每 5 分钟最多一次（进程内节流）。
func (s *Server) touchAPIToken(ctx context.Context, id uuid.UUID, now time.Time) {
	s.apiTokens.mu.Lock()
	last, ok := s.apiTokens.touched[id]
	if ok && now.Sub(last) < APITokenTouchInterval {
		s.apiTokens.mu.Unlock()
		return
	}
	s.apiTokens.touched[id] = now
	s.apiTokens.mu.Unlock()
	ip := registry.RequestInfoFrom(ctx).IP
	run.Go(context.WithoutCancel(ctx), "api_token.touch", func(ctx context.Context) error {
		return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q("api_token_touch"), id, now, ip)
			return err
		})
	}, func(_ string, err error) {
		s.o.Logger.Warn("更新令牌最近使用时间失败", "token", id, "err", err)
	})
}

// cachedSetting 读取布尔设置（缺省 true），与状态缓存同样缓存 ≤ 60 秒。
func (s *Server) cachedSetting(ctx context.Context, key string) (bool, error) {
	return s.cachedStatus(ctx, "s:"+key, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		var raw []byte
		err := tx.QueryRow(ctx, q("setting_get"), key).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		var on bool
		if json.Unmarshal(raw, &on) != nil {
			return true, nil // 非布尔值按默认处理（设置能力已校验类型）
		}
		return on, nil
	})
}

func (s *Server) userActive(ctx context.Context, uid uuid.UUID) (bool, error) {
	return s.cachedStatus(ctx, "u:"+uid.String(), func(ctx context.Context, tx pgx.Tx) (bool, error) {
		var status string
		var service bool
		err := tx.QueryRow(ctx, q("user_status"), uid).Scan(&status, &service)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return status == "active", err
	})
}

func (s *Server) clientActive(ctx context.Context, clientID string) (bool, error) {
	return s.cachedStatus(ctx, "c:"+clientID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		var status string
		err := tx.QueryRow(ctx, q("client_status"), clientID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return status == "active", err
	})
}
