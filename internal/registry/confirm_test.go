package registry

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const exportArgs = `{"name":"全部"}`

func confirmID(t *testing.T, ce *contract.Error) uuid.UUID {
	t.Helper()
	s, _ := ce.Details["confirmationId"].(string)
	id, err := uuid.Parse(s)
	if err != nil {
		t.Fatalf("缺少 confirmationId: %+v", ce.Details)
	}
	return id
}

func TestGateCreatesPendingConfirmation(t *testing.T) {
	e := stdEnv(t)
	p := uiP()
	p.Scopes = []string{"x"}
	ce := wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationRequired)
	id := confirmID(t, ce)
	if ce.Details["confirmUrl"] != "https://paas.example.com/confirm/"+id.String() {
		t.Fatalf("confirmUrl: %v", ce.Details)
	}
	if ce.Details["expiresAt"] != "2026-12-10T08:10:00Z" {
		t.Fatalf("expiresAt: %v", ce.Details)
	}
	if len(e.handled) != 0 {
		t.Fatal("确认前不执行")
	}
	c := e.store.confs[id]
	if c.UserID != userA || c.ClientID != contract.ClientWebConsole || c.Scopes[0] != "x" || c.Channel != contract.ChannelUI ||
		c.CapabilityID != "crm.opportunity.export" || string(c.Args) != `{"name":"全部"}` || len(c.ArgsHash) != 64 ||
		c.SnapshotNo != 42 || c.Preview != "将导出 37 条记录" || c.Risk != contract.RiskHigh || c.Status != ConfirmationPending ||
		c.RequiresReauth || !c.CreatedAt.Equal(e.now) || !c.ExpiresAt.Equal(e.now.Add(10*time.Minute)) {
		t.Fatalf("冻结内容 %+v", c)
	}
	if len(e.store.idem) != 0 {
		t.Fatal("没有 idempotency_key 时不写幂等行")
	}
	if l := e.log.last(t); l.ErrorCode != contract.CodeConfirmationRequired {
		t.Fatalf("确认中也记录调用日志: %+v", l)
	}
}

func TestGateCriticalRequiresReauth(t *testing.T) {
	e := newEnv(t, []contract.CapabilitySpec{platformSpec("platform.app.delete", contract.KindMutation, contract.RiskCritical)})
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.app.delete", json.RawMessage(`{"name":"crm"}`))), contract.CodeConfirmationRequired)
	c := e.store.confs[confirmID(t, ce)]
	if !c.RequiresReauth || c.SnapshotNo != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestGateMCPRules(t *testing.T) {
	e := stdEnv(t)
	p := mcpP("app:crm:write")
	// 规则 3：delete 经 MCP
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.delete", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	// 同一能力经界面不需要确认
	if _, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.delete", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	// 规则 4：approval.decide（默认 human）
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.approval.decide", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWrite, ApprovalDecideConfirm: contract.ConfirmNone}
	if _, err := e.reg.Invoke(ctx, p, "crm.approval.decide", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	// 规则 2：write_confirm
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWriteConfirm}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatal(err)
	}
	// 客户端策略把 write 降为 write_confirm
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWrite}
	e.apps.limit[p.ClientID] = StageWriteConfirm
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
}

