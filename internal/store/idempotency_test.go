package store

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func testCall(hash string) *contract.Call {
	return &contract.Call{CapabilityID: "platform.app.create", IdempotencyKey: "k1", ArgsHash: hash,
		Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "c1"}}
}

func TestHandleExistingIdem(t *testing.T) {
	if res, err := HandleExistingIdem(testCall("h1"), IdemRow{Inserted: true}); res != nil || err != nil {
		t.Fatalf("新插入应继续执行，got res=%v err=%v", res, err)
	}
	_, err := HandleExistingIdem(testCall("h2"), IdemRow{Status: "done", ArgsHash: "h1", Result: json.RawMessage(`{"id":"x"}`)})
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeInvalidInput {
		t.Fatalf("参数不同应返回 invalid_input，got %v", err)
	}
	res, err := HandleExistingIdem(testCall("h1"), IdemRow{Status: "done", ArgsHash: "h1", Result: json.RawMessage(`{"id":"x"}`)})
	if err != nil || res == nil || !res.Replayed || res.Text != contract.ReplayText {
		t.Fatalf("done 应重放：res=%+v err=%v", res, err)
	}
	if m, ok := res.Value.(map[string]any); !ok || m["id"] != "x" {
		t.Fatalf("重放结果应解码为保存的 JSON: %#v", res.Value)
	}
	confID := uuid.New()
	c := testCall("h1")
	c.ConfirmationID = &confID
	if res, err := HandleExistingIdem(c, IdemRow{Status: "confirming", ArgsHash: "h1", ConfirmationID: &confID}); res != nil || err != nil {
		t.Fatalf("确认 ID 匹配应继续执行，got res=%v err=%v", res, err)
	}
	other := uuid.New()
	_, err = HandleExistingIdem(testCall("h1"), IdemRow{Status: "confirming", ArgsHash: "h1", ConfirmationID: &other})
	if !errors.As(err, &ce) || ce.Code != contract.CodeConfirmationRequired {
		t.Fatalf("确认不匹配应返回 confirmation_required，got %v", err)
	}
	if ce.Details == nil || ce.Details["confirmationId"] != other.String() {
		t.Fatalf("应带 confirmationId 详情: %+v", ce.Details)
	}
	_, err = HandleExistingIdem(testCall("h1"), IdemRow{Status: "pending", ArgsHash: "h1"})
	if !errors.As(err, &ce) || ce.Code != contract.CodeConflict || !ce.Retryable {
		t.Fatalf("pending 应返回可重试 conflict，got %v", err)
	}
}
