package federation

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 我的外部授权：访问令牌已过期且没有刷新令牌（无法自动续期）时标记 expired，界面显示 "已过期" 与 "重新授权"（第 12.11.5 节，ADR-236）。
func TestConnectionsMarksExpired(t *testing.T) {
	f, _, _, id, _ := oauthFixture(t)
	u := f.user()
	status := func() map[string]any {
		conns := f.mustCall(u, "platform.federation.connections", `{}`)
		for _, x := range conns["servers"].([]any) {
			if m := x.(map[string]any); m["id"] == id {
				return m
			}
		}
		t.Fatal("connections 应列出该服务")
		return nil
	}
	if m := status(); m["connected"] != false || m["expired"] != false {
		t.Fatalf("未授权：%v", m)
	}
	f.connect(u, id, "code-user")
	if m := status(); m["connected"] != true || m["expired"] != false {
		t.Fatalf("已授权：%v", m)
	}
	// 有刷新令牌时过期可以自动续期，不算过期。
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.fed_credential SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, u.UserID)
		return err
	})
	if m := status(); m["expired"] != false {
		t.Fatalf("可自动续期不算过期：%v", m)
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.fed_credential SET refresh_token = NULL WHERE user_id = $1`, u.UserID)
		return err
	})
	if m := status(); m["connected"] != true || m["expired"] != true {
		t.Fatalf("过期且无法续期：%v", m)
	}
}
