package workflow

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计第十轮：审批的人工操作能力（decide/return_to/withdraw/transfer/add_signer/reassign）拒绝 AI/自动化通道；
// 人工通道（UI/API/MCP）保持可用；纯查询/抄送能力不受限。
func TestApprovalHumanOnlyCapabilities(t *testing.T) {
	te := newTestEnv(t)
	specs := te.e.AppCapabilities(te.app)
	want := map[string]bool{
		te.key + ".approval.decide": true, te.key + ".approval.return_to": true, te.key + ".approval.withdraw": true,
		te.key + ".approval.transfer": true, te.key + ".approval.add_signer": true, te.key + ".approval.reassign": true,
	}
	seen := map[string]bool{}
	for _, sp := range specs {
		if !want[sp.ID] {
			continue
		}
		seen[sp.ID] = true
		if sp.Authorize == nil {
			t.Fatalf("%s 应设置人工通道 Authorize", sp.ID)
		}
		for _, ch := range []contract.Channel{contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow} {
			p := &contract.Principal{UserID: uuid.New(), Channel: ch}
			if err := sp.Authorize(context.Background(), p, nil); err == nil {
				t.Fatalf("%s 在 %s 通道应 forbidden", sp.ID, ch)
			} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeForbidden {
				t.Fatalf("%s %s 应 forbidden: %v", sp.ID, ch, err)
			}
		}
		for _, ch := range []contract.Channel{contract.ChannelUI, contract.ChannelAPI, contract.ChannelMCP} {
			p := &contract.Principal{UserID: uuid.New(), Channel: ch}
			if err := sp.Authorize(context.Background(), p, nil); err != nil {
				t.Fatalf("%s 人工通道 %s 应允许: %v", sp.ID, ch, err)
			}
		}
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("未找到审批能力 %s", id)
		}
	}
}
