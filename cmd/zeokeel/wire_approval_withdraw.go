package main

import (
	"context"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// agentApprovalWithdrawer 把平台的审批撤回（ADR-296：Agent 任务等待到期或进入终态）接到工作流引擎的系统撤回。
type agentApprovalWithdrawer struct{ wf *workflow.Engine }

var _ platform.AgentApprovalWithdrawer = agentApprovalWithdrawer{}

func (a agentApprovalWithdrawer) WithdrawAgentApproval(ctx context.Context, app string, instanceID uuid.UUID, reason string) error {
	if a.wf == nil {
		return nil
	}
	return a.wf.WithdrawForAgent(ctx, app, instanceID, reason)
}

// wireAgentApprovalWithdraw 在工作流引擎创建后注入（openWorkflow 调用）。
func (w *wiring) wireAgentApprovalWithdraw() {
	if w.platform == nil || w.wf == nil {
		return
	}
	w.platform.SetAgentApprovalWithdrawer(agentApprovalWithdrawer{wf: w.wf})
}
