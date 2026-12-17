package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 本文件实现 registry.ConfirmStore 需要的存储（第 10.6.3 节第 1 步、第 10.7 节）。
// platform 不能 import registry（第 3.3 节），因此使用与 registry 同构的本地类型，
// 由 cmd/zeokeel 的适配器逐字段转换（registry.PendingConfirmation ↔ PendingConfirmation 等）。

// ConfirmationStatus 是 platform.pending_confirmation.status（第 4.5.5 节）。
type ConfirmationStatus string

const (
	ConfirmationPending  ConfirmationStatus = "pending"
	ConfirmationApproved ConfirmationStatus = "approved"
	ConfirmationExecuted ConfirmationStatus = "executed"
	ConfirmationFailed   ConfirmationStatus = "failed"
	ConfirmationRejected ConfirmationStatus = "rejected"
	ConfirmationExpired  ConfirmationStatus = "expired"
)

// PendingConfirmation 对应 platform.pending_confirmation 的一行，字段与 registry.PendingConfirmation 一一对应。
type PendingConfirmation struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	ClientID string
	Scopes   []string
	Channel  contract.Channel
	Env      contract.Env // v2：冻结的环境（第 6.20.3 节）
	// AllowedCaps / AgentOrigin：仅 ChannelAgent 使用；冻结后确认/审批执行仍须通过 ①′ allowedCaps 与来源判定。
	AllowedCaps    []string
	AgentOrigin    string
	CapabilityID   string
	Args           json.RawMessage // 冻结参数（归一化参数，带 idempotency_key 时包含它）
	ArgsHash       string
	SnapshotNo     int64 // 平台能力为 0（存储为 NULL）
	Preview        string
	Risk           contract.Risk
	Status         ConfirmationStatus
	RequiresReauth bool
	CreatedAt      time.Time
	ExpiresAt      time.Time
	DecidedAt      *time.Time
	// Result：executed 时为执行结果的标识性字段；failed 时为 {"code","message"}。
	Result json.RawMessage
	// Kind：single（默认）/ batch（批量确认，ADR-387）；DecidedVia：ui / wechat / rule（ADR-389）；
	// ItemResults：批量确认的逐项结果。三者只读，由 CreateBatchConfirmation 与决定流程写入。
	Kind        string
	DecidedVia  string
	ItemResults json.RawMessage
}

// IdempotencyStatus 是幂等行状态（第 10.7 节）。
type IdempotencyStatus string

const (
	IdempotencyConfirming IdempotencyStatus = "confirming"
	IdempotencyPending    IdempotencyStatus = "pending"
	IdempotencyDone       IdempotencyStatus = "done"
)

// IdempotencyKey 是幂等表主键。
type IdempotencyKey struct {
	PrincipalID  uuid.UUID
	ClientID     string
	CapabilityID string
	Key          string
}

// IdempotencyRow 是幂等表的一行（platform.idempotency 或 app_<key>_sys.idempotency）。
type IdempotencyRow struct {
	IdempotencyKey
	ArgsHash       string
	Status         IdempotencyStatus
	ConfirmationID *uuid.UUID
	Result         json.RawMessage
}

func parseRisk(s string) contract.Risk {
	for _, r := range []contract.Risk{contract.RiskLow, contract.RiskMedium, contract.RiskHigh, contract.RiskCritical} {
		if r.String() == s {
			return r
		}
	}
	return 0
}

func (s *Service) platformWrite(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, fn)
}

func (s *Service) platformRead(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, fn)
}