func TestGateUnavailableForWorkflowAndServiceAccounts(t *testing.T) {
	e := stdEnv(t)
	wantCode(t, err2(e.reg.Invoke(ctx, wfP(userA, "crm"), "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationUnavailable)
	wantCode(t, err2(e.reg.Invoke(ctx, wfP(contract.SystemUserID, "crm"), "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationUnavailable)
	e.svc.ids[userB] = true
	svc := mcpP("app:crm:write")
	svc.UserID = userB
	wantCode(t, err2(e.reg.Invoke(ctx, svc, "crm.opportunity.delete", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationUnavailable)
	if e.store.creates != 0 {
		t.Fatal("不创建确认")
	}
}

func TestGateIdempotentRetryReturnsSameConfirmation(t *testing.T) {
	e := stdEnv(t)
	args := json.RawMessage(`{"name":"全部","idempotency_key":"k1"}`)
	ce1 := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
	id1 := confirmID(t, ce1)
	row := e.store.idem[idemKey("crm", IdempotencyKey{userA, contract.ClientWebConsole, "crm.opportunity.export", "k1"})]
	if row == nil || row.Status != IdempotencyConfirming || *row.ConfirmationID != id1 || len(row.ArgsHash) != 64 {
		t.Fatalf("幂等行 %+v", row)
	}
	if string(e.store.confs[id1].Args) != `{"idempotency_key":"k1","name":"全部"}` {
		t.Fatalf("冻结参数包含幂等键: %s", e.store.confs[id1].Args)
	}
	ce2 := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
	if confirmID(t, ce2) != id1 || e.store.creates != 1 {
		t.Fatal("同 key 重试返回同一个确认，不创建第二个")
	}
	// 不同参数、同一 key
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", json.RawMessage(`{"name":"别的","idempotency_key":"k1"}`))), contract.CodeInvalidInput)
	// 平台能力用 app = ""
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.user.create", json.RawMessage(`{"name":"u","idempotency_key":"k1"}`))), contract.CodeConfirmationRequired)
	if e.store.idem[idemKey("", IdempotencyKey{userA, contract.ClientWebConsole, "platform.user.create", "k1"})] == nil {
		t.Fatal("平台幂等表")
	}
}

func TestGateExistingConfirmationStates(t *testing.T) {
	args := json.RawMessage(`{"name":"全部","idempotency_key":"k1"}`)
	start := func(t *testing.T) (*env, uuid.UUID) {
		e := stdEnv(t)
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
		return e, confirmID(t, ce)
	}
	t.Run("approved", func(t *testing.T) {
		e, id := start(t)
		e.store.setConfStatus(id, ConfirmationApproved, "")
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationPending)
		if confirmID(t, ce) != id {
			t.Fatal("confirmation_pending 带确认 ID")
		}
	})
	t.Run("executed", func(t *testing.T) {
		e, id := start(t)
		e.store.setConfStatus(id, ConfirmationExecuted, `{"jobId":"j1","status":"queued"}`)
		res, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Replayed || res.Value.(map[string]any)["jobId"] != "j1" || res.Text == "" {
			t.Fatalf("返回确认的结果: %+v", res)
		}
		if len(e.handled) != 0 {
			t.Fatal("不重复执行")
		}
	})
	for _, st := range []ConfirmationStatus{ConfirmationRejected, ConfirmationExpired, ConfirmationFailed} {
		t.Run(string(st), func(t *testing.T) {
			e, id := start(t)
			e.store.setConfStatus(id, st, "")
			ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
			if confirmID(t, ce) == id || e.store.creates != 2 || e.store.deletes != 1 {
				t.Fatal("删除旧行后创建新的确认")
			}
		})
	}
	t.Run("pending but past expiry", func(t *testing.T) {
		e, id := start(t)
		e.now = e.now.Add(11 * time.Minute)
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
		if confirmID(t, ce) == id {
			t.Fatal("过期的 pending 按 expired 处理")
		}
	})
	t.Run("missing confirmation", func(t *testing.T) {
		e, id := start(t)
		delete(e.store.confs, id)
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
		if confirmID(t, ce) == id {
			t.Fatal("确认已被清理时按新请求处理")
		}
	})
	t.Run("done row", func(t *testing.T) {
		e := stdEnv(t)
		k := IdempotencyKey{userA, contract.ClientWebConsole, "crm.opportunity.export", "k1"}
		a, _ := prepareArgs(mustBuild(t, func() contract.CapabilitySpec {
			s := mutationSpec("crm", "crm.opportunity.export", contract.VerbExport)
			s.Kind = contract.KindJob
			return s
		}()), nil, args)
		e.store.idem[idemKey("crm", k)] = &IdempotencyRow{IdempotencyKey: k, ArgsHash: a.Hash, Status: IdempotencyDone, Result: json.RawMessage(`{"jobId":"j0"}`)}
		res, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)
		if err != nil || !res.Replayed || res.Value.(map[string]any)["jobId"] != "j0" {
			t.Fatalf("done 行直接返回保存的结果: %+v %v", res, err)
		}
		if e.store.creates != 0 {
			t.Fatal("不创建确认")
		}
	})
}

func TestGateInsertRace(t *testing.T) {
	args := json.RawMessage(`{"name":"全部","idempotency_key":"k1"}`)
	k := IdempotencyKey{userA, contract.ClientWebConsole, "crm.opportunity.export", "k1"}
	hash := func(t *testing.T, e *env) string {
		c, _ := e.reg.Snapshot().Capability("crm.opportunity.export")
		a, _ := prepareArgs(c, nil, args)
		return a.Hash
	}
	t.Run("concurrent pending", func(t *testing.T) {
		e := stdEnv(t)
		other := uuid.New()
		e.store.confs[other] = &PendingConfirmation{ID: other, Status: ConfirmationPending, ExpiresAt: e.now.Add(time.Minute)}
		h := hash(t, e)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: h, Status: IdempotencyConfirming, ConfirmationID: &other}
		}
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
		if confirmID(t, ce) != other {
			t.Fatal("返回已有确认")
		}
		if len(e.store.expired) != 1 || e.store.confs[e.store.expired[0]].Status != ConfirmationExpired {
			t.Fatal("刚创建的确认置为 expired")
		}
	})
	t.Run("concurrent done", func(t *testing.T) {
		e := stdEnv(t)
		h := hash(t, e)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: h, Status: IdempotencyDone, Result: json.RawMessage(`{"jobId":"j2"}`)}
		}
		res, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)
		if err != nil || !res.Replayed || res.Value.(map[string]any)["jobId"] != "j2" || len(e.store.expired) != 1 {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("concurrent rejected is replaced", func(t *testing.T) {
		e := stdEnv(t)
		old := uuid.New()
		e.store.confs[old] = &PendingConfirmation{ID: old, Status: ConfirmationRejected}
		h := hash(t, e)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: h, Status: IdempotencyConfirming, ConfirmationID: &old}
		}
		ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationRequired)
		id := confirmID(t, ce)
		if id == old || e.store.deletes != 1 || *e.store.idem[idemKey("crm", k)].ConfirmationID != id {
			t.Fatal("删除旧行后重新插入本次的行")
		}
	})
	t.Run("concurrent approved", func(t *testing.T) {
		e := stdEnv(t)
		other := uuid.New()
		e.store.confs[other] = &PendingConfirmation{ID: other, Status: ConfirmationApproved}
		h := hash(t, e)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: h, Status: IdempotencyConfirming, ConfirmationID: &other}
		}
		wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConfirmationPending)
	})
	t.Run("concurrent different args", func(t *testing.T) {
		e := stdEnv(t)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: "other", Status: IdempotencyDone}
		}
		wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeInvalidInput)
		if len(e.store.expired) != 1 {
			t.Fatal("刚创建的确认置为 expired")
		}
	})
	t.Run("concurrent in-flight execution", func(t *testing.T) {
		e := stdEnv(t)
		h := hash(t, e)
		e.store.onInsert = func(IdempotencyRow) *IdempotencyRow {
			return &IdempotencyRow{IdempotencyKey: k, ArgsHash: h, Status: IdempotencyPending}
		}
		wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", args)), contract.CodeConflict)
	})
}

