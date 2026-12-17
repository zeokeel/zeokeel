package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/run"
)

// recordingApprovals 记录创建的流转审批。
type recordingApprovals struct {
	mu      sync.Mutex
	started []*TransitionApproval
	locked  map[uuid.UUID]bool
}

func (a *recordingApprovals) Locked(_ context.Context, _ pgx.Tx, _ *model.App, _ string, id uuid.UUID) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.locked[id], nil
}

func (a *recordingApprovals) StartTransition(_ context.Context, _ pgx.Tx, req *TransitionApproval) (uuid.UUID, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.started = append(a.started, req)
	if a.locked == nil {
		a.locked = map[uuid.UUID]bool{}
	}
	a.locked[req.RecordID] = true
	return uuid.MustParse("01900000-0000-7000-8000-00000000a001"), nil
}

func TestTransitionSpecs(t *testing.T) {
	e := &testEnv{app: testModel("crm"), svc: New(Deps{})}
	specs, err := e.svc.ObjectCapabilities(e.app, e.app.Object("deal"))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		byID[s.ID] = s
	}
	lose, ok := byID["crm.deal.lose"]
	if !ok || lose.Verb != contract.VerbTransition || lose.Kind != contract.KindMutation || !lose.Annotations.Destructive || lose.Risk != contract.RiskLow {
		t.Fatalf("%+v", lose)
	}
	mustValidate(t, lose.Input, `{"id":"`+ExampleRecordID+`","row_version":1,"lost_reason":"贵","comment":"x","idempotency_key":"k"}`)
	mustReject(t, lose.Input, `{"id":"`+ExampleRecordID+`","row_version":1}`)
	mustReject(t, lose.Input, `{"id":"`+ExampleRecordID+`","row_version":1,"lost_reason":"贵","name":"改名"}`)
	win := byID["crm.deal.win"]
	mustValidate(t, win.Input, `{"id":"`+ExampleRecordID+`","row_version":1,"reason":"签了"}`)
	mustValidate(t, win.Input, `{"id":"`+ExampleRecordID+`","row_version":1,"why":"旧名"}`)
	if !strings.Contains(string(win.Input), `"deprecated":true`) || !strings.Contains(string(win.Input), "已更名为 reason") {
		t.Fatalf("别名属性: %s", win.Input)
	}
	if win.Title != "赢单" {
		t.Fatal(win.Title)
	}
}

