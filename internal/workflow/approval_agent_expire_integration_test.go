package workflow

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// finishedRecorder 记录 ApprovalFinished 回调（ADR-296）。
type finishedRecorder struct {
	mu   sync.Mutex
	got  []string
	inst []uuid.UUID
}

func (r *finishedRecorder) hook(_ context.Context, _ string, id uuid.UUID, status string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, status)
	r.inst = append(r.inst, id)
}

func (r *finishedRecorder) statuses() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

// ADR-296：审批定义超时自动拒绝时也要回调 ApprovalFinished(rejected)，让等待中的 Agent 任务拿到拒绝结果。
func TestApprovalTimeoutAutoRejectNotifiesFinished(t *testing.T) {
	rec := &finishedRecorder{}
	f, id, _ := timeoutFixtureWith(t, "auto_reject", func(f *approvalFixture) { f.deps.ApprovalFinished = rec.hook })
	if st := f.instance(t, id).Status; st != ApprovalRejected {
		t.Fatal(st)
	}
	got := rec.statuses()
	if len(got) != 1 || got[0] != ApprovalRejected || rec.inst[0] != id {
		t.Fatalf("超时自动拒绝应回调一次 rejected，得到 %v", got)
	}
}

// ADR-296：Agent 任务等待到期或进入终态时，平台以系统身份撤回仍在进行中的审批实例（不校验发起人、allow_withdraw）；
// 已结束的实例幂等跳过；撤回后审批人的待办关闭；不回调 ApprovalFinished（任务已不在等待）。
func TestWithdrawForAgent(t *testing.T) {
	rec := &finishedRecorder{}
	f := newApprovalFixture(t)
	f.deps.ApprovalFinished = rec.hook
	f.rebuild(t)
	f.publish(t, 2, approvalResource("wa", "apv_wa", `{"object":"opportunity","steps":[{"name":"s","assignees":[{"user":"`+f.a1.String()+`"}]}]}`))
	id, _ := f.start(t, "wa", map[string]any{})
	ctx := context.Background()
	if err := f.e.WithdrawForAgent(ctx, f.app, id, "agent_expired"); err != nil {
		t.Fatal(err)
	}
	if st := f.instance(t, id).Status; st != ApprovalWithdrawn {
		t.Fatalf("应撤回，得到 %s", st)
	}
	for _, tr := range f.tasks(t, id) {
		if tr.Status == TaskPending {
			t.Fatalf("撤回后不应留下待处理的审批任务: %+v", tr)
		}
	}
	// 幂等：已结束再撤回不报错
	if err := f.e.WithdrawForAgent(ctx, f.app, id, "agent_task_ended"); err != nil {
		t.Fatalf("重复撤回应幂等: %v", err)
	}
	// 不存在的实例：不报错（应用侧已清理）
	if err := f.e.WithdrawForAgent(ctx, f.app, uuid.New(), "agent_task_ended"); err != nil {
		t.Fatalf("不存在的实例应跳过: %v", err)
	}
	if got := rec.statuses(); len(got) != 0 {
		t.Fatalf("系统撤回不应回调 ApprovalFinished: %v", got)
	}
}
