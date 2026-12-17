package registry

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestParseMCPStage(t *testing.T) {
	for s, want := range map[string]MCPStage{"off": StageOff, "readonly": StageReadonly, "write_confirm": StageWriteConfirm, "write": StageWrite} {
		got, err := ParseMCPStage(s)
		if err != nil || got != want || got.String() != s {
			t.Errorf("%s: %v %v", s, got, err)
		}
	}
	if _, err := ParseMCPStage("x"); err == nil {
		t.Fatal("非法 stage")
	}
	if StageOff >= StageReadonly || StageReadonly >= StageWriteConfirm || StageWriteConfirm >= StageWrite {
		t.Fatal("顺序 off < readonly < write_confirm < write")
	}
	if MinStage(StageWrite, StageReadonly) != StageReadonly || MinStage(StageOff, StageWrite) != StageOff {
		t.Fatal("MinStage")
	}
	if MCPStage(99).String() != "unknown" {
		t.Fatal("unknown")
	}
}

func TestNeedsConfirmation(t *testing.T) {
	query := &Capability{ID: "crm.opp.query", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	create := &Capability{ID: "crm.opp.create", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	del := &Capability{ID: "crm.opp.delete", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbDelete, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	share := &Capability{ID: "crm.opp.share", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbShare, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	highAction := &Capability{ID: "crm.opp.close", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskHigh, Confirm: contract.ConfirmNone}
	human := &Capability{ID: "crm.opp.export", App: "crm", Kind: contract.KindJob, Verb: contract.VerbExport, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman}
	humanLow := &Capability{ID: "crm.x", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskLow, Confirm: contract.ConfirmHuman}
	decide := &Capability{ID: "crm.approval.decide", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbOther, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	approvalHigh := &Capability{ID: "crm.opp.discount", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskHigh, Confirm: contract.ConfirmApproval}
	platAdmin := &Capability{ID: "platform.user.create", Kind: contract.KindMutation, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman}
	notif := &Capability{ID: "platform.notification.send", Kind: contract.KindMutation, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}

	ui, mcp, asst, wf := contract.ChannelUI, contract.ChannelMCP, contract.ChannelAssistant, contract.ChannelWorkflow
	cases := []struct {
		name   string
		c      *Capability
		ch     contract.Channel
		stage  MCPStage
		decide bool
		want   bool
	}{
		// 规则 1：Confirm = human，任何通道
		{"r1 ui", human, ui, StageWrite, true, true},
		{"r1 assistant", human, asst, StageWrite, true, true},
		{"r1 mcp", human, mcp, StageWrite, true, true},
		{"r1 workflow", humanLow, wf, StageWrite, true, true},
		{"r1 platform ui", platAdmin, ui, StageWrite, true, true},
		// 规则 2：MCP + 非 query + write_confirm
		{"r2 create write_confirm", create, mcp, StageWriteConfirm, true, true},
		{"r2 query write_confirm", query, mcp, StageWriteConfirm, true, false},
		{"r2 create write", create, mcp, StageWrite, true, false},
		{"r2 ui ignores stage", create, ui, StageWriteConfirm, true, false},
		{"r2 assistant ignores stage", create, asst, StageWriteConfirm, true, false},
		{"r2 workflow ignores stage", create, wf, StageWriteConfirm, true, false},
		// 规则 3：MCP + (delete 或 Risk ≥ high)
		{"r3 delete mcp", del, mcp, StageWrite, true, true},
		{"r3 delete ui", del, ui, StageWrite, true, false},
		{"r3 delete assistant", del, asst, StageWrite, true, false},
		{"r3 high action mcp", highAction, mcp, StageWrite, true, true},
		{"r3 high action ui", highAction, ui, StageWrite, true, false},
		{"r3 share medium mcp", share, mcp, StageWrite, true, false},
		{"r3 notification medium mcp", notif, mcp, StageWrite, true, false},
		{"r3 approval-type high mcp", approvalHigh, mcp, StageWrite, true, true},
		{"approval-type ui", approvalHigh, ui, StageWrite, true, false},
		// 规则 4：MCP + approval.decide + approvalDecideConfirm = human
		{"r4 decide human", decide, mcp, StageWrite, true, true},
		{"r4 decide none", decide, mcp, StageWrite, false, false},
		{"r4 decide ui", decide, ui, StageWrite, true, false},
		{"r4 decide write_confirm", decide, mcp, StageWriteConfirm, false, true},
		{"query mcp", query, mcp, StageWrite, true, false},
		{"create mcp", create, mcp, StageWrite, true, false},
	}
	for _, c := range cases {
		if got := NeedsConfirmation(c.c, c.ch, c.stage, c.decide); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// platform.ext.* 的按人授权对所有面向用户通道生效；write_confirm 阶段在 UI/助手/流程同样需要确认。
func TestNeedsConfirmationExtNonExternal(t *testing.T) {
	extWrite := &Capability{ID: "platform.ext.fake.ping", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	extQuery := &Capability{ID: "platform.ext.fake.echo", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	for _, ch := range []contract.Channel{contract.ChannelUI, contract.ChannelAssistant, contract.ChannelWorkflow} {
		for _, st := range []struct {
			stage MCPStage
			want  bool
		}{{StageOff, false}, {StageReadonly, false}, {StageWriteConfirm, true}, {StageWrite, false}} {
			if got := NeedsConfirmation(extWrite, ch, st.stage, false); got != st.want {
				t.Errorf("ext write %s stage=%s: got %v, want %v", ch, st.stage, got, st.want)
			}
		}
		if NeedsConfirmation(extQuery, ch, StageWriteConfirm, false) {
			t.Errorf("ext query %s 在 write_confirm 下不应确认", ch)
		}
	}
	// 普通应用能力在非外部通道不受 write_confirm 影响（MCP stage 只约束外部通道）。
	appCreate := &Capability{ID: "crm.opp.create", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	if NeedsConfirmation(appCreate, contract.ChannelUI, StageWriteConfirm, false) {
		t.Fatal("应用能力在 UI 通道不应因 MCP write_confirm 要求确认")
	}
}
