package registry

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// GrantToken 不覆盖本次调用（令牌已撤销、过期或 caps 不含该能力，ADR-476）：员工指令任务的写操作改为确认，
// 读操作不受影响；autonomous 本来就确认，删除 / 高风险 / human 不变。
func TestChannelAgentGrantExcluded(t *testing.T) {
	query := &Capability{ID: "crm.opportunity.query", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	create := &Capability{ID: "crm.opportunity.create", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	approval := &Capability{ID: "crm.opportunity.discount", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskHigh, Confirm: contract.ConfirmApproval}

	excluded := agentPrincipal(nil, contract.AgentOriginUserDirective)
	excluded.AgentGrantExcluded = true
	covered := agentPrincipal(nil, contract.AgentOriginUserDirective)

	cases := []struct {
		name string
		c    *Capability
		p    *contract.Principal
		want bool
	}{
		{"令牌覆盖：低风险创建免确认", create, covered, false},
		{"令牌不覆盖：低风险创建改为确认", create, excluded, true},
		{"令牌不覆盖：查询仍免确认", query, excluded, false},
		{"令牌不覆盖：approval 仍走审批实例", approval, excluded, false},
	}
	for _, tc := range cases {
		if got := NeedsConfirmationForPrincipal(tc.c, tc.p, StageWrite, false); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
