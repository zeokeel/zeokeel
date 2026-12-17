package exec

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
)

// BlindIndexer 解密加密字段的密文并返回盲索引（第 5.5.10 节）；值为空时返回 nil。
type BlindIndexer interface {
	BlindIndex(ctx context.Context, app, fieldID, ciphertext string) ([]byte, error)
}

type cipherRow struct {
	ID         uuid.UUID
	Ciphertext string
}

// backfillBlindIndex 执行 backfill_bidx：按主键 keyset 分页取盲索引为空、密文非空的行，解密重算后写回。
// 新实例写入的行自带盲索引，一轮扫描即可；解密失败的行记日志后跳过（与读取时解密失败返回 null 一致）。
func (r *run) backfillBlindIndex(ctx context.Context, s sysdb.Step, ps plan.Step) error {
	prog := parseProgress(s.Progress)
	if prog.Done {
		return nil
	}
	if r.e.BlindIndexer == nil {
		return errors.New("未配置盲索引重算器（BlindIndexer），无法回填加密字段的盲索引")
	}
	skipped := 0
	for !prog.Done {
		next := prog
		err := r.batchTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			next = prog
			if err := r.withTotal(ctx, tx, ps.Table, &next); err != nil {
				return err
			}
			cursor := uuid.Nil
			if prog.Cursor != "" {
				cursor = uuid.MustParse(prog.Cursor)
			}
			rows, err := tx.Query(ctx, s.Statements[0], cursor, r.batchSize())
			if err != nil {
				return err
			}
			batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[cipherRow])
			if err != nil {
				return err
			}
			if len(batch) == 0 {
				next.Done = true
				return r.saveProgress(ctx, tx, s.Seq, next)
			}
			for _, row := range batch {
				bi, err := r.e.BlindIndexer.BlindIndex(ctx, r.key, ps.FieldID, row.Ciphertext)
				if err != nil {
					slog.ErrorContext(ctx, "回填盲索引：解密失败，跳过", "app", r.key, "table", ps.Table, "id", row.ID, "error", err)
					continue
				}
				tag, err := tx.Exec(ctx, s.Statements[1], row.ID, bi, row.Ciphertext)
				if err != nil {
					return err
				}
				next.Rows += tag.RowsAffected()
			}
			next.Cursor = batch[len(batch)-1].ID.String()
			return r.saveProgress(ctx, tx, s.Seq, next)
		})
		switch {
		case isBatchTimeout(err) && skipped < maxSkippedBatches:
			skipped++
		case err != nil:
			return err
		default:
			prog, skipped = next, 0
			if err := r.e.fp("batch", s.Seq); err != nil {
				return err
			}
		}
		if !prog.Done {
			if err := r.sleep(ctx, r.e.BackfillSleep); err != nil {
				return err
			}
		}
	}
	return nil
}
