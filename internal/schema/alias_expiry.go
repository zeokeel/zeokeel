package schema

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 别名期满清理任务（第 6.5 节第 5 条、第 11.6 节：平台内置定时任务，每天 03:00）。
const (
	AliasExpiryJobKind  = "schema.alias_expiry"
	AliasExpiryJobQueue = "maintenance"
	// AliasExpiryReason 是清理写入的快照原因。
	AliasExpiryReason = "alias_expiry"
)

// AliasExpiryResult 是一次别名期满清理的结果。
type AliasExpiryResult struct {
	Removed    int   `json:"removed"`              // 去掉的别名数
	SnapshotNo int64 `json:"snapshotNo,omitempty"` // 新快照号（Removed > 0 时）
	Skipped    bool  `json:"skipped,omitempty"`    // 有迁移进行中，本次跳过
}

// ExpireAliases 去掉当前快照中已期满的表别名与列别名。别名只存在于快照元数据（不对应数据库对象），
// 因此不生成迁移：直接写入新快照（reason = alias_expiry，沿用当前 DSL 版本号）并发 snapshot_changed，
// 注册表据此重建、不再接受旧名。没有期满的别名时不写快照；有迁移进行中时跳过（下次再试）。
func (s *Service) ExpireAliases(ctx context.Context, key string) (*AliasExpiryResult, error) {
	out := &AliasExpiryResult{}
	err := s.owner(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if _, err := sysdb.LockState(ctx, tx, n); err != nil {
			return err
		}
		if openMigration(ctx, tx, n) != nil {
			out.Skipped = true
			return nil
		}
		st, m, err := currentModel(ctx, tx, n)
		if err != nil {
			return err
		}
		if out.Removed = m.DropExpiredAliases(s.d.Now()); out.Removed == 0 {
			return nil
		}
		if err := exec.WriteSnapshot(ctx, tx, n, key, st, m, AliasExpiryReason, nil, s.d.Now()); err != nil {
			return err
		}
		out.SnapshotNo = st.SnapshotNo + 1
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("清理应用 %s 的期满别名: %w", key, err)
	}
	return out, nil
}

// AliasExpiryPayload 是 schema.alias_expiry 任务的 payload。
type AliasExpiryPayload struct {
	App string `json:"app"`
}

// HandleAliasExpiryJob 是别名期满清理任务的处理器（cmd/zeokeel 的定时任务每天 03:00 为每个应用入队；
// 运维与测试可用 RunSystemTask 立即触发）。
func (s *Service) HandleAliasExpiryJob(ctx context.Context, payload []byte) error {
	var p AliasExpiryPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("解码 %s 任务参数: %w", AliasExpiryJobKind, err)
	}
	_, err := s.ExpireAliases(ctx, p.App)
	return err
}
