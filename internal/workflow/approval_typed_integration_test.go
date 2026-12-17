package workflow

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// 审批条件按对象字段类型求值（与 data 的 condition 一致）：decimal / money 为 double，date / datetime 为时间。
// 记录快照中 decimal、money 是字符串（"2.0"），按 dyn 求值会出错并被视为 true。
const typedSteps = `{"object":"leave","steps":[
  {"name":"s_days","title":"天数","when":"self.days > 3.0","assignees":[{"role":"finance"}]},
  {"name":"s_date","title":"日期","when":"self.start_date > now","assignees":[{"role":"finance"}]},
  {"name":"s_dt","title":"时间","when":"self.due_at > now","assignees":[{"role":"finance"}]},
  {"name":"s_money","title":"金额","when":"self.total >= 500000.0","assignees":[{"field":"watchers"}],"mode":"any"}
]}`

func typedFields() []expr.Field {
	return append(expr.SystemFields(), expr.Field{Name: "days", Type: "decimal"}, expr.Field{Name: "total", Type: "money"},
		expr.Field{Name: "start_date", Type: "date"}, expr.Field{Name: "due_at", Type: "datetime"},
		expr.Field{Name: "watchers", Type: "multiuser"}, expr.Field{Name: "secret", Type: "decimal"})
}

func TestApprovalConditionsUseTypedRecord(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("leave", "apv_leave", typedSteps))
	rec := map[string]any{"days": "2.0", "total": "600000.00", "start_date": "2020-01-01", "due_at": "2020-01-01T00:00:00Z",
		"watchers": []any{f.a1.String(), f.a2.String()}, "secret": "***", "unknown": 1, "owner_id": nil}
	var id uuid.UUID
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: "leave", ObjectID: "obj_leave",
			ObjectName: "leave", RecordID: uuid.New(), Record: rec, RecordFields: typedFields(), Transition: "submit", Initiator: f.initiator})
		return err
	})
	r := f.instance(t, id)
	if r.Status != ApprovalRunning || r.CurrentStep == nil || *r.CurrentStep != "s_money" {
		t.Fatalf("实例 = %s %v", r.Status, r.CurrentStep)
	}
	if r.Purpose.Record["days"] != "2.0" {
		t.Fatalf("purpose.record 应保持原样: %+v", r.Purpose.Record)
	}
	if got := f.tasks(t, id); len(got) != 2 {
		t.Fatalf("multiuser 字段审批人 = %+v", got)
	}
}

// 没有字段类型的旧实例仍按 dyn 求值（兼容）。
func TestApprovalConditionsDynFallback(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("leave", "apv_leave", typedSteps))
	var id uuid.UUID
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = f.e.StartTransitionApproval(ctx, tx, TransitionApprovalRequest{App: f.app, ApprovalName: "leave", ObjectID: "obj_leave",
			ObjectName: "leave", RecordID: uuid.New(), Record: map[string]any{"days": 5.0}, Transition: "submit", Initiator: f.initiator})
		return err
	})
	if r := f.instance(t, id); r.CurrentStep == nil || *r.CurrentStep != "s_days" {
		t.Fatalf("实例 = %v", r.CurrentStep)
	}
}