func TestInvokeConfirmed(t *testing.T) {
	e := stdEnv(t)
	cid := uuid.New()
	res, err := e.reg.InvokeConfirmed(ctx, uiP(), "crm.opportunity.export", json.RawMessage(`{"idempotency_key":"k1","name":"全部"}`), cid)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(e.handled) != 1 {
		t.Fatal("跳过第 ⑦ 步直接执行")
	}
	call := e.handled[0]
	if call.IdempotencyKey != "k1" || call.ConfirmationID == nil || *call.ConfirmationID != cid || string(call.Args) != `{"name":"全部"}` {
		t.Fatalf("call %+v", call)
	}
	if _, err := e.reg.InvokeConfirmed(ctx, uiP(), "crm.opportunity.export", json.RawMessage(exportArgs), cid); err != nil {
		t.Fatal(err)
	}
	if e.handled[1].IdempotencyKey != "confirm:"+cid.String() {
		t.Fatalf("没有自带幂等键时用 confirm:<确认 ID>: %q", e.handled[1].IdempotencyKey)
	}
	// 权限以执行时为准
	e.decider.deny["crm.opportunity.export"] = true
	wantCode(t, err2(e.reg.InvokeConfirmed(ctx, uiP(), "crm.opportunity.export", json.RawMessage(exportArgs), cid)), contract.CodeForbidden)
	// 新快照下参数校验失败
	wantCode(t, err2(e.reg.InvokeConfirmed(ctx, uiP(), "crm.opportunity.export", json.RawMessage(`{"gone":1}`), cid)), contract.CodeInvalidInput)
}