func TestTransitionPipeline(t *testing.T) {
	e := newTestEnv(t)
	appr := &recordingApprovals{}
	e.svc.d.Approvals = appr
	d := e.seed(t, "deal", salesA, rec{"name": "d", "stage": "lead"}).String()

	_, err := e.invoke(t, salesA, "deal", "quote", `{"id":"`+d+`","row_version":1}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeRuleViolated || ce.Message != "至少需要一条明细" {
		t.Fatalf("guard: %v", err)
	}
	e.mustInvoke(t, salesA, "deal_line", "create", `{"deal":"`+d+`","subtotal":"10.00"}`)
	res := e.mustInvoke(t, salesA, "deal", "quote", `{"id":"`+d+`","row_version":1,"comment":"报价了"}`)
	if res["row_version"] != 2.0 || e.row(t, "deal", d)["stage"] != "quoting" {
		t.Fatalf("%v", res)
	}
	h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1 AND action = 'transition'`, d)
	if len(h) != 1 || h[0]["transition"] != "quote" {
		t.Fatalf("history %v", h)
	}
	ev := e.sysRows(t, `SELECT event->'data' FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.transitioned'`)
	if len(ev) != 1 || ev[0]["from"] != "lead" || ev[0]["to"] != "quoting" || ev[0]["transition"] != "quote" || ev[0]["comment"] != "报价了" {
		t.Fatalf("event %v", ev)
	}
	// 状态不允许
	if _, err := e.invoke(t, salesA, "deal", "quote", `{"id":"`+d+`","row_version":2}`); codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("from: %v", err)
	}
	// row_version
	if _, err := e.invoke(t, salesA, "deal", "win", `{"id":"`+d+`","row_version":1,"reason":"x"}`); codeOf(err) != contract.CodeConflict {
		t.Fatalf("version: %v", err)
	}
	// requiredFields
	_, err = e.invoke(t, salesA, "deal", "win", `{"id":"`+d+`","row_version":2}`)
	if ce := contract.AsError(err); ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "reason" {
		t.Fatalf("requiredFields: %v", err)
	}
	// 他人的记录：404
	other := e.seed(t, "deal", salesB, rec{"name": "o", "stage": "lead"}).String()
	if _, err := e.invoke(t, salesA, "deal", "lose", `{"id":"`+other+`","row_version":1,"lost_reason":"x"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("not found: %v", err)
	}
	// 需要审批（amount > 1000）：不改业务数据，返回 pending_approval
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.deal SET amount = 5000 WHERE id = $1`, d)
		return err
	})
	res = e.mustInvoke(t, salesA, "deal", "win", `{"id":"`+d+`","row_version":2,"why":"大单"}`)
	if res["status"] != "pending_approval" || res["approvalInstanceId"] != "01900000-0000-7000-8000-00000000a001" {
		t.Fatalf("%v", res)
	}
	if r := e.row(t, "deal", d); r["stage"] != "quoting" || r["reason"] != nil || r["row_version"] != 2.0 {
		t.Fatalf("审批前不修改: %v", r)
	}
	if len(appr.started) != 1 || appr.started[0].Transition.Name != "win" || appr.started[0].Input["reason"] != "大单" || appr.started[0].Initiator != salesA {
		t.Fatalf("%+v", appr.started)
	}
	// 审批锁
	if _, err := e.invoke(t, salesA, "deal", "lose", `{"id":"`+d+`","row_version":2,"lost_reason":"x"}`); codeOf(err) != contract.CodeRecordLocked {
		t.Fatalf("lock: %v", err)
	}
	// 审批通过后以系统上下文执行
	in, _ := json.Marshal(appr.started[0].Input)
	var claimed atomic.Int32
	claim := func(context.Context, pgx.Tx) (bool, error) { return claimed.Add(1) == 1, nil }
	at := ApprovedTransition{App: e.app, ObjectID: e.app.Object("deal").ID, RecordID: uuid.MustParse(d), Transition: "win", Input: in,
		Initiator: salesA, ApprovalInstanceID: uuid.MustParse("01900000-0000-7000-8000-00000000a001"), Claim: claim}
	if err := e.svc.RunApprovedTransition(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	r := e.row(t, "deal", d)
	if r["stage"] != "won" || r["reason"] != "大单" || r["updated_by"] != salesA.String() || r["row_version"] != 3.0 {
		t.Fatalf("approved: %v", r)
	}
	h = e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1 AND transition = 'win'`, d)
	if len(h) != 1 || h[0]["actor_id"] != salesA.String() {
		t.Fatalf("history %v", h)
	}
	au := e.sysRows(t, `SELECT to_jsonb(a) FROM SYS.audit a WHERE capability_id = $1 AND user_id = $2`, e.key+".deal.win", contract.SystemUserID)
	if len(au) != 1 || au[0]["args"].(map[string]any)["approvalInstanceId"] != "01900000-0000-7000-8000-00000000a001" {
		t.Fatalf("audit %v", au)
	}
	// 重放：Claim 返回 false 时不做任何修改
	if err := e.svc.RunApprovedTransition(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if e.row(t, "deal", d)["row_version"] != 3.0 {
		t.Fatal("重复执行")
	}
	// 审批通过后状态已不允许：永久性错误
	claimed.Store(0)
	if err := e.svc.RunApprovedTransition(context.Background(), at); codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("approved failed: %v", err)
	}
}

func TestTransitionInputRolesAndConcurrency(t *testing.T) {
	e := newTestEnv(t)
	d := e.seed(t, "deal", salesA, rec{"name": "d", "stage": "lead"}).String()
	lose := e.app.Object("deal").Transition("lose")
	// input 校验（registry 已校验 inputSchema，handler 防御性重复）
	spec := e.specOf(t, "deal", "lose")
	_, err := spec.Handler(context.Background(), normalizedCall(principal(salesA), spec.ID, []byte(`{"id":"`+d+`","row_version":1,"lost_reason":"`+strings.Repeat("长", 51)+`"}`)))
	if codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("input: %v", err)
	}
	// roles：用户没有 manager 角色
	lose.Roles = []string{"manager"}
	if _, err := e.invoke(t, salesA, "deal", "lose", `{"id":"`+d+`","row_version":1,"lost_reason":"x"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("roles: %v", err)
	}
	lose.Roles = []string{"sales"}
	// 并发：同一 row_version 只有一个成功
	var ok, conflict atomic.Int32
	g, ctx := run.WithContext(context.Background())
	for i := 0; i < 6; i++ {
		g.Go(fmt.Sprintf("lose-%d", i), func(context.Context) error {
			_, err := spec.Handler(ctx, normalizedCall(principal(salesA), spec.ID, []byte(`{"id":"`+d+`","row_version":1,"lost_reason":"并发"}`)))
			switch codeOf(err) {
			case "":
				ok.Add(1)
			case contract.CodeConflict:
				conflict.Add(1)
			default:
				return err
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if ok.Load() != 1 || conflict.Load() != 5 {
		t.Fatalf("ok=%d conflict=%d", ok.Load(), conflict.Load())
	}
	ev := e.sysRows(t, `SELECT event->'data'->'input' FROM SYS.outbox WHERE event->>'type' = 'com.example.paas.record.transitioned'`)
	if len(ev) != 1 || ev[0]["lost_reason"] != "并发" {
		t.Fatalf("input 进入事件: %v", ev)
	}
	// "*"：已是 lost 时不能再 lose
	if _, err := e.invoke(t, salesA, "deal", "lose", `{"id":"`+d+`","row_version":2,"lost_reason":"x"}`); codeOf(err) != contract.CodeRuleViolated {
		t.Fatalf("from *: %v", err)
	}
}
