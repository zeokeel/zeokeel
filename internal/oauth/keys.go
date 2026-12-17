package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/zeokeel/zeokeel/internal/store"
)

// keyCache 缓存 active 与 retiring 的签名密钥（按 created_at 倒序，第一个 active 为当前签名密钥）。
type keyCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	loadedAt time.Time
	keys     []*signingKey
	byKID    map[string]*signingKey
}

func (s *Server) loadKeys(ctx context.Context, force bool) ([]*signingKey, map[string]*signingKey, error) {
	s.keys.mu.Lock()
	defer s.keys.mu.Unlock()
	now := time.Now()
	if !force && s.keys.byKID != nil && now.Sub(s.keys.loadedAt) < s.keys.ttl {
		return s.keys.keys, s.keys.byKID, nil
	}
	var rows []store.SigningKey
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, q("list_signing_keys"))
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var k store.SigningKey
			var jwk []byte
			var created time.Time
			if err := r.Scan(&k.KID, &k.Alg, &k.PrivateKey, &jwk, &k.Status, &created); err != nil {
				return err
			}
			k.PublicJWK = jwk
			rows = append(rows, k)
		}
		return r.Err()
	})
	if err != nil {
		return nil, nil, fmt.Errorf("读取签名密钥: %w", err)
	}
	var keys []*signingKey
	byKID := map[string]*signingKey{}
	for _, row := range rows {
		k, err := openSigningKey(s.o.Keyring, row)
		if err != nil {
			// 无法解密的密钥不能用于签名或校验；记录后跳过，不影响其他密钥。
			s.o.Logger.ErrorContext(ctx, "签名密钥不可用", "kid", row.KID, "err", err)
			continue
		}
		keys = append(keys, k)
		byKID[k.kid] = k
	}
	s.keys.keys, s.keys.byKID, s.keys.loadedAt = keys, byKID, now
	return keys, byKID, nil
}

var errNoSigningKey = errors.New("没有可用的签名密钥")

// currentKey 返回最新的 active 密钥。
func (s *Server) currentKey(ctx context.Context) (*signingKey, error) {
	keys, _, err := s.loadKeys(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.status == KeyActive {
			return k, nil
		}
	}
	return nil, errNoSigningKey
}

// lookupKey 按 kid 查找校验密钥；未知 kid 时强制重新加载一次（其他实例可能已轮换）。
func (s *Server) lookupKey(ctx context.Context, kid string) *signingKey {
	_, byKID, err := s.loadKeys(ctx, false)
	if err == nil {
		if k := byKID[kid]; k != nil {
			return k
		}
	}
	s.keys.mu.Lock()
	recent := time.Since(s.keys.loadedAt) < time.Second
	s.keys.mu.Unlock()
	if recent {
		return nil
	}
	if _, byKID, err = s.loadKeys(ctx, true); err != nil {
		return nil
	}
	return byKID[kid]
}

// Keys 返回 JWKS（/oauth/jwks）：active 与 retiring 的公钥。
func (s *Server) Keys(ctx context.Context, _ *op.Request[struct{}]) (*op.Response, error) {
	keys, _, err := s.loadKeys(ctx, false)
	if err != nil {
		return nil, s.serverError(ctx, err)
	}
	set := struct {
		Keys []json.RawMessage `json:"keys"`
	}{Keys: []json.RawMessage{}}
	for _, k := range keys {
		set.Keys = append(set.Keys, k.jwk)
	}
	resp := op.NewResponse(set)
	resp.Header.Set("Cache-Control", "max-age=300")
	return resp, nil
}

// RotateSigningKey 立即轮换签名密钥：生成新的 active 密钥（私钥用 dekID 加密），原 active 密钥转为 retiring。
func (s *Server) RotateSigningKey(ctx context.Context, dekID string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, q("lock_signing_keys")); err != nil {
			return err
		}
		return s.rotate(ctx, tx, dekID)
	})
	if err != nil {
		return fmt.Errorf("轮换签名密钥: %w", err)
	}
	_, _, err = s.loadKeys(ctx, true)
	return err
}

func (s *Server) rotate(ctx context.Context, tx pgx.Tx, dekID string) error {
	k, err := GenerateSigningKey(s.o.Keyring, dekID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, q("demote_active_keys")); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, q("insert_signing_key"), k.KID, k.Alg, k.PrivateKey, []byte(k.PublicJWK), k.Status, s.now())
	return err
}

// MaintainSigningKeys 由定时任务调用（第 9.3.5 节）：最新 active 密钥满 90 天（或不存在）时轮换；
// 最近一次轮换满 24 小时后，把 retiring 密钥置为 retired。多实例并发调用时由表锁串行化。
func (s *Server) MaintainSigningKeys(ctx context.Context, dekID string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, q("lock_signing_keys")); err != nil {
			return err
		}
		now := s.now()
		var newest *time.Time
		if err := tx.QueryRow(ctx, q("newest_active_key")).Scan(&newest); err != nil {
			return err
		}
		if newest == nil || now.Sub(*newest) >= SigningKeyMaxAge {
			return s.rotate(ctx, tx, dekID)
		}
		if now.Sub(*newest) >= RetiringKeyTTL {
			_, err := tx.Exec(ctx, q("retire_keys"))
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("维护签名密钥: %w", err)
	}
	_, _, err = s.loadKeys(ctx, true)
	return err
}
