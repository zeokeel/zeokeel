package sysdb

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/store"
)

// DiscardDraft 把当前草稿置为 discarded（草稿与发布版本完全相同时，第 5.17 节 draft.revert）。没有草稿时不做任何事。
func DiscardDraft(ctx context.Context, q store.DBTX, n store.AppNames, actor uuid.UUID, now time.Time) error {
	_, err := q.Exec(ctx, `UPDATE `+tbl(n, "dsl_version")+` SET status = 'discarded', updated_by = $1, updated_at = $2 WHERE status = 'draft'`, actor, now)
	if err != nil {
		return fmt.Errorf("丢弃草稿: %w", err)
	}
	return nil
}
