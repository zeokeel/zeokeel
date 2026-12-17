package platform

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestMutateIdempotencyAndAudit(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	runs := 0
	fn := func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		runs++
		return &outcome{Value: map[string]any{"id": "x1", "name": "甲"}, Ident: map[string]any{"id": "x1"}}, nil
	}
	key := uniq("k")
	c := call(e.admin, "platform.test.op", map[string]any{"name": "甲", "password": "secret-123456"}, key)

	res, err := e.svc.mutate(ctx, c, fn)
	if err != nil {
		t.Fatal(err)
	}
	if res.Replayed || mustJSON(t, res.Value)["name"] != "甲" {
		t.Fatalf("首次执行结果不对: %+v", res)
	}
	// 审计与业务同事务写入，参数已脱敏
	var args []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.test.op' AND trace_id = $1 AND outcome = 'ok'`,
			c.RequestID).Scan(&args)
	})
	var am map[string]any
	_ = json.Unmarshal(args, &am)
	if am["password"] != "***" || am["name"] != "甲" {
		t.Fatalf("审计参数未脱敏: %s", args)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.idempotency WHERE key = $1 AND status = 'done' AND result = '{"id":"x1"}'`, key); n != 1 {
		t.Fatalf("幂等行未置为 done: %d", n)
	}

	// 相同 key 相同参数：重放保存的标识性结果，不再执行
	res, err = e.svc.mutate(ctx, call(e.admin, "platform.test.op", map[string]any{"name": "甲", "password": "secret-123456"}, key), fn)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replayed || runs != 1 || res.Text == "" || mustJSON(t, res.Value)["name"] != nil {
		t.Fatalf("应重放: %+v runs=%d", res, runs)
	}
	// 相同 key 不同参数
	_, err = e.svc.mutate(ctx, call(e.admin, "platform.test.op", map[string]any{"name": "乙"}, key), fn)
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestMutateRollbackOnError(t *testing.T) {
	e := newTestEnv(t)
	key := uniq("k")
	c := call(e.admin, "platform.test.fail", map[string]any{}, key)
	_, err := e.svc.mutate(context.Background(), c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		return nil, contract.Errorf(contract.CodeValidationFailed, "不行")
	})
	wantCode(t, err, contract.CodeValidationFailed)
	if n := e.count(t, `SELECT count(*) FROM platform.idempotency WHERE key = $1`, key); n != 0 {
		t.Fatal("失败时幂等行应随事务回滚")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE trace_id = $1`, c.RequestID); n != 0 {
		t.Fatal("失败时不应写成功审计")
	}
	// 失败后同 key 可以重试
	if _, err := e.svc.mutate(context.Background(), c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		return &outcome{Value: map[string]any{}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMutateConfirmingRow(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	key := uniq("k")
	confID := uuid.Must(uuid.NewV7())
	c := call(e.admin, "platform.test.confirm", map[string]any{"a": 1}, key)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, confirmation_id, created_at)
VALUES ($1, $2, $3, $4, $5, 'confirming', $6, now())`, e.admin.UserID, e.admin.ClientID, c.CapabilityID, key, c.ArgsHash, confID)
		return err
	})
	ok := func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		return &outcome{Value: map[string]any{"done": true}, Ident: map[string]any{"done": true}}, nil
	}
	// 不是来自该确认的执行：返回该确认
	_, err := e.svc.mutate(ctx, c, ok)
	ce := asErr(t, err)
	if ce.Code != contract.CodeConfirmationRequired || ce.Details["confirmationId"] != confID.String() {
		t.Fatalf("应返回已有确认: %+v", ce)
	}
	// 来自该确认的执行：继续并置为 done
	other := uuid.Must(uuid.NewV7())
	c.ConfirmationID = &other
	_, err = e.svc.mutate(ctx, c, ok)
	wantCode(t, err, contract.CodeConfirmationRequired)
	c.ConfirmationID = &confID
	if _, err := e.svc.mutate(ctx, c, ok); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.idempotency WHERE key = $1 AND status = 'done'`, key); n != 1 {
		t.Fatal("确认执行后应置为 done")
	}
}

func TestMutateWithoutKey(t *testing.T) {
	e := newTestEnv(t)
	c := call(e.admin, "platform.test.nokey", map[string]any{}, "")
	res, err := e.svc.mutate(context.Background(), c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		return &outcome{Value: map[string]any{"v": 1}}, nil
	})
	if err != nil || res.Replayed {
		t.Fatalf("%v %+v", err, res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE trace_id = $1`, c.RequestID); n != 1 {
		t.Fatal("没有幂等键时仍应写审计")
	}
}

func TestMutateMapsInternalErrors(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.svc.mutate(context.Background(), call(e.admin, "platform.test.x", nil, uniq("k")),
		func(ctx context.Context, tx pgx.Tx) (*outcome, error) { return nil, errors.New("boom") })
	if err == nil {
		t.Fatal("应返回错误")
	}
}
