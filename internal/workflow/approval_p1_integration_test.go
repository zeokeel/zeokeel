package workflow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 11.5.2 节第 7 条：加签在当前步骤后插入一个临时步骤。
func TestApprovalAddSigner(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, _ := f.start(t, "big", map[string]any{})
	signer := uuid.New()
	task := f.taskFor(t, id, f.a1).String()
	if _, err := callCap(t, f.e, f.app, "approval.add_signer", p(signer), `{"taskId":"`+task+`","assignees":["`+signer.String()+`"]}`); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("非任务审批人: %v", err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.add_signer", p(f.a1), `{"taskId":"`+task+`","assignees":["`+f.initiator.String()+`"]}`); contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("不能加签发起人: %v", err)
	}
	out, err := callCap(t, f.e, f.app, "approval.add_signer", p(f.a1), `{"taskId":"`+task+`","assignees":["`+signer.String()+`"]}`)
	if err != nil || out["status"] != ApprovalRunning {
		t.Fatal(out, err)
	}
	// 当前步骤照常完成后进入临时步骤
	if err := f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), true, ""); err != nil {
		t.Fatal(err)
	}
	in := f.instance(t, id)
	if in.Status != ApprovalRunning || in.CurrentStep == nil || !strings.HasPrefix(*in.CurrentStep, "finance+") {
		t.Fatalf("应进入加签步骤: %+v", in)
	}
	if err := f.e.Decide(context.Background(), p(signer), f.app, f.taskFor(t, id, signer), true, ""); err != nil {
		t.Fatal(err)
	}
	if st := f.instance(t, id).Status; st != ApprovalApproved {
		t.Fatal(st)
	}
}

// 加签步骤拒绝时按 onReject 处理（back_to_previous 回到原步骤）。
func TestApprovalAddSignerRejectBackToPrevious(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("b", "apv_b", `{"object":"opportunity","onReject":"back_to_previous","steps":[
	  {"name":"finance","assignees":[{"role":"director"}]}]}`))
	id, _ := f.start(t, "b", map[string]any{})
	signer := uuid.New()
	if err := f.e.AddSigner(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), []uuid.UUID{signer}, "", ""); err != nil {
		t.Fatal(err)
	}
	f.e.Decide(context.Background(), p(f.a1), f.app, f.taskFor(t, id, f.a1), true, "")
	if err := f.e.Decide(context.Background(), p(signer), f.app, f.taskFor(t, id, signer), false, "不同意"); err != nil {
		t.Fatal(err)
	}
	if in := f.instance(t, id); in.Status != ApprovalRunning || *in.CurrentStep != "finance" {
		t.Fatalf("%+v", in)
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// timeoutFixture 创建单步审批（审批人 a1）并把时钟推进到超时之后。
func timeoutFixture(t *testing.T, action string) (*approvalFixture, uuid.UUID, uuid.UUID) {
	t.Helper()
	return timeoutFixtureWith(t, action, nil)
}

func timeoutFixtureWith(t *testing.T, action string, setup func(*approvalFixture)) (*approvalFixture, uuid.UUID, uuid.UUID) {
	t.Helper()
	f := newApprovalFixture(t)
	if setup != nil {
		setup(f)
	}
	clk := &fakeClock{t: time.Now()}
	f.deps.Now = clk.Now
	f.rebuild(t)
	f.publish(t, 2, approvalResource("tm", "apv_tm", `{"object":"opportunity","steps":[{"name":"s","assignees":[{"user":"`+f.a1.String()+`"}]}],
	  "timeout":{"after":"2d","action":"`+action+`"}}`))
	id, rec := f.start(t, "tm", map[string]any{})
	tasks := f.tasks(t, id)
	if len(tasks) != 1 || tasks[0].DueAt == nil || tasks[0].DueAt.Sub(clk.Now()) < 47*time.Hour {
		t.Fatalf("任务应带 due_at = 创建时间 + 2d: %+v", tasks)
	}
	f.runJobs(t, 5)
	if f.instance(t, id).Status != ApprovalRunning {
		t.Fatal("未到期不处理")
	}
	clk.Add(49 * time.Hour)
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET run_at = now() WHERE app_key = $1 AND status = 'queued'`, f.app)
		return err
	})
	f.runJobs(t, 10)
	return f, id, rec
}

// 第 11.5.2 节第 8 条：due_at 到期时按 timeout.action 处理。
func TestApprovalTimeoutAutoApprove(t *testing.T) {
	f, id, _ := timeoutFixture(t, "auto_approve")
	if st := f.instance(t, id).Status; st != ApprovalApproved {
		t.Fatal(st)
	}
	if tr := f.tasks(t, id)[0]; tr.Status != TaskApproved || tr.Comment == nil {
		t.Fatalf("%+v", tr)
	}
}

func TestApprovalTimeoutAutoReject(t *testing.T) {
	f, id, _ := timeoutFixture(t, "auto_reject")
	if st := f.instance(t, id).Status; st != ApprovalRejected {
		t.Fatal(st)
	}
}

func TestApprovalTimeoutRemind(t *testing.T) {
	f, id, _ := timeoutFixture(t, "remind")
	if st := f.instance(t, id).Status; st != ApprovalRunning {
		t.Fatal(st)
	}
	var reminded int
	for _, n := range f.notifications(t, f.a1) {
		if strings.Contains(n, "超时") {
			reminded++
		}
	}
	if reminded != 1 {
		t.Fatalf("应提醒一次: %v", f.notifications(t, f.a1))
	}
}

func TestApprovalTimeoutEscalate(t *testing.T) {
	mgr := uuid.New()
	f2, id, _ := timeoutFixtureWith(t, "escalate", func(f *approvalFixture) { f.dir.managers[f.a1] = mgr })
	ts := f2.tasks(t, id)
	if len(ts) != 2 || ts[0].Status != TaskTransferred || ts[1].Assignee != mgr || ts[1].Status != TaskPending {
		t.Fatalf("应升级给审批人的直属上级: %+v", ts)
	}
}
