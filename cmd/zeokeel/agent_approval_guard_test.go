package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
)

func uuidMust(t *testing.T) uuid.UUID {
	t.Helper()
	return uuid.Must(uuid.NewV7())
}

// 审计 H4：工作流审批执行前，Agent client 的任务状态校验必须先于 registry 调用；非 agent client 不受影响。
func TestLateApprovedValidatesAgentTaskState(t *testing.T) {
	called := 0
	var gotClient, gotApproval string
	l := lateApproved{
		reg: func() *registry.Registry { return nil },
		validate: func(_ context.Context, clientID, approvalID string) error {
			called++
			gotClient, gotApproval = clientID, approvalID
			return errors.New("任务已不在等待该审批的状态")
		},
	}
	p := &contract.Principal{UserID: uuidMust(t), ClientID: "agent:0193a5c0-0000-7000-8000-00000000b001"}
	_, err := l.InvokeApproved(context.Background(), p, "crm.customer.update", json.RawMessage(`{}`), "approval:appr-9")
	if err == nil || called != 1 || gotClient != p.ClientID || gotApproval != "appr-9" {
		t.Fatalf("Agent client 应校验审批状态: called=%d client=%q approval=%q err=%v", called, gotClient, gotApproval, err)
	}
	// 非 agent client：不调用校验（registry 未就绪 → unavailable）。
	p2 := &contract.Principal{UserID: uuidMust(t), ClientID: "user-1"}
	_, err = l.InvokeApproved(context.Background(), p2, "crm.customer.update", json.RawMessage(`{}`), "approval:appr-9")
	if err == nil || called != 1 {
		t.Fatalf("非 agent client 不应调用校验: called=%d err=%v", called, err)
	}
}

// 审计 H4-3：生产适配器在 Agent 审批路径使用 execute（占位→调用→回灌→释放），并把 approval id 传入。
func TestLateApprovedUsesExecuteForAgent(t *testing.T) {
	var gotClient, gotApproval string
	executed := 0
	l := lateApproved{
		reg: func() *registry.Registry { return &registry.Registry{} },
		execute: func(_ context.Context, clientID, approvalID string, _ func(context.Context) (*contract.Result, error)) (*contract.Result, error) {
			executed++
			gotClient, gotApproval = clientID, approvalID
			return &contract.Result{Value: map[string]any{"ok": true}}, nil
		},
	}
	p := &contract.Principal{UserID: uuidMust(t), ClientID: "agent:0193a5c0-0000-7000-8000-00000000b001"}
	// 用 fake invoker 替代 registry；execute 收到 invoke 回调并调用它。
	_, _ = l.InvokeApproved(context.Background(), p, "crm.customer.update", json.RawMessage(`{}`), "approval:appr-exec")
	if executed != 1 || gotClient != p.ClientID || gotApproval != "appr-exec" {
		t.Fatalf("Agent 审批应走 execute: executed=%d client=%q approval=%q", executed, gotClient, gotApproval)
	}
}
