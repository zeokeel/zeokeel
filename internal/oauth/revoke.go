package oauth

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 以下函数在调用方的事务中执行（db 以 zeokeel_platform_rw 身份），NOTIFY 随提交送达（第 9.3.4 节）。
// 平台不维护 access token 吊销列表：已签发的 access token 最多 10 分钟内自然失效。

// RevokeUserGrants 吊销用户的全部授权码与刷新令牌（停用用户、组织同步删除用户时，第 9.2 节）。
func RevokeUserGrants(ctx context.Context, db store.DBTX, userID string, now time.Time) error {
	if _, err := db.Exec(ctx, q("revoke_user_grants"), userID, now); err != nil {
		return fmt.Errorf("吊销用户令牌: %w", err)
	}
	return store.NotifyEvent(ctx, db, store.Event{Type: store.EventAuthRevoked, User: userID})
}

// RevokeConsent 撤销用户对客户端在某资源上的授权，并吊销对应的刷新令牌（platform.consent.revoke）。
func RevokeConsent(ctx context.Context, db store.DBTX, userID, clientID, resource string, now time.Time) error {
	if _, err := db.Exec(ctx, q("revoke_consent"), userID, clientID, resource, now); err != nil {
		return fmt.Errorf("撤销授权: %w", err)
	}
	if _, err := db.Exec(ctx, q("revoke_consent_grants"), userID, clientID, resource, now); err != nil {
		return fmt.Errorf("吊销授权的令牌: %w", err)
	}
	return store.NotifyEvent(ctx, db, store.Event{Type: store.EventAuthRevoked, User: userID})
}

// RevokeClient 吊销客户端（platform.oauth.client.revoke）：status = revoked，吊销其全部令牌。
func RevokeClient(ctx context.Context, db store.DBTX, clientID string, now time.Time) error {
	if _, err := db.Exec(ctx, q("revoke_client"), clientID); err != nil {
		return fmt.Errorf("吊销客户端: %w", err)
	}
	if _, err := db.Exec(ctx, q("revoke_client_grants"), clientID, now); err != nil {
		return fmt.Errorf("吊销客户端令牌: %w", err)
	}
	return store.NotifyEvent(ctx, db, store.Event{Type: store.EventAuthRevoked, Client: clientID})
}

// SeedFirstPartyClient 写入内置第一方客户端 web-console（zeokeel init 通过 store.BootstrapOptions.Seed 调用）。
func SeedFirstPartyClient(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, q("insert_first_party_client"), FirstPartyClientID, "平台控制台", time.Now()); err != nil {
		return fmt.Errorf("写入第一方客户端: %w", err)
	}
	return nil
}
