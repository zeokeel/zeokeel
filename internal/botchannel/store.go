package botchannel

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

//go:embed botchannel.sql
var sqlText string

var queries = sqlfile.ParseWith(sqlText, sqlfile.Options{StripComments: true, TrimSemicolon: true})

func q(name string) string {
	s, ok := queries[name]
	if !ok {
		panic("botchannel.sql 缺少 " + name)
	}
	return s
}

// PGStore 是租约（Leases）与状态查询在平台库上的实现。
type PGStore struct {
	db  store.Beginner
	now func() time.Time
}

// NewPGStore 创建 PGStore（db 为 zeokeel_runtime 连接池）。
func NewPGStore(db store.Beginner) *PGStore { return &PGStore{db: db, now: time.Now} }

func (s *PGStore) tx(ctx context.Context, readOnly bool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.db, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: readOnly}, fn)
}

// Claim 实现 Leases。
func (s *PGStore) Claim(ctx context.Context, ids []uuid.UUID, owner string, until time.Time) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("claim"), ids, owner, until, s.now())
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("认领机器人渠道: %w", err)
	}
	return out, nil
}

// Release 实现 Leases。
func (s *PGStore) Release(ctx context.Context, ids []uuid.UUID, owner string) error {
	err := s.tx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("release"), ids, owner)
		return err
	})
	if err != nil {
		return fmt.Errorf("释放机器人渠道: %w", err)
	}
	return nil
}

// ChannelStatus 是一个渠道的连接状态（管理端展示）。
type ChannelStatus struct {
	ID        uuid.UUID  `json:"id"`
	Kind      string     `json:"kind"`
	Enabled   bool       `json:"enabled"`
	Status    string     `json:"status"`
	LastError string     `json:"lastError"`
	StatusAt  *time.Time `json:"statusAt,omitempty"`
	// Running 表示有实例正在维持这个渠道的连接（租约未过期）。
	Running bool `json:"running"`
}

// Statuses 返回机器人的钉钉 / 飞书 / 企业微信渠道的连接状态。
func (s *PGStore) Statuses(ctx context.Context, botID uuid.UUID) ([]ChannelStatus, error) {
	out := []ChannelStatus{}
	err := s.tx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("statuses"), botID, s.now())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c ChannelStatus
			if err := rows.Scan(&c.ID, &c.Kind, &c.Enabled, &c.Status, &c.LastError, &c.StatusAt, &c.Running); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取机器人渠道状态: %w", err)
	}
	return out, nil
}
