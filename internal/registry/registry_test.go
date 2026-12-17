package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func stdEnv(t *testing.T) *env {
	t.Helper()
	uiOnly := platformSpec("platform.confirmation.view", contract.KindQuery, 0)
	uiOnly.Expose = contract.Exposure{UI: true}
	uiOnly.Tier = contract.TierHidden
	notif := platformSpec("platform.notification.send", contract.KindMutation, contract.RiskMedium)
	mcpOnly := platformSpec("platform.catalog.search", contract.KindQuery, 0)
	mcpOnly.Expose = contract.Exposure{MCP: true}

	del := mutationSpec("crm", "crm.opportunity.delete", contract.VerbDelete)
	export := mutationSpec("crm", "crm.opportunity.export", contract.VerbExport)
	export.Kind = contract.KindJob
	export.DryRun = func(_ context.Context, call *contract.Call) (string, error) { return "将导出 37 条记录", nil }
	discount := mutationSpec("crm", "crm.opportunity.discount", contract.VerbAction)
	discount.Confirm = contract.ConfirmApproval
	decide := mutationSpec("crm", "crm.approval.decide", contract.VerbOther)
	decide.Risk = contract.RiskMedium
	secret := mutationSpec("crm", "crm.secret.set", contract.VerbOther)
	secret.Risk = contract.RiskHigh
	secret.Tier = contract.TierHidden
	secret.Expose = contract.Exposure{UI: true}

	return newEnv(t,
		[]contract.CapabilitySpec{
			platformSpec("platform.user.me", contract.KindQuery, 0),
			platformSpec("platform.user.create", contract.KindMutation, contract.RiskHigh),
			platformSpec("platform.confirmation.get", contract.KindQuery, 0),
			notif, uiOnly, mcpOnly,
		},
		AppCapabilities{App: "crm", SnapshotNo: 42, Specs: []contract.CapabilitySpec{
			querySpec("crm", "crm.opportunity.query"),
			mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate),
			del, export, discount, decide, secret,
		}, Aliases: map[string]map[string]string{"crm.opportunity.create": {"title": "name"}}},
		AppCapabilities{App: "hr", SnapshotNo: 1, Specs: []contract.CapabilitySpec{querySpec("hr", "hr.employee.query")}},
	)
}

var ctx = context.Background()

func TestNewRequiresDeps(t *testing.T) {
	if _, err := New(Deps{}, Options{}); err == nil {
		t.Fatal("缺少依赖应当失败")
	}
}

func TestInvokeSuccess(t *testing.T) {
	e := stdEnv(t)
	rctx := WithRequestInfo(ctx, RequestInfo{RequestID: "req-1", TraceID: "tr-1", IP: "10.0.0.1"})
	res, err := e.reg.Invoke(rctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"title":"甲","idempotency_key":"k1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Value.(map[string]any)["name"] != "甲" {
		t.Fatalf("结果 %v", res.Value)
	}
	if got := res.Meta["com.example.paas/snapshot"]; got == nil {
		t.Fatalf("_meta 快照: %v", res.Meta)
	} else if m := got.(map[string]any); m["app"] != "crm" || m["snapshot"] != int64(42) {
		t.Fatalf("_meta 快照: %v", m)
	}
	call := e.handled[0]
	if call.CapabilityID != "crm.opportunity.create" || string(call.Args) != `{"name":"甲"}` || call.IdempotencyKey != "k1" ||
		len(call.ArgsHash) != 64 || call.RequestID != "req-1" || call.SnapshotNo != 42 || call.ConfirmationID != nil || call.Principal.UserID != userA {
		t.Fatalf("call %+v", call)
	}
	if e.limiter.class != contract.RateWrite {
		t.Fatal("限流类别")
	}
	l := e.log.last(t)
	if l.Outcome != "ok" || l.CapabilityID != "crm.opportunity.create" || l.AppKey != "crm" || l.UserID != userA ||
		l.ClientID != contract.ClientWebConsole || l.Channel != contract.ChannelUI || l.IP != "10.0.0.1" || l.TraceID != "tr-1" || l.ErrorCode != "" {
		t.Fatalf("调用日志 %+v", l)
	}
}