// CreateConfirmation 在平台事务中插入 pending_confirmation。
func (s *Service) CreateConfirmation(ctx context.Context, c *PendingConfirmation) error {
	var snapshot *int64
	if c.SnapshotNo != 0 {
		snapshot = &c.SnapshotNo
	}
	var preview []byte
	if c.Preview != "" {
		preview, _ = json.Marshal(c.Preview)
	}
	scopes := c.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	var capsArg any
	if c.AllowedCaps != nil {
		b, err := json.Marshal(c.AllowedCaps)
		if err != nil {
			return fmt.Errorf("编码 allowedCaps: %w", err)
		}
		capsArg = string(b)
	}
	var originArg any
	if c.AgentOrigin != "" {
		originArg = c.AgentOrigin
	}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.pending_confirmation
(id, user_id, client_id, scopes, channel, capability_id, args, args_hash, snapshot_no, preview, risk, status, requires_reauth, created_at, expires_at, env, allowed_caps, agent_origin)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17::jsonb, $18)`,
			c.ID, c.UserID, c.ClientID, scopes, string(c.Channel), c.CapabilityID, []byte(c.Args), c.ArgsHash, snapshot, preview,
			c.Risk.String(), string(c.Status), c.RequiresReauth, c.CreatedAt, c.ExpiresAt, c.Env.String(), capsArg, originArg)
		return err
	})
	if err != nil {
		return fmt.Errorf("创建确认: %w", err)
	}
	return nil
}

const confirmationCols = `id, user_id, client_id, scopes, channel, capability_id, args, args_hash, snapshot_no, preview #>> '{}', risk, status,
       requires_reauth, created_at, expires_at, decided_at, result, env, allowed_caps, agent_origin, kind, coalesce(decided_via, ''), item_results`

func scanConfirmation(row pgx.Row) (*PendingConfirmation, error) {
	var c PendingConfirmation
	var channel, risk, status, env string
	var snapshot *int64
	var preview *string
	var args, caps, res []byte
	var agentOrigin *string
	var items []byte
	if err := row.Scan(&c.ID, &c.UserID, &c.ClientID, &c.Scopes, &channel, &c.CapabilityID, &args, &c.ArgsHash, &snapshot, &preview,
		&risk, &status, &c.RequiresReauth, &c.CreatedAt, &c.ExpiresAt, &c.DecidedAt, &res, &env, &caps, &agentOrigin,
		&c.Kind, &c.DecidedVia, &items); err != nil {
		return nil, err
	}
	if len(items) > 0 {
		c.ItemResults = items
	}
	if len(caps) > 0 && string(caps) != "null" {
		if err := json.Unmarshal(caps, &c.AllowedCaps); err != nil {
			return nil, fmt.Errorf("解析确认 allowed_caps: %w", err)
		}
	}
	if agentOrigin != nil {
		c.AgentOrigin = *agentOrigin
	}
	c.Env, _ = contract.ParseEnv(env)
	c.Channel, c.Risk, c.Status = contract.Channel(channel), parseRisk(risk), ConfirmationStatus(status)
	c.Args = args
	if snapshot != nil {
		c.SnapshotNo = *snapshot
	}
	if preview != nil {
		c.Preview = *preview
	}
	if res != nil {
		c.Result = res
	}
	return &c, nil
}

func getConfirmation(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*PendingConfirmation, error) {
	q := `SELECT ` + confirmationCols + ` FROM platform.pending_confirmation WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	c, err := scanConfirmation(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// GetConfirmation 读取确认；不存在时返回 (nil, nil)。
func (s *Service) GetConfirmation(ctx context.Context, id uuid.UUID) (*PendingConfirmation, error) {
	var c *PendingConfirmation
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = getConfirmation(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取确认 %s: %w", id, err)
	}
	return c, nil
}

// ExpireConfirmation 把仍为 pending 的确认置为 expired。
func (s *Service) ExpireConfirmation(ctx context.Context, id uuid.UUID) error {
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.pending_confirmation SET status = 'expired' WHERE id = $1 AND status = 'pending'`, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("置确认 %s 为 expired: %w", id, err)
	}
	return nil
}

// idemTx 在幂等表所在的事务中执行：app 为空时为平台事务（platform.idempotency），
// 否则为 zeokeel_app_<key>_rw 事务（app_<key>_sys.idempotency，第 4.2.3 节）。fn 收到带 schema 的表名。
func (s *Service) idemTx(ctx context.Context, app string, user uuid.UUID, readOnly bool, fn func(ctx context.Context, tx pgx.Tx, table string) error) error {
	if app == "" {
		opts := store.TxOptions{Role: store.RolePlatformRW, ReadOnly: readOnly, Session: store.Session{UserID: user.String()}}
		return store.InTx(ctx, s.d.DB, opts, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, "platform.idempotency") })
	}
	names, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	opts := store.TxOptions{Role: names.RWRole, ReadOnly: readOnly, Session: store.Session{UserID: user.String(), RoleIDs: []string{}, DeptIDs: []string{}}}
	table := pgx.Identifier{names.SysSchema, "idempotency"}.Sanitize()
	return store.InTx(ctx, s.d.DB, opts, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, table) })
}

const idemCols = `principal_id, client_id, capability_id, key, args_hash, status, confirmation_id, result`

func scanIdem(row pgx.Row) (*IdempotencyRow, error) {
	var r IdempotencyRow
	var status string
	var res []byte
	if err := row.Scan(&r.PrincipalID, &r.ClientID, &r.CapabilityID, &r.Key, &r.ArgsHash, &status, &r.ConfirmationID, &res); err != nil {
		return nil, err
	}
	r.Status = IdempotencyStatus(status)
	if res != nil {
		r.Result = res
	}
	return &r, nil
}

func selectIdem(ctx context.Context, tx pgx.Tx, table string, k IdempotencyKey) (*IdempotencyRow, error) {
	r, err := scanIdem(tx.QueryRow(ctx, `SELECT `+idemCols+` FROM `+table+`
WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4`, k.PrincipalID, k.ClientID, k.CapabilityID, k.Key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// GetIdempotency 读取幂等行；不存在时返回 (nil, nil)。
func (s *Service) GetIdempotency(ctx context.Context, app string, k IdempotencyKey) (*IdempotencyRow, error) {
	var r *IdempotencyRow
	err := s.idemTx(ctx, app, k.PrincipalID, true, func(ctx context.Context, tx pgx.Tx, table string) error {
		var err error
		r, err = selectIdem(ctx, tx, table, k)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取幂等行: %w", err)
	}
	return r, nil
}

// InsertConfirmingIdempotency 以 INSERT … ON CONFLICT DO NOTHING 写入 status = confirming 的行；
// 插入成功返回 (nil, nil)，已有行时返回已有行（第 10.6.3 节第 1.3 步）。
func (s *Service) InsertConfirmingIdempotency(ctx context.Context, app string, row IdempotencyRow) (*IdempotencyRow, error) {
	var existing *IdempotencyRow
	err := s.idemTx(ctx, app, row.PrincipalID, false, func(ctx context.Context, tx pgx.Tx, table string) error {
		tag, err := tx.Exec(ctx, `INSERT INTO `+table+` (principal_id, client_id, capability_id, key, args_hash, status, confirmation_id, created_at)
VALUES ($1, $2, $3, $4, $5, 'confirming', $6, now()) ON CONFLICT (principal_id, client_id, capability_id, key) DO NOTHING`,
			row.PrincipalID, row.ClientID, row.CapabilityID, row.Key, row.ArgsHash, row.ConfirmationID)
		if err != nil || tag.RowsAffected() == 1 {
			return err
		}
		existing, err = selectIdem(ctx, tx, table, row.IdempotencyKey)
		if err == nil && existing == nil { // 并发删除：按冲突处理，由调用方重试
			return errors.New("幂等行已被并发删除")
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("写入 confirming 幂等行: %w", err)
	}
	return existing, nil
}

// DeleteIdempotency 删除仍为 confirming 且 confirmation_id 等于给定值的幂等行。
func (s *Service) DeleteIdempotency(ctx context.Context, app string, k IdempotencyKey, confirmationID uuid.UUID) error {
	err := s.idemTx(ctx, app, k.PrincipalID, false, func(ctx context.Context, tx pgx.Tx, table string) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+table+`
WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4 AND status = 'confirming' AND confirmation_id = $5`,
			k.PrincipalID, k.ClientID, k.CapabilityID, k.Key, confirmationID)
		return err
	})
	if err != nil {
		return fmt.Errorf("删除幂等行: %w", err)
	}
	return nil
}

// appOfCapability 返回应用能力所属的应用 key；平台能力返回空。
func appOfCapability(id string) string {
	if strings.HasPrefix(id, "platform.") {
		return ""
	}
	app, _, _ := strings.Cut(id, ".")
	return app
}

// ConfirmationOutcome 把确认记录的结果转换为调用结果（mcpserver 的 MRTR 重试与 confirmation.get 使用）：
// executed → (*Result, nil)；failed → (nil, *Error)；其他状态返回 (nil, nil)。
func ConfirmationOutcome(c *PendingConfirmation) (*contract.Result, *contract.Error) {
	switch c.Status {
	case ConfirmationExecuted:
		var v any
		if len(c.Result) > 0 {
			_ = json.Unmarshal(c.Result, &v)
		}
		return &contract.Result{Value: v, Text: contract.ReplayText, Replayed: true}, nil
	case ConfirmationFailed:
		e := &contract.Error{Code: contract.CodeInternal, Message: "执行失败"}
		if len(c.Result) > 0 {
			_ = json.Unmarshal(c.Result, e)
		}
		return nil, e
	}
	return nil, nil
}

// EffectiveStatus 返回读取时判定的状态：pending 且已过有效期视为 expired（第 4.5.5 节）。
func (c *PendingConfirmation) EffectiveStatus(now time.Time) ConfirmationStatus {
	if c.Status == ConfirmationPending && !now.Before(c.ExpiresAt) {
		return ConfirmationExpired
	}
	return c.Status
}
