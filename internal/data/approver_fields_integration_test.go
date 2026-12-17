package data

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审批人填写字段（ADR-073）：以审批人身份经写入管道修改指定字段，跳过权限与审批锁，与审批决定同一事务。
func TestApplyApproverFields(t *testing.T) {
	e := newTestEnv(t)
	appr := &recordingApprovals{locked: map[uuid.UUID]bool{}}
	e.svc.d.Approvals = appr
	d := e.seed(t, "deal", salesA, rec{"name": "d", "stage": "lead"})
	appr.locked[d] = true // 审批中
	obj := e.app.Object("deal").ID
	claimed := 0
	claim := func(context.Context, pgx.Tx) (bool, error) { claimed++; return true, nil }

	err := e.svc.ApplyApproverFields(context.Background(), ApproverFields{App: e.app, ObjectID: obj, RecordID: d, Actor: salesB,
		Values: map[string]any{"reason": "审批人补充", "amount": "12.50"}, Claim: claim})
	if err != nil {
		t.Fatal(err)
	}
	r := e.row(t, "deal", d.String())
	if r["reason"] != "审批人补充" || r["updated_by"] != salesB.String() || claimed != 1 {
		t.Fatalf("写入字段（审批锁不拦截）：%v claimed=%d", r, claimed)
	}
	h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1 ORDER BY at DESC LIMIT 1`, d.String())
	if len(h) != 1 || h[0]["actor_id"] != salesB.String() {
		t.Fatalf("历史操作人为审批人：%v", h)
	}
	// 只读字段（公式、状态字段）不能写
	err = e.svc.ApplyApproverFields(context.Background(), ApproverFields{App: e.app, ObjectID: obj, RecordID: d, Actor: salesB,
		Values: map[string]any{"stage": "won"}, Claim: claim})
	if codeOf(err) == "" {
		t.Fatal("状态字段不能由审批人填写")
	}
	// Claim 出错时整体回滚
	boom := errors.New("决定失败")
	err = e.svc.ApplyApproverFields(context.Background(), ApproverFields{App: e.app, ObjectID: obj, RecordID: d, Actor: salesB,
		Values: map[string]any{"reason": "不应写入"}, Claim: func(context.Context, pgx.Tx) (bool, error) { return false, boom }})
	if err == nil || e.row(t, "deal", d.String())["reason"] != "审批人补充" {
		t.Fatalf("回滚：%v", err)
	}
	if codeOf(e.svc.ApplyApproverFields(context.Background(), ApproverFields{App: e.app, ObjectID: "obj_none", RecordID: d, Actor: salesB,
		Values: map[string]any{"reason": "x"}, Claim: claim})) != contract.CodeNotFound {
		t.Fatal("对象不存在")
	}
}

func TestApproverFieldSchema(t *testing.T) {
	e := newTestEnv(t)
	s, err := e.svc.ApproverFieldSchema(e.app, e.app.Object("deal").ID, []string{"reason", "amount", "nope"}, []string{"reason"})
	if err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)
	if len(props) != 2 || props["reason"] == nil || props["amount"] == nil {
		t.Fatalf("只含对象中存在的可填字段：%v", s)
	}
	if req := s["required"].([]string); len(req) != 1 || req[0] != "reason" {
		t.Fatalf("required：%v", s)
	}
}