func TestInvokeGeneratesRequestID(t *testing.T) {
	e := stdEnv(t)
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.user.me", nil); err != nil {
		t.Fatal(err)
	}
	if e.handled[0].RequestID == "" || e.handled[0].SnapshotNo != 0 {
		t.Fatalf("call %+v", e.handled[0])
	}
	res, _ := e.reg.Invoke(ctx, uiP(), "platform.user.me", nil)
	if len(res.Meta) != 0 {
		t.Fatal("平台能力没有快照 _meta")
	}
}

func TestStep1(t *testing.T) {
	e := stdEnv(t)
	_, err := e.reg.Invoke(ctx, nil, "platform.user.me", nil)
	wantCode(t, err, contract.CodeUnauthenticated)
	l := e.log.last(t)
	if l.Outcome != "error" || l.ErrorCode != contract.CodeUnauthenticated || l.UserID != uuid.Nil {
		t.Fatalf("被拒绝的调用也记录日志: %+v", l)
	}

	nf := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.nope", nil)), contract.CodeNotFound)
	// 能力不存在带 details.reason，前端据此按平台缺陷显示（ADR-041）
	if nf.Details["reason"] != ReasonCapabilityNotFound {
		t.Fatalf("能力不存在应带 details.reason: %+v", nf.Details)
	}
	// 仅界面能力
	for _, p := range []*contract.Principal{mcpP("platform:admin"), wfP(userA, "crm"), {UserID: userA, ClientID: contract.ClientAssistant, Channel: contract.ChannelAssistant}} {
		wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.confirmation.view", nil)), contract.CodeNotFound)
		wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.secret.set", json.RawMessage(`{"name":"x"}`))), contract.CodeNotFound)
	}
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.confirmation.view", nil); err != nil {
		t.Fatal(err)
	}
	// 仅 MCP 能力
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.catalog.search", nil)), contract.CodeNotFound)
	if _, err := e.reg.Invoke(ctx, mcpP("platform:read"), "platform.catalog.search", nil); err != nil {
		t.Fatal(err)
	}
	// 未知通道
	wantCode(t, err2(e.reg.Invoke(ctx, &contract.Principal{UserID: userA, Channel: "x"}, "platform.user.me", nil)), contract.CodeNotFound)
	if len(e.handled) != 2 {
		t.Fatal("handler 不应被调用")
	}
}

func err2(_ *contract.Result, err error) error { return err }

func TestStep2AppStatus(t *testing.T) {
	e := stdEnv(t)
	e.apps.states["crm"] = AppState{Status: "disabled", MCPStage: StageWrite}
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", nil)), contract.CodeUnavailable)
	// 平台能力不受应用状态影响
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.user.me", nil); err != nil {
		t.Fatal(err)
	}
	e.apps.err = errors.New("db down")
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", nil)), contract.CodeInternal)
	if strings.Contains(ce.Message, "db down") || ce.TraceID == "" {
		t.Fatalf("内部错误不暴露细节且带 traceId: %+v", ce)
	}
}

