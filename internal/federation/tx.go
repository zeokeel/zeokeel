package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func session(c *contract.Call) store.Session {
	s := store.Session{RequestID: c.RequestID}
	if c.Principal != nil {
		s.UserID = c.Principal.UserID.String()
	}
	return s
}

func (s *Service) inTx(ctx context.Context, c *contract.Call, readOnly bool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return mapDBError(store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: session(c), ReadOnly: readOnly}, fn))
}

// outcome 是管理类写能力在事务内的结果。
type outcome struct {
	Value any
	// Changed 表示外部能力集变化：提交前 NOTIFY cache_invalidate，提交后调用 OnChange。
	Changed bool
}

// placeholder 写入或锁定平台库幂等行；返回非 nil 结果表示应直接返回（重放）。
// 占位 SQL、行解释与重放提示统一由 internal/store 提供（与 platform 共用，第 10.7 节）。
func placeholder(ctx context.Context, tx pgx.Tx, c *contract.Call) (*contract.Result, error) {
	p := c.Principal
	row, err := store.ScanIdemRow(tx.QueryRow(ctx, store.PlatformIdemPlaceholderSQL, p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, c.ArgsHash))
	if err != nil {
		return nil, fmt.Errorf("幂等占位: %w", err)
	}
	return store.HandleExistingIdem(c, row)
}

// mutate 执行管理类写能力：幂等占位、fn、平台审计、幂等行 done 在同一事务（规格第 10.7、10.8 节）。
func (s *Service) mutate(ctx context.Context, c *contract.Call, fn func(ctx context.Context, tx pgx.Tx) (*outcome, error)) (*contract.Result, error) {
	start := s.d.Now()
	var res *contract.Result
	changed := false
	err := s.inTx(ctx, c, false, func(ctx context.Context, tx pgx.Tx) error {
		res, changed = nil, false
		if c.IdempotencyKey != "" {
			replayed, err := placeholder(ctx, tx, c)
			if err != nil || replayed != nil {
				res = replayed
				return err
			}
		}
		out, err := fn(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.writeAudit(ctx, tx, c, out.Value, start); err != nil {
			return err
		}
		if c.IdempotencyKey != "" {
			if err := store.MarkIdemDone(ctx, tx, c, out.Value); err != nil {
				return err
			}
		}
		if out.Changed {
			if err := notifyChanged(ctx, tx); err != nil {
				return err
			}
		}
		changed = out.Changed
		res = &contract.Result{Value: out.Value}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.changed()
	}
	return res, nil
}

// notifyChanged 通知各实例重新读取外部能力（规格第 4.3 节 cache_invalidate）。
func notifyChanged(ctx context.Context, tx pgx.Tx) error {
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventCacheInvalidate, Cache: "federation"})
}

func (s *Service) writeAudit(ctx context.Context, tx pgx.Tx, c *contract.Call, summary any, start time.Time) error {
	sum, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("编码审计摘要: %w", err)
	}
	var user *uuid.UUID
	var client, channel *string
	if p := c.Principal; p != nil {
		user, client = &p.UserID, &p.ClientID
		ch := string(p.Channel)
		channel = &ch
	}
	dur := s.d.Now().Sub(start).Milliseconds()
	d, trace := int(dur), c.RequestID
	// 接入平台审计哈希链（第 10.8.1 节）。
	if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{ID: s.d.NewID(), At: s.d.Now(), UserID: user,
		ClientID: client, Channel: channel, CapabilityID: c.CapabilityID, Outcome: "ok", Args: store.AuditArgs(c), ResultSummary: sum,
		TraceID: &trace, DurationMS: &d}); err != nil {
		return fmt.Errorf("写平台审计: %w", err)
	}
	return nil
}

// mapDBError 映射常见约束错误（统一实现见 internal/store.MapDBError；本包仅保留唯一约束映射表）。
func mapDBError(err error) error {
	return store.MapDBError(err, map[string]string{"fed_server_prefix_key": "prefix"})
}

// 字段错误 reason（第 5 章规则错误码）。
const (
	reasonInvalid   = "FieldValueInvalid"
	reasonRequired  = "FieldValueRequired"
	reasonDuplicate = "FieldValueDuplicate"
	reasonNotFound  = "FieldValueNotFound"
)

func validation(field, reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}

func notFound(what string) *contract.Error {
	return contract.Errorf(contract.CodeNotFound, "%s不存在", what)
}

func decodeArgs(c *contract.Call, v any) error {
	if err := json.Unmarshal(c.Args, v); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	return nil
}
