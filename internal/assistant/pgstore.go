package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// UsageKind 是每日 token 用量在 platform.quota_usage 中的 kind（用户为 system 用户，第 4.5.6 节）。
const UsageKind = "assistant_tokens"

// PGStore 是 Store 与 UsageCounter 的数据库实现：以 zeokeel_platform_rw 访问
// platform.assistant_conversation / assistant_message（第 4.5.8 节）与 platform.quota_usage。
type PGStore struct {
	db store.Beginner
}

var (
	_ Store              = (*PGStore)(nil)
	_ UsageCounter       = (*PGStore)(nil)
	_ AtomicUsageCounter = (*PGStore)(nil)
)

// AtomicUsageCounter 是 UsageCounter 的原子预占/结算扩展（Agent 运行时 H3：避免并发检查-累加竞态与故障放行）。
type AtomicUsageCounter interface {
	// ReserveTokens 在 limit>0 时原子预占 n（记入在途 reserved，不计入已用 used；ADR-197）：
	//   - 已结算用量 used >= limit：返回 contract.CodeBudgetExceeded（今日额度确实用完）；
	//   - used < limit 但 used + 在途预占 >= limit：返回可重试的 contract.CodeRateLimited（RetryAfterMs 很短，在途调用结算后即有余量）；
	//   - 否则预占成功（最后一次放行的调用最多超出自身用量，与预占前的口径一致）。
	ReserveTokens(ctx context.Context, day time.Time, limit, n int64) error
	// SettleTokens 释放预占 reserved 并计入实际 actual（reserved -= reserved、used += actual）。
	SettleTokens(ctx context.Context, day time.Time, reserved, actual int64) error
}

// NewPGStore 创建数据库存储；db 为运行时连接池（cmd/zeokeel 注入）。
func NewPGStore(db store.Beginner) *PGStore { return &PGStore{db: db} }

func (s *PGStore) tx(ctx context.Context, readOnly bool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.db, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: readOnly, StatementTimeout: 10 * time.Second}, fn)
}

const conversationCols = `id, app, user_id, title, clarify_rounds, created_at, updated_at`

func scanConversation(row pgx.Row) (*Conversation, error) {
	var c Conversation
	if err := row.Scan(&c.ID, &c.App, &c.UserID, &c.Title, &c.ClarifyRounds, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, nil
}

// GetConversation 实现 Store。
func (s *PGStore) GetConversation(ctx context.Context, id uuid.UUID) (*Conversation, error) {
	var c *Conversation
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanConversation(tx.QueryRow(ctx, `SELECT `+conversationCols+` FROM platform.assistant_conversation WHERE id = $1`, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取助手会话: %w", err)
	}
	return c, nil
}

// ListConversations 实现 Store。
func (s *PGStore) ListConversations(ctx context.Context, app string, userID uuid.UUID, limit int) ([]Conversation, error) {
	out := []Conversation{}
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+conversationCols+` FROM platform.assistant_conversation
WHERE user_id = $1 AND app = $2 ORDER BY updated_at DESC, id DESC LIMIT $3`, userID, app, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanConversation(rows)
			if err != nil {
				return err
			}
			out = append(out, *c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("列出助手会话: %w", err)
	}
	return out, nil
}

// DeleteConversation 实现 Store（消息由外键级联删除）。
func (s *PGStore) DeleteConversation(ctx context.Context, id uuid.UUID) error {
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.assistant_conversation WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("删除助手会话: %w", err)
	}
	return err
}

// Messages 实现 Store。
func (s *PGStore) Messages(ctx context.Context, id uuid.UUID) ([]StoredMessage, error) {
	var out []StoredMessage
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM platform.assistant_conversation WHERE id = $1`, id).Scan(&one); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT seq, role, content, result, created_at FROM platform.assistant_message
WHERE conversation_id = $1 ORDER BY seq`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m StoredMessage
			var content, result []byte
			if err := rows.Scan(&m.Seq, &m.Role, &content, &result, &m.CreatedAt); err != nil {
				return err
			}
			if err := json.Unmarshal(content, &m.Content); err != nil {
				return fmt.Errorf("解析消息 %d: %w", m.Seq, err)
			}
			if result != nil {
				m.Result = result
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取助手消息: %w", err)
	}
	return out, nil
}

const turnResultSQL = `SELECT m.result FROM platform.assistant_message m
JOIN platform.assistant_conversation c ON c.id = m.conversation_id
WHERE c.user_id = $1 AND c.app = $2 AND m.idempotency_key = $3 LIMIT 1`

// TurnResult 实现 Store。
func (s *PGStore) TurnResult(ctx context.Context, app string, userID uuid.UUID, key string) (json.RawMessage, bool, error) {
	var r []byte
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, turnResultSQL, userID, app, key).Scan(&r)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("读取助手幂等结果: %w", err)
	}
	return r, true, nil
}

