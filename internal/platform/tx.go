package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

func defaultHashPassword(p string) (string, error) { return crypto.HashPassword(p) }

// outcome 是写能力在事务内的结果。
type outcome struct {
	Value any // 返回给调用方的结果（按 outputSchema）
	// Ident 是保存到幂等行的标识性字段（第 10.7 节：不保存记录内容）；为空时使用 Value。
	Ident any
	// Summary 是审计的 result_summary；为空时使用 Ident。
	Summary any
	// AuditArgs 覆盖审计中的参数（已脱敏）；为空时使用脱敏后的调用参数。
	AuditArgs json.RawMessage
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func platformSession(c *contract.Call) store.Session {
	s := store.Session{RequestID: c.RequestID}
	if c.Principal != nil {
		s.UserID = c.Principal.UserID.String()
	}
	return s
}

// read 在只读平台事务中执行查询。
func (s *Service) read(ctx context.Context, c *contract.Call, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return mapDBError(store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: platformSession(c), ReadOnly: true}, fn))
}

// mutate 执行平台写能力（registry 第 ⑧ 步）：平台事务中先做幂等占位，再执行 fn，
// 同一事务写 platform.audit（第 10.8 节），提交前把幂等行置为 done 并保存标识性结果。
func (s *Service) mutate(ctx context.Context, c *contract.Call, fn func(ctx context.Context, tx pgx.Tx) (*outcome, error)) (*contract.Result, error) {
	start := s.d.Now()
	var res *contract.Result
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: platformSession(c)}, func(ctx context.Context, tx pgx.Tx) error {
		res = nil
		p := c.Principal
		if c.IdempotencyKey != "" {
			row, err := store.ScanIdemRow(tx.QueryRow(ctx, store.PlatformIdemPlaceholderSQL, p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, c.ArgsHash))
			if err != nil {
				return fmt.Errorf("幂等占位: %w", err)
			}
			replayed, err := store.HandleExistingIdem(c, row)
			if err != nil || replayed != nil {
				res = replayed
				return err
			}
		}
		out, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		ident := out.Ident
		if ident == nil {
			ident = out.Value
		}
		summary := out.Summary
		if summary == nil {
			summary = ident
		}
		args := out.AuditArgs
		if args == nil {
			args = store.AuditArgs(c)
		}
		if err := s.writeAudit(ctx, tx, c, auditOK, args, summary, int(s.d.Now().Sub(start).Milliseconds())); err != nil {
			return err
		}
		if c.IdempotencyKey != "" {
			if err := store.MarkIdemDone(ctx, tx, c, ident); err != nil {
				return err
			}
		}
		res = &contract.Result{Value: out.Value}
		return nil
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	return res, nil
}

// idempotencyDone 报告该调用的幂等键是否已有完成的结果（供需要在事务外先做外部操作的能力判断是否直接回放）。
func (s *Service) idempotencyDone(ctx context.Context, c *contract.Call) (bool, error) {
	var done bool
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.idempotency
WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4 AND status = 'done')`,
			c.Principal.UserID, c.Principal.ClientID, c.CapabilityID, c.IdempotencyKey).Scan(&done)
	})
	if err != nil {
		return false, fmt.Errorf("读取幂等记录: %w", err)
	}
	return done, nil
}

// auditOK 是成功调用的审计结果（第 10.8 节：审计只记成功调用，失败只进 call_log）。
const auditOK = "ok"

func (s *Service) writeAudit(ctx context.Context, tx pgx.Tx, c *contract.Call, outcome string, args json.RawMessage, summary any, durationMS int) error {
	sum, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("编码审计摘要: %w", err)
	}
	var user *uuid.UUID
	var client, channel *string
	if p := c.Principal; p != nil {
		user = &p.UserID
		if p.ClientID != "" { // 平台内部写入（如组织同步，system 用户）没有客户端与通道
			client = &p.ClientID
		}
		if p.Channel != "" {
			ch := string(p.Channel)
			channel = &ch
		}
	}
	trace := c.RequestID
	// 接入平台审计哈希链（第 10.8.1 节）。
	if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
		ID: s.d.NewID(), At: s.d.Now(), UserID: user, ClientID: client, Channel: channel, CapabilityID: c.CapabilityID,
		Outcome: outcome, Args: args, ResultSummary: sum, TraceID: &trace, DurationMS: &durationMS,
	}); err != nil {
		return fmt.Errorf("写平台审计: %w", err)
	}
	return nil
}

// SealedArgPrefix 是 registry 在待确认记录中加密保存的一次性输入的前缀（contract.SealedArgPrefix）；确认页显示为 "***"。
// 包内保留同名常量作为别名，避免改动本包既有引用（confirmations.go / agent_wechat_confirm.go / 测试）。
var SealedArgPrefix = contract.SealedArgPrefix

// uniqueFields 把唯一约束映射为输入字段。
// bounded: 只读常量表，初始化后不再写入。
var uniqueFields = map[string]string{
	"ux_user_username": "username",
	"ux_user_email":    "email",
	"app_key_key":      "key",
}

// mapDBError 把常见的数据库约束错误映射为对外错误；其他错误原样返回（registry 映射为 internal）。
func mapDBError(err error) error { return store.MapDBError(err, uniqueFields) }

func decodeArgs(c *contract.Call, v any) error {
	if err := json.Unmarshal(c.Args, v); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	return nil
}