func TestStep2MCPStage(t *testing.T) {
	e := stdEnv(t)
	p := mcpP("app:crm:write")
	set := func(s MCPStage) { e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: s} }

	set(StageOff)
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	set(StageReadonly)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatal(err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	// 阶段只约束 MCP 通道
	if _, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.Invoke(ctx, wfP(userA, "crm"), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	// 客户端策略：实际 stage = min(应用, 客户端)
	set(StageWrite)
	e.apps.limit[p.ClientID] = StageReadonly
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	e.apps.limit[p.ClientID] = StageOff
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
}

func TestStep3Scope(t *testing.T) {
	e := stdEnv(t)
	ce := wantCode(t, err2(e.reg.Invoke(ctx, mcpP("app:crm:read"), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeInsufficientScope)
	if !strings.Contains(ce.Hint, "app:crm:write") {
		t.Fatalf("hint 写明需要的 scope: %+v", ce)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, mcpP("app:hr:admin"), "crm.opportunity.query", nil)), contract.CodeInsufficientScope)
	if _, err := e.reg.Invoke(ctx, mcpP("app:crm:write"), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	// 界面、助手、流程不受 scope 限制
	for _, p := range []*contract.Principal{uiP(), wfP(userA, "crm"), {UserID: userA, ClientID: contract.ClientAssistant, Channel: contract.ChannelAssistant}} {
		if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
			t.Fatalf("%s: %v", p.Channel, err)
		}
	}
}

func TestStep4InvalidInput(t *testing.T) {
	e := stdEnv(t)
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"bad":1}`))), contract.CodeInvalidInput)
	if len(ce.FieldErrors) != 2 {
		t.Fatalf("列出全部错误: %+v", ce.FieldErrors)
	}
	if len(e.handled) != 0 || e.limiter.calls != 0 || len(e.decider.calls) != 0 {
		t.Fatal("校验失败时不继续")
	}
}

func TestStep5Authorization(t *testing.T) {
	e := stdEnv(t)
	e.decider.deny["crm.opportunity.query"] = true
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", nil)), contract.CodeForbidden)
	e.decider.err = errors.New("boom")
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeInternal)
	e.decider.err = contract.Errorf(contract.CodeUnavailable, "权限缓存不可用")
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeUnavailable)
	if len(e.handled) != 0 {
		t.Fatal("handler 不应被调用")
	}
}

func TestStep5CapabilityAuthorizeFunc(t *testing.T) {
	q := querySpec("crm", "crm.opportunity.query")
	var gotArgs string
	q.Authorize = func(_ context.Context, p *contract.Principal, args json.RawMessage) error {
		gotArgs = string(args)
		if p.Channel != contract.ChannelUI {
			return contract.Errorf(contract.CodeForbidden, "只允许界面")
		}
		return nil
	}
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{q}})
	if _, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", json.RawMessage(`{"limit":3}`)); err != nil {
		t.Fatal(err)
	}
	if gotArgs != `{"limit":3}` {
		t.Fatalf("Authorize 收到归一化参数: %s", gotArgs)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, mcpP("app:crm:read"), "crm.opportunity.query", nil)), contract.CodeForbidden)
}

func TestStep5SystemWorkflowBoundary(t *testing.T) {
	e := stdEnv(t)
	sys := contract.SystemUserID
	e.decider.deny["crm.opportunity.query"] = true // 系统用户在本应用隐式 rol_admin，不经 Decider
	if _, err := e.reg.Invoke(ctx, wfP(sys, "crm"), "crm.opportunity.query", nil); err != nil {
		t.Fatal(err)
	}
	if len(e.decider.calls) != 0 {
		t.Fatal("system 在本应用内不经 Decider")
	}
	if _, err := e.reg.Invoke(ctx, wfP(sys, "crm"), "platform.notification.send", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatal(err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, wfP(sys, "crm"), "hr.employee.query", nil)), contract.CodeForbidden)
	wantCode(t, err2(e.reg.Invoke(ctx, wfP(sys, "crm"), "platform.user.me", nil)), contract.CodeForbidden)
	wantCode(t, err2(e.reg.Invoke(ctx, wfP(sys, ""), "crm.opportunity.query", nil)), contract.CodeForbidden)
	// run-as initiator：按用户本人权限，经 Decider，可以调用其他应用
	if _, err := e.reg.Invoke(ctx, wfP(userA, "crm"), "hr.employee.query", nil); err != nil {
		t.Fatal(err)
	}
}

func TestStep6RateLimit(t *testing.T) {
	e := stdEnv(t)
	e.limiter.deny = true
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", nil)), contract.CodeRateLimited)
	if ce.RetryAfterMs != 1500 || !ce.Retryable {
		t.Fatalf("%+v", ce)
	}
	if e.limiter.class != contract.RateRead {
		t.Fatal("限流类别")
	}
	before := e.limiter.calls
	if _, err := e.reg.Invoke(ctx, wfP(contract.SystemUserID, "crm"), "crm.opportunity.query", nil); err != nil {
		t.Fatal("system 不限流")
	}
	if e.limiter.calls != before {
		t.Fatal("system 不经限流器")
	}
}

func TestNoLimiterMeansUnlimited(t *testing.T) {
	reg, err := New(Deps{Apps: &fakeApps{}, Decider: &fakeDecider{}, Confirmations: newFakeStore()}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetPlatform([]contract.CapabilitySpec{platformSpec("platform.user.me", contract.KindQuery, 0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Invoke(ctx, uiP(), "platform.user.me", nil); err != nil {
		t.Fatal(err)
	}
}

func TestStep8HandlerErrors(t *testing.T) {
	mk := func(id string, h func(context.Context, *contract.Call) (*contract.Result, error)) contract.CapabilitySpec {
		s := querySpec("crm", id)
		s.Handler = h
		return s
	}
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{
		mk("crm.a.contract", func(context.Context, *contract.Call) (*contract.Result, error) {
			return nil, fmt.Errorf("包装: %w", contract.Errorf(contract.CodeRecordLocked, "记录处于审批锁定中"))
		}),
		mk("crm.a.plain", func(context.Context, *contract.Call) (*contract.Result, error) {
			return nil, errors.New("pq: secret")
		}),
		mk("crm.a.panic", func(context.Context, *contract.Call) (*contract.Result, error) { panic("boom") }),
		mk("crm.a.nil", func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil }),
		mk("crm.a.badout", func(context.Context, *contract.Call) (*contract.Result, error) {
			return &contract.Result{Value: map[string]any{"id": 1}}, nil
		}),
		mk("crm.a.deadline", func(context.Context, *contract.Call) (*contract.Result, error) {
			return nil, context.DeadlineExceeded
		}),
	}})
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.a.contract", nil)), contract.CodeRecordLocked)
	for _, id := range []string{"crm.a.plain", "crm.a.panic", "crm.a.nil", "crm.a.badout"} {
		rctx := WithRequestInfo(ctx, RequestInfo{RequestID: "r9"})
		ce := wantCode(t, err2(e.reg.Invoke(rctx, uiP(), id, nil)), contract.CodeInternal)
		if ce.Message != "内部错误" || ce.TraceID != "r9" {
			t.Fatalf("%s: %+v", id, ce)
		}
	}
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "crm.a.deadline", nil)), contract.CodeUnavailable)
	if !ce.Retryable {
		t.Fatal("超时可重试")
	}
	if l := e.log.last(t); l.ErrorCode != contract.CodeUnavailable || l.Outcome != "error" {
		t.Fatalf("%+v", l)
	}
}

func TestInvokeDoesNotMutateSharedError(t *testing.T) {
	shared := contract.Errorf(contract.CodeInternal, "内部错误")
	s := querySpec("crm", "crm.a.x")
	s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { return nil, shared }
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s}})
	_, _ = e.reg.Invoke(WithRequestInfo(ctx, RequestInfo{RequestID: "r1"}), uiP(), "crm.a.x", nil)
	if shared.TraceID != "" {
		t.Fatal("不得修改 handler 返回的错误对象")
	}
}

func TestSnapshotReplacement(t *testing.T) {
	e := stdEnv(t)
	old := e.reg.Snapshot()
	if err := e.reg.PutApp(AppCapabilities{App: "crm", SnapshotNo: 43, Specs: []contract.CapabilitySpec{querySpec("crm", "crm.lead.query")}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := old.Capability("crm.opportunity.query"); !ok {
		t.Fatal("旧快照不可变")
	}
	cur := e.reg.Snapshot()
	if _, ok := cur.Capability("crm.opportunity.query"); ok {
		t.Fatal("新快照替换了应用能力")
	}
	if no, _ := cur.AppSnapshotNo("crm"); no != 43 {
		t.Fatal("快照号")
	}
	if id, ok := cur.Resolve("crm", "confirmation_get"); !ok || id != ConfirmationGetID {
		t.Fatal("重建后应用端点仍有 confirmation_get")
	}
	if _, ok := cur.Capability("hr.employee.query"); !ok {
		t.Fatal("其他应用不受影响")
	}
	// 失败时保留原快照
	if err := e.reg.PutApp(AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{querySpec("hr", "hr.x.query")}}); err == nil {
		t.Fatal("应当失败")
	}
	if e.reg.Snapshot() != cur {
		t.Fatal("失败时不替换")
	}
	e.reg.RemoveApp("crm")
	if _, ok := e.reg.Snapshot().Capability("crm.lead.query"); ok {
		t.Fatal("RemoveApp")
	}
	if err := e.reg.SetPlatform([]contract.CapabilitySpec{querySpec("crm", "crm.x.query")}); err == nil {
		t.Fatal("平台集合不接受应用能力")
	}
	if err := e.reg.SetPlatform([]contract.CapabilitySpec{platformSpec("platform.user.me", contract.KindQuery, 0)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.reg.Snapshot().Capability("hr.employee.query"); !ok {
		t.Fatal("替换平台能力保留应用")
	}
}

func TestInvokeBindsSnapshotAtStart(t *testing.T) {
	e := stdEnv(t)
	s := querySpec("crm", "crm.opportunity.query")
	s.Handler = func(_ context.Context, call *contract.Call) (*contract.Result, error) {
		// handler 执行期间快照被替换
		if err := e.reg.PutApp(AppCapabilities{App: "crm", SnapshotNo: 99, Specs: []contract.CapabilitySpec{querySpec("crm", "crm.lead.query")}}); err != nil {
			return nil, err
		}
		return &contract.Result{Value: map[string]any{"id": "x"}}, nil
	}
	if err := e.reg.PutApp(AppCapabilities{App: "crm", SnapshotNo: 50, Specs: []contract.CapabilitySpec{s}}); err != nil {
		t.Fatal(err)
	}
	res, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.query", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Meta["com.example.paas/snapshot"].(map[string]any)["snapshot"] != int64(50) {
		t.Fatal("结果按调用开始时绑定的快照")
	}
}

func TestListFor(t *testing.T) {
	e := stdEnv(t)
	e.decider.deny["crm.opportunity.delete"] = true
	caps, err := e.reg.ListFor(ctx, uiP(), "crm")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, c := range caps {
		ids[c.ID] = true
	}
	if !ids["crm.opportunity.query"] || !ids["crm.secret.set"] || ids["crm.opportunity.delete"] || ids["platform.user.me"] || ids["hr.employee.query"] {
		t.Fatalf("按应用过滤、按权限裁剪: %v", ids)
	}
	all, _ := e.reg.ListFor(ctx, uiP(), "")
	ids = map[string]bool{}
	for _, c := range all {
		ids[c.ID] = true
	}
	if !ids["platform.user.me"] || !ids["hr.employee.query"] || ids["platform.catalog.search"] {
		t.Fatalf("全部（界面通道不含仅 MCP 能力）: %v", ids)
	}
	mcp, _ := e.reg.ListFor(ctx, mcpP(), "crm")
	for _, c := range mcp {
		if c.ID == "crm.secret.set" {
			t.Fatal("MCP 通道不含仅界面能力")
		}
	}
	if got, _ := e.reg.ListFor(ctx, uiP(), "nope"); len(got) != 0 {
		t.Fatal("未知应用")
	}
	e.decider.err = errors.New("x")
	if _, err := e.reg.ListFor(ctx, uiP(), "crm"); err == nil {
		t.Fatal("Decider 错误")
	}
	if _, err := e.reg.ListFor(ctx, nil, "crm"); errCode(t, err) != contract.CodeUnauthenticated {
		t.Fatal("未认证")
	}
	sysCaps, _ := e.reg.ListFor(ctx, wfP(contract.SystemUserID, "crm"), "")
	for _, c := range sysCaps {
		if c.App != "crm" && c.ID != "platform.notification.send" {
			t.Fatalf("system 流程只列出本应用能力: %s", c.ID)
		}
	}
}

var _ = time.Second

func TestRequestInfoRoundTrip(t *testing.T) {
	if (RequestInfoFrom(ctx) != RequestInfo{}) {
		t.Fatal("零值")
	}
	in := RequestInfo{RequestID: "r", TraceID: "t", IP: "1.2.3.4"}
	if RequestInfoFrom(WithRequestInfo(ctx, in)) != in {
		t.Fatal("往返")
	}
}

func TestReverseAPIGroup(t *testing.T) {
	if ReverseAPIGroup("paas.example.com") != "com.example.paas" {
		t.Fatal("反转组名")
	}
}