// SaveTurn 实现 Store。同一会话的并发轮次由会话行锁（SELECT … FOR UPDATE）串行化；
// 同一用户、同一应用、同一幂等键的并发保存由事务级 advisory lock 串行化（新建会话时还没有会话行可锁）。
func (s *PGStore) SaveTurn(ctx context.Context, conv *Conversation, t Turn) error {
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		app, userID := conv.App, conv.UserID
		if !t.New {
			var n int
			err := tx.QueryRow(ctx, `SELECT app, user_id FROM platform.assistant_conversation WHERE id = $1 FOR UPDATE`, conv.ID).Scan(&app, &userID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT coalesce(max(seq), 0) FROM platform.assistant_message WHERE conversation_id = $1`, conv.ID).Scan(&n); err != nil {
				return err
			}
			if n != t.BaseSeq {
				return ErrConcurrentTurn
			}
		}
		if t.IdempotencyKey != "" {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
				"zeokeel.assistant:"+app+":"+userID.String()+":"+t.IdempotencyKey); err != nil {
				return err
			}
			var r []byte
			err := tx.QueryRow(ctx, turnResultSQL, userID, app, t.IdempotencyKey).Scan(&r)
			if err == nil {
				return ErrDuplicateTurn
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if t.New {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (`+conversationCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				conv.ID, conv.App, conv.UserID, conv.Title, t.ClarifyRounds, conv.CreatedAt, t.At); err != nil {
				return err
			}
		}
		rows := rowsOf(t)
		batch := &pgx.Batch{}
		for i, m := range rows {
			content, err := json.Marshal(m.Content)
			if err != nil {
				return fmt.Errorf("编码消息: %w", err)
			}
			var key *string
			var result []byte
			if i == len(rows)-1 {
				if t.IdempotencyKey != "" {
					key = &t.IdempotencyKey
				}
				if m.Result != nil {
					result = m.Result
				}
			}
			batch.Queue(`INSERT INTO platform.assistant_message (conversation_id, seq, role, content, idempotency_key, result, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, conv.ID, t.BaseSeq+i+1, m.Role, content, key, result, t.At)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		if !t.New {
			_, err := tx.Exec(ctx, `UPDATE platform.assistant_conversation SET clarify_rounds = $2, updated_at = $3 WHERE id = $1`,
				conv.ID, t.ClarifyRounds, t.At)
			return err
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConcurrentTurn) && !errors.Is(err, ErrDuplicateTurn) {
		return fmt.Errorf("保存助手会话: %w", err)
	}
	return err
}

// TokensUsed 实现 UsageCounter。
func (s *PGStore) TokensUsed(ctx context.Context, day time.Time) (int64, error) {
	var used int64
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(sum(used), 0) FROM platform.quota_usage WHERE user_id = $1 AND kind = $2 AND day = $3::date`,
			store.SystemUserID, UsageKind, day.Format(time.DateOnly)).Scan(&used)
	})
	if err != nil {
		return 0, fmt.Errorf("读取助手用量: %w", err)
	}
	return used, nil
}