func TestApprovalTypeCapability(t *testing.T) {
	e := stdEnv(t)
	res, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Value.(map[string]any)["status"] != "pending_approval" || len(e.handled) != 0 || len(e.approvals.calls) != 1 {
		t.Fatalf("Confirm = approval 创建审批实例，不调用 handler: %+v", res)
	}
	if e.approvals.calls[0].CapabilityID != "crm.opportunity.discount" {
		t.Fatal("审批收到 call")
	}
	// 确认执行时按 10.6.4 创建审批实例
	if _, err := e.reg.InvokeConfirmed(ctx, uiP(), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if len(e.approvals.calls) != 2 || len(e.handled) != 0 {
		t.Fatal("确认执行时创建审批实例")
	}
	// 流程调用：创建审批实例作为正常输出
	if _, err := e.reg.Invoke(ctx, wfP(userA, "crm"), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalTypeNeedsConfirmFirstOnMCP(t *testing.T) {
	s := mutationSpec("crm", "crm.opportunity.discount", contract.VerbAction)
	s.Confirm = contract.ConfirmApproval
	s.Risk = contract.RiskHigh
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s}})
	wantCode(t, err2(e.reg.Invoke(ctx, mcpP("app:crm:write"), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	if len(e.approvals.calls) != 0 {
		t.Fatal("先完成人工确认")
	}
}

func TestApprovalTypeWithoutStarter(t *testing.T) {
	s := mutationSpec("crm", "crm.opportunity.discount", contract.VerbAction)
	s.Confirm = contract.ConfirmApproval
	reg, err := New(Deps{Apps: &fakeApps{states: map[string]AppState{"crm": {Status: AppStatusActive, MCPStage: StageWrite}}}, Decider: &fakeDecider{}, Confirmations: newFakeStore()}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.PutApp(AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s}}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, err2(reg.Invoke(ctx, uiP(), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`))), contract.CodeUnavailable)
}

func TestGateEffectiveRisk(t *testing.T) {
	e := stdEnv(t)
	// 实际风险为 critical：确认记录升级风险并要求重新认证。
	e.risk.risks["crm.opportunity.export"] = contract.RiskCritical
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationRequired)
	c := e.store.confs[confirmID(t, ce)]
	if c.Risk != contract.RiskCritical || !c.RequiresReauth {
		t.Fatalf("实际风险: %+v", c)
	}
	// 返回 0：使用静态风险。
	e.risk.risks["crm.opportunity.export"] = 0
	ce = wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationRequired)
	if c := e.store.confs[confirmID(t, ce)]; c.Risk != contract.RiskHigh || c.RequiresReauth {
		t.Fatalf("静态风险: %+v", c)
	}
	// 评估失败：不创建确认（内部错误）。
	e.risk.err = errors.New("计划失败")
	if err := err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.export", json.RawMessage(exportArgs))); errCode(t, err) != contract.CodeInternal {
		t.Fatalf("%v", err)
	}
}

func TestInvokeApproved(t *testing.T) {
	e := stdEnv(t)
	key := "approval:" + uuid.New().String()
	// 审批通过后执行原能力的 handler（不再创建审批实例），幂等键为 approval:<实例 ID>
	res, err := e.reg.InvokeApproved(ctx, uiP(), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`), key)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(e.handled) != 1 || len(e.approvals.calls) != 0 {
		t.Fatalf("应执行 handler 而不创建审批：handled=%d approvals=%d", len(e.handled), len(e.approvals.calls))
	}
	call := e.handled[0]
	if call.IdempotencyKey != key || call.ConfirmationID != nil || string(call.Args) != `{"name":"x"}` {
		t.Fatalf("call %+v", call)
	}
	// 跳过人工确认（MCP 通道、高风险也不再确认）
	if _, err := e.reg.InvokeApproved(ctx, mcpP("app:crm:write"), "crm.opportunity.export", json.RawMessage(exportArgs), key); err != nil {
		t.Fatal(err)
	}
	if len(e.handled) != 2 {
		t.Fatal("跳过第 ⑦ 步")
	}
	// 权限以执行时为准
	e.decider.deny["crm.opportunity.discount"] = true
	wantCode(t, err2(e.reg.InvokeApproved(ctx, uiP(), "crm.opportunity.discount", json.RawMessage(`{"name":"x"}`), key)), contract.CodeForbidden)
	// 新快照下参数校验失败
	wantCode(t, err2(e.reg.InvokeApproved(ctx, uiP(), "crm.opportunity.export", json.RawMessage(`{"gone":1}`), key)), contract.CodeInvalidInput)
}

// Agent 通道发起的确认有效期 8 小时（ADR-244）：员工离开后回来仍能在对话里处理；其他通道仍为 10 分钟。
func TestGateAgentConfirmationTTL(t *testing.T) {
	e := stdEnv(t)
	p := agentPrincipal([]string{"crm.opportunity.export"}, "user")
	p.UserID = userA
	ce := wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.export", json.RawMessage(exportArgs))), contract.CodeConfirmationRequired)
	c := e.store.confs[confirmID(t, ce)]
	if !c.ExpiresAt.Equal(e.now.Add(8 * time.Hour)) {
		t.Fatalf("Agent 确认有效期 = %v，want 8h", c.ExpiresAt.Sub(e.now))
	}
}
