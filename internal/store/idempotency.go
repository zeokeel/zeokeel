package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// PlatformIdemPlaceholderSQL 是平台库幂等占位语句（第 10.7 节）：设置角色与会话变量之后的第一条业务语句，
// ON CONFLICT … DO SELECT FOR UPDATE；返回 status / args_hash / confirmation_id / result / inserted。
// platform（含应用密钥、确认等走平台库的写路径）与 federation 共用同一份 SQL。
const PlatformIdemPlaceholderSQL = `INSERT INTO platform.idempotency AS i
       (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ($1, $2, $3, $4, $5, 'pending', now())
ON CONFLICT (principal_id, client_id, capability_id, key) DO SELECT FOR UPDATE
RETURNING i.status, i.args_hash, i.confirmation_id, i.result, (old.key IS NULL) AS inserted`

// PlatformIdemDoneSQL 把平台库幂等行置为 done 并保存标识性结果（第 10.7 节：不保存记录内容）。
const PlatformIdemDoneSQL = `UPDATE platform.idempotency SET status = 'done', result = $5
WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4`

// IdemRow 是幂等占位语句返回的行；平台库（platform.idempotency）与各应用系统库（<key>_sys.idempotency）同构。
type IdemRow struct {
	Status         string
	ArgsHash       string
	ConfirmationID *uuid.UUID
	Result         []byte
	Inserted       bool
}

// ScanIdemRow 扫描一次幂等占位查询的结果（列顺序：status, args_hash, confirmation_id, result, inserted）。
func ScanIdemRow(row pgx.Row) (IdemRow, error) {
	var r IdemRow
	err := row.Scan(&r.Status, &r.ArgsHash, &r.ConfirmationID, &r.Result, &r.Inserted)
	return r, err
}

// HandleExistingIdem 处理幂等占位的返回行（第 10.7 节）：
//   - 新插入（Inserted）或 confirming 且确认 ID 匹配：返回 (nil, nil) 表示继续执行；
//   - done：返回保存结果的幂等重放（Text = contract.ReplayText，Replayed = true）；
//   - 参数不同：invalid_input；confirming 不匹配：confirmation_required；pending：conflict 且可重试。
func HandleExistingIdem(c *contract.Call, r IdemRow) (*contract.Result, error) {
	if r.Inserted {
		return nil, nil
	}
	if r.ArgsHash != c.ArgsHash {
		return nil, contract.Errorf(contract.CodeInvalidInput, "相同的 idempotency_key 用于不同参数")
	}
	switch r.Status {
	case "done":
		var v any
		if len(r.Result) > 0 {
			if err := json.Unmarshal(r.Result, &v); err != nil {
				return nil, fmt.Errorf("解析保存的结果: %w", err)
			}
		}
		return &contract.Result{Value: v, Text: contract.ReplayText, Replayed: true}, nil
	case "confirming":
		if r.ConfirmationID != nil && c.ConfirmationID != nil && *r.ConfirmationID == *c.ConfirmationID {
			return nil, nil
		}
		e := contract.Errorf(contract.CodeConfirmationRequired, "该请求正在等待人工确认")
		if r.ConfirmationID != nil {
			e.Details = map[string]any{"confirmationId": r.ConfirmationID.String()}
		}
		return nil, e
	}
	// pending：占位与置 done 在同一事务，已提交的 pending 行不应出现（防御性处理：按可重试冲突返回）。
	e := contract.Errorf(contract.CodeConflict, "相同 idempotency_key 的请求正在处理")
	e.Retryable = true
	return nil, e
}

// MarkIdemDone 把平台库幂等行置为 done 并保存标识性结果（platform / federation 共用）。
func MarkIdemDone(ctx context.Context, tx pgx.Tx, c *contract.Call, result any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("编码幂等结果: %w", err)
	}
	p := c.Principal
	if _, err := tx.Exec(ctx, PlatformIdemDoneSQL, p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, b); err != nil {
		return fmt.Errorf("幂等行置为 done: %w", err)
	}
	return nil
}