// quotaInflightRetryAfter 是在途预占占满每日额度时建议的重试间隔（在途调用结算后即释放）。
const quotaInflightRetryAfter = 15 * time.Second

// ReserveTokens 实现 AtomicUsageCounter：单事务内「确保行存在 + 条件累加在途预占」，并发下不会同时通过检查（ADR-197）。
func (s *PGStore) ReserveTokens(ctx context.Context, day time.Time, limit, n int64) error {
	if n <= 0 {
		return nil
	}
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.quota_usage (user_id, kind, day, used) VALUES ($1, $2, $3::date, 0)
ON CONFLICT (user_id, kind, day) DO NOTHING`, store.SystemUserID, UsageKind, day.Format(time.DateOnly)); err != nil {
			return err
		}
		var used, reserved int64
		err := tx.QueryRow(ctx, `UPDATE platform.quota_usage SET reserved = reserved + $4
WHERE user_id = $1 AND kind = $2 AND day = $3::date AND ($5 <= 0 OR used + reserved < $5)
RETURNING used, reserved`, store.SystemUserID, UsageKind, day.Format(time.DateOnly), n, limit).Scan(&used, &reserved)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT used, reserved FROM platform.quota_usage WHERE user_id = $1 AND kind = $2 AND day = $3::date`,
			store.SystemUserID, UsageKind, day.Format(time.DateOnly)).Scan(&used, &reserved); err != nil {
			return err
		}
		if used >= limit {
			return contract.Errorf(contract.CodeBudgetExceeded, "今日模型 token 用量已达上限（%d），已拒绝本次调用", limit)
		}
		e := contract.Errorf(contract.CodeRateLimited, "同时进行的模型调用较多，今日剩余额度暂时被占满，请稍后重试")
		e.Retryable = true
		e.RetryAfterMs = quotaInflightRetryAfter.Milliseconds()
		return e
	})
	if err != nil {
		if ce := contract.AsError(err); ce != nil && (ce.Code == contract.CodeBudgetExceeded || ce.Code == contract.CodeRateLimited) {
			return err
		}
		return fmt.Errorf("预占助手用量: %w", err)
	}
	return nil
}

// SettleTokens 实现 AtomicUsageCounter：释放在途预占并计入实际用量（结算失败不静默回滚，由调用方决定失败关闭）。
// 进程在预占与结算之间崩溃时，遗留的在途预占只占用当天余量（按自然日分行，次日自然失效）。
func (s *PGStore) SettleTokens(ctx context.Context, day time.Time, reserved, actual int64) error {
	if reserved < 0 || actual < 0 {
		return fmt.Errorf("预占/实际用量不能为负")
	}
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.quota_usage (user_id, kind, day, used, reserved) VALUES ($1, $2, $3::date, $5, 0)
ON CONFLICT (user_id, kind, day) DO UPDATE
SET reserved = GREATEST(platform.quota_usage.reserved - $4, 0), used = platform.quota_usage.used + $5`,
			store.SystemUserID, UsageKind, day.Format(time.DateOnly), reserved, actual)
		return err
	})
	if err != nil {
		return fmt.Errorf("结算助手用量: %w", err)
	}
	return nil
}

// AddTokens 实现 UsageCounter。
func (s *PGStore) AddTokens(ctx context.Context, day time.Time, n int64) error {
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.quota_usage (user_id, kind, day, used) VALUES ($1, $2, $3::date, $4)
ON CONFLICT (user_id, kind, day) DO UPDATE SET used = platform.quota_usage.used + EXCLUDED.used`,
			store.SystemUserID, UsageKind, day.Format(time.DateOnly), n)
		return err
	})
	if err != nil {
		return fmt.Errorf("记录助手用量: %w", err)
	}
	return nil
}
