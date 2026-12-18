package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func newConfirmation(user uuid.UUID, client, capability string, args string) *PendingConfirmation {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return &PendingConfirmation{
		ID: uuid.Must(uuid.NewV7()), UserID: user, ClientID: client, Scopes: []string{"platform:admin"}, Channel: contract.ChannelMCP,
		CapabilityID: capability, Args: json.RawMessage(args), ArgsHash: hashOf([]byte(args)), Risk: contract.RiskHigh,
		Status: ConfirmationPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
	}
}

func TestConfirmStoreConfirmations(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "client-1", "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k1"}`)
	c.SnapshotNo, c.Preview, c.RequiresReauth = 42, "将删除 1 条记录", true
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != c.UserID || got.ClientID != "client-1" || got.Channel != contract.ChannelMCP || got.SnapshotNo != 42 ||
		got.Preview != c.Preview || got.Risk != contract.RiskHigh || !got.RequiresReauth || got.Status != ConfirmationPending ||
		!got.ExpiresAt.Equal(c.ExpiresAt) || len(got.Scopes) != 1 {
		t.Fatalf("roundtrip: %+v", got)
	}
	var args map[string]any
	_ = json.Unmarshal(got.Args, &args)
	if args["idempotency_key"] != "k1" {
		t.Fatalf("冻结参数: %s", got.Args)
	}
	if g, err := e.svc.GetConfirmation(ctx, uuid.New()); g != nil || err != nil {
		t.Fatalf("不存在: %v %v", g, err)
	}
	// 平台能力：snapshot 为空
	p := newConfirmation(e.admin.UserID, "client-1", "platform.user.create", `{}`)
	if err := e.svc.CreateConfirmation(ctx, p); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.pending_confirmation WHERE id = $1 AND snapshot_no IS NULL AND preview IS NULL`, p.ID); n != 1 {
		t.Fatal("平台能力 snapshot_no / preview 应为 NULL")
	}
	if err := e.svc.ExpireConfirmation(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := e.svc.GetConfirmation(ctx, c.ID); g.Status != ConfirmationExpired {
		t.Fatalf("expire: %s", g.Status)
	}
	// 只把 pending 置为 expired
	e.exec(t, `UPDATE platform.pending_confirmation SET status = 'executed' WHERE id = $1`, p.ID)
	_ = e.svc.ExpireConfirmation(ctx, p.ID)
	if g, _ := e.svc.GetConfirmation(ctx, p.ID); g.Status != ConfirmationExecuted {
		t.Fatal("非 pending 不应被置为 expired")
	}
}

func TestConfirmStoreIdempotency(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	app := e.newAppWithSysTables(t)
	for _, a := range []string{"", app} {
		key := IdempotencyKey{PrincipalID: e.admin.UserID, ClientID: "c", CapabilityID: "x.y.z", Key: uniq("k")}
		if r, err := e.svc.GetIdempotency(ctx, a, key); r != nil || err != nil {
			t.Fatalf("[%s] 不存在: %v %v", a, r, err)
		}
		conf1, conf2 := uuid.New(), uuid.New()
		row := IdempotencyRow{IdempotencyKey: key, ArgsHash: "h1", Status: IdempotencyConfirming, ConfirmationID: &conf1}
		if ex, err := e.svc.InsertConfirmingIdempotency(ctx, a, row); ex != nil || err != nil {
			t.Fatalf("[%s] 首次插入: %v %v", a, ex, err)
		}
		row2 := row
		row2.ConfirmationID, row2.ArgsHash = &conf2, "h2"
		ex, err := e.svc.InsertConfirmingIdempotency(ctx, a, row2)
		if err != nil || ex == nil || *ex.ConfirmationID != conf1 || ex.ArgsHash != "h1" || ex.Status != IdempotencyConfirming {
			t.Fatalf("[%s] 已有行: %+v %v", a, ex, err)
		}
		got, err := e.svc.GetIdempotency(ctx, a, key)
		if err != nil || got == nil || *got.ConfirmationID != conf1 {
			t.Fatalf("[%s] get: %+v %v", a, got, err)
		}
		// confirmation_id 不同的不删除
		if err := e.svc.DeleteIdempotency(ctx, a, key, conf2); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.svc.GetIdempotency(ctx, a, key); got == nil {
			t.Fatalf("[%s] 不应删除", a)
		}
		if err := e.svc.DeleteIdempotency(ctx, a, key, conf1); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.svc.GetIdempotency(ctx, a, key); got != nil {
			t.Fatalf("[%s] 应删除", a)
		}
	}
}

type fakeInvoker struct {
	mu    sync.Mutex
	calls []struct {
		p    contract.Principal
		id   string
		args string
		conf uuid.UUID
	}
	res *contract.Result
	err error
}

func (f *fakeInvoker) InvokeConfirmed(_ context.Context, p *contract.Principal, id string, args json.RawMessage, conf uuid.UUID) (*contract.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, struct {
		p    contract.Principal
		id   string
		args string
		conf uuid.UUID
	}{*p, id, string(args), conf})
	return f.res, f.err
}

type fakeCatalog map[string]CapabilityInfo

func (f fakeCatalog) CapabilityInfo(id string) (CapabilityInfo, bool) { c, ok := f[id]; return c, ok }

func confirmEnv(t *testing.T, inv *fakeInvoker) *testEnv {
	return newTestEnv(t, func(d *Deps) {
		d.Confirmed = inv
		d.Catalog = fakeCatalog{"crm.opportunity.delete": {Title: "删除商机", App: "crm", Input: json.RawMessage(`{"type":"object"}`)}}
	})
}

func TestConfirmationGet(t *testing.T) {
	e := confirmEnv(t, &fakeInvoker{})
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent-1", "crm.opportunity.delete", `{"id":"r1"}`)
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	owner := &contract.Principal{UserID: e.admin.UserID, ClientID: "agent-1", Channel: contract.ChannelMCP, Scopes: []string{"platform:read"}}
	res := e.mustInvoke(t, owner, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	if res["status"] != "pending" || res["capabilityId"] != "crm.opportunity.delete" {
		t.Fatalf("get: %v", res)
	}
	// 应用端点（只有该应用的 scope）
	appScoped := *owner
	appScoped.Scopes = []string{"app:crm:read"}
	e.mustInvoke(t, &appScoped, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	appScoped.Scopes = []string{"app:oa:write"}
	_, err := e.invoke(t, &appScoped, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	// client 或用户不同
	other := *owner
	other.ClientID = "agent-2"
	_, err = e.invoke(t, &other, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	other = *owner
	other.UserID = uuid.New()
	_, err = e.invoke(t, &other, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	// 过期在读取时判定
	e.exec(t, `UPDATE platform.pending_confirmation SET expires_at = now() - interval '1 second' WHERE id = $1`, c.ID)
	if res := e.mustInvoke(t, owner, "platform.confirmation.get", map[string]any{"id": c.ID.String()}); res["status"] != "expired" {
		t.Fatalf("过期: %v", res)
	}
}

func TestConfirmationViewAndDecide(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"id": "r1", "row_version": 3, "name": "大客户"}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent-1", "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k9"}`)
	c.Preview = "将删除 1 条记录"
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	ui := principal(e.admin.UserID)
	v := e.mustInvoke(t, ui, "platform.confirmation.view", map[string]any{"id": c.ID.String()})
	if v["title"] != "删除商机" || v["app"] != "crm" || v["risk"] != "high" || v["preview"] != c.Preview || v["clientName"] != "agent-1" {
		t.Fatalf("view: %v", v)
	}
	// 只有界面会话、只有发起人
	mcp := *ui
	mcp.Channel = contract.ChannelAssistant
	_, err := e.invoke(t, &mcp, "platform.confirmation.view", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeNotFound) // 非界面通道视为不存在（第 10.12 节）
	_, err = e.invoke(t, principal(uuid.New()), "platform.confirmation.view", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, principal(uuid.New()), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	wantCode(t, err, contract.CodeForbidden)

	res := e.mustInvoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if res["status"] != "executed" {
		t.Fatalf("decide: %v", res)
	}
	if len(inv.calls) != 1 {
		t.Fatal("应执行一次")
	}
	call := inv.calls[0]
	if call.p.UserID != e.admin.UserID || call.p.ClientID != "agent-1" || call.p.Channel != contract.ChannelMCP || call.conf != c.ID ||
		call.id != "crm.opportunity.delete" || len(call.p.Scopes) != 1 {
		t.Fatalf("冻结的 Principal / 参数不对: %+v", call)
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.args), &args)
	if args["idempotency_key"] != "k9" {
		t.Fatalf("冻结参数应带幂等键: %s", call.args)
	}
	got, _ := e.svc.GetConfirmation(ctx, c.ID)
	var stored map[string]any
	_ = json.Unmarshal(got.Result, &stored)
	if got.Status != ConfirmationExecuted || got.DecidedAt == nil || stored["id"] != "r1" || stored["name"] != nil {
		t.Fatalf("结果只保存标识性字段: %s %s", got.Status, got.Result)
	}
	// 重复点击
	_, err = e.invoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	wantCode(t, err, contract.CodeConflict)
	if len(inv.calls) != 1 {
		t.Fatal("重复点击不应再次执行")
	}
	// confirmation.get 返回结果
	owner := &contract.Principal{UserID: e.admin.UserID, ClientID: "agent-1", Channel: contract.ChannelMCP, Scopes: []string{"platform:read"}}
	if r := e.mustInvoke(t, owner, "platform.confirmation.get", map[string]any{"id": c.ID.String()}); r["result"].(map[string]any)["id"] != "r1" {
		t.Fatalf("get 结果: %v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.confirmation.decide' AND args->>'id' = $1`, c.ID.String()); n != 1 {
		t.Fatal("决定应写审计")
	}
}

func TestConfirmationRejectExpireFailReauth(t *testing.T) {
	inv := &fakeInvoker{err: contract.Errorf(contract.CodeInvalidInput, "参数在新快照下无效")}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	ui := principal(e.admin.UserID)
	decide := func(c *PendingConfirmation, d string) (*contract.Result, error) {
		return e.invoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": d})
	}
	rej := newConfirmation(e.admin.UserID, "a", "crm.opportunity.delete", `{}`)
	_ = e.svc.CreateConfirmation(ctx, rej)
	if res, err := decide(rej, "reject"); err != nil || mustJSON(t, res.Value)["status"] != "rejected" {
		t.Fatalf("reject: %v %v", res, err)
	}
	if len(inv.calls) != 0 {
		t.Fatal("拒绝不应执行")
	}
	exp := newConfirmation(e.admin.UserID, "a", "crm.opportunity.delete", `{}`)
	exp.ExpiresAt = time.Now().Add(-time.Second)
	_ = e.svc.CreateConfirmation(ctx, exp)
	_, err := decide(exp, "approve")
	wantCode(t, err, contract.CodeConflict)

	fail := newConfirmation(e.admin.UserID, "a", "crm.opportunity.delete", `{}`)
	_ = e.svc.CreateConfirmation(ctx, fail)
	res, err := decide(fail, "approve")
	if err != nil {
		t.Fatal(err)
	}
	if m := mustJSON(t, res.Value); m["status"] != "failed" || m["error"].(map[string]any)["code"] != "invalid_input" {
		t.Fatalf("执行失败: %v", m)
	}
	if g, _ := e.svc.GetConfirmation(ctx, fail.ID); g.Status != ConfirmationFailed {
		t.Fatalf("状态: %s", g.Status)
	}

	// critical：auth_time 超过 5 分钟需要重新认证，状态保持 pending
	crit := newConfirmation(e.admin.UserID, "a", "crm.opportunity.delete", `{}`)
	crit.RequiresReauth = true
	_ = e.svc.CreateConfirmation(ctx, crit)
	old := *ui
	old.AuthTime = time.Now().Add(-6 * time.Minute)
	_, err = e.invoke(t, &old, "platform.confirmation.decide", map[string]any{"id": crit.ID.String(), "decision": "approve"})
	ce := asErr(t, err)
	if ce.Code != contract.CodeForbidden || ce.Details["reauthRequired"] != true {
		t.Fatalf("应要求重新认证: %+v", ce)
	}
	if v := e.mustInvoke(t, &old, "platform.confirmation.view", map[string]any{"id": crit.ID.String()}); v["reauthRequired"] != true {
		t.Fatalf("view 应提示重新认证: %v", v)
	}
	if g, _ := e.svc.GetConfirmation(ctx, crit.ID); g.Status != ConfirmationPending {
		t.Fatal("未重新认证时保持 pending")
	}
	// 拒绝不需要重新认证
	if _, err := e.invoke(t, &old, "platform.confirmation.decide", map[string]any{"id": crit.ID.String(), "decision": "reject"}); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmationNoInvoker(t *testing.T) {
	e := newTestEnv(t)
	c := newConfirmation(e.admin.UserID, "a", "platform.user.create", `{}`)
	_ = e.svc.CreateConfirmation(context.Background(), c)
	res, err := e.invoke(t, principal(e.admin.UserID), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if err != nil {
		t.Fatal(err)
	}
	if m := mustJSON(t, res.Value); m["status"] != "failed" {
		t.Fatalf("%v", m)
	}
}

func TestCleanupConfirmations(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	app := e.newAppWithSysTables(t)
	mk := func(capability, args, status string, decidedAgo, expiresAgo time.Duration) *PendingConfirmation {
		c := newConfirmation(e.admin.UserID, "a", capability, args)
		if err := e.svc.CreateConfirmation(ctx, c); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `UPDATE platform.pending_confirmation SET status = $2, decided_at = now() - $3::interval, expires_at = now() - $4::interval WHERE id = $1`,
			c.ID, status, decidedAgo.String(), expiresAgo.String())
		return c
	}
	stalePending := mk(app+".obj.delete", `{}`, "pending", 0, time.Second)
	doneApp := mk(app+".obj.delete", `{"idempotency_key":"kk"}`, "approved", 6*time.Minute, -time.Minute)
	donePlat := mk("platform.user.create", `{}`, "approved", 6*time.Minute, -time.Minute)
	lost := mk("platform.user.update", `{}`, "approved", 6*time.Minute, -time.Minute)
	fresh := mk("platform.user.update", `{}`, "approved", time.Minute, -time.Minute)
	oldDone := mk("platform.user.update", `{}`, "executed", 25*time.Hour, 25*time.Hour)
	oldExpired := mk("platform.user.update", `{}`, "expired", 0, 25*time.Hour)

	// 应用幂等表中已 done（请求自带的幂等键）；平台幂等表中已 done（confirm:<id>）
	_, err := e.svc.InsertConfirmingIdempotency(ctx, app, IdempotencyRow{IdempotencyKey: IdempotencyKey{PrincipalID: e.admin.UserID, ClientID: "a",
		CapabilityID: doneApp.CapabilityID, Key: "kk"}, ArgsHash: "h", Status: IdempotencyConfirming, ConfirmationID: &doneApp.ID})
	if err != nil {
		t.Fatal(err)
	}
	names := "app_" + app + "_sys"
	e.execApp(t, app, `UPDATE `+names+`.idempotency SET status = 'done', result = '{"id":"r7"}' WHERE key = 'kk'`)
	e.exec(t, `INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, result, created_at)
VALUES ($1, 'a', 'platform.user.create', $2, 'h', 'done', '{"id":"u1"}', now())`, e.admin.UserID, "confirm:"+donePlat.ID.String())

	stats, err := e.svc.CleanupConfirmations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check := func(c *PendingConfirmation, status string, result string) {
		t.Helper()
		g, err := e.svc.GetConfirmation(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == "" {
			if g != nil {
				t.Errorf("%s 应已删除", c.CapabilityID)
			}
			return
		}
		if g == nil || g.Status != ConfirmationStatus(status) {
			t.Errorf("%s 状态 = %v, want %s", c.CapabilityID, g, status)
			return
		}
		if result != "" && string(g.Result) != result {
			t.Errorf("%s result = %s, want %s", c.CapabilityID, g.Result, result)
		}
	}
	check(stalePending, "expired", "")
	check(doneApp, "executed", `{"id": "r7"}`)
	check(donePlat, "executed", `{"id": "u1"}`)
	check(lost, "failed", "")
	check(fresh, "approved", "")
	check(oldDone, "", "")
	check(oldExpired, "", "")
	if stats.Expired < 1 || stats.Recovered < 2 || stats.Failed < 1 || stats.Deleted < 2 {
		t.Fatalf("stats: %+v", stats)
	}
	var lostRes map[string]any
	g, _ := e.svc.GetConfirmation(ctx, lost.ID)
	_ = json.Unmarshal(g.Result, &lostRes)
	if lostRes["message"] != "执行中断，请重新发起" {
		t.Fatalf("失败原因: %s", g.Result)
	}
}

func TestCleanupIdempotency(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	app := e.newAppWithSysTables(t)
	// 能力 ID 每次唯一：上次运行（-count>1）保留的 'new' 行不影响计数与主键
	capID := "platform." + uniq("x")
	e.exec(t, `INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ($1, 'c', $2, 'old', 'h', 'done', now() - interval '25 hours'), ($1, 'c', $2, 'new', 'h', 'done', now())`, e.admin.UserID, capID)
	e.execApp(t, app, `INSERT INTO app_`+app+`_sys.idempotency (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ('`+e.admin.UserID.String()+`', 'c', 'x', 'old', 'h', 'done', now() - interval '25 hours')`)
	if err := e.svc.CleanupIdempotency(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.idempotency WHERE capability_id = $1`, capID); n != 1 {
		t.Fatalf("平台幂等行 = %d", n)
	}
	if r, _ := e.svc.GetIdempotency(ctx, app, IdempotencyKey{PrincipalID: e.admin.UserID, ClientID: "c", CapabilityID: "x", Key: "old"}); r != nil {
		t.Fatal("应用幂等行应清理")
	}
	// 测试环境的幂等行（app_<key>_test_sys.idempotency）同样清理
	ref := e.addTestEnv(t, app)
	tn, _ := store.AppNamesFor(ref)
	e.execApp(t, ref, `INSERT INTO `+tn.SysSchema+`.idempotency (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ('`+e.admin.UserID.String()+`', 'c', 'x', 'old', 'h', 'done', now() - interval '25 hours')`)
	if err := e.svc.CleanupIdempotency(ctx); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.svc.GetIdempotency(ctx, ref, IdempotencyKey{PrincipalID: e.admin.UserID, ClientID: "c", CapabilityID: "x", Key: "old"}); r != nil {
		t.Fatal("测试环境幂等行应清理")
	}
}

// 第 6.20.3 节：pending_confirmation.env 冻结环境，确认后在该环境中执行；confirmation_get 只返回调用端点所在环境的确认。
func TestConfirmationTestEnv(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent-1", "crm.opportunity.delete", `{"id":"r1"}`)
	c.Env = contract.EnvTest
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil || got.Env != contract.EnvTest {
		t.Fatalf("%v %+v", err, got)
	}
	prodEP := &contract.Principal{UserID: e.admin.UserID, ClientID: "agent-1", Channel: contract.ChannelMCP, Scopes: []string{"app:crm:read"}}
	_, err = e.invoke(t, prodEP, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	wantCode(t, err, contract.CodeNotFound)
	testEP := *prodEP
	testEP.Env = contract.EnvTest
	e.mustInvoke(t, &testEP, "platform.confirmation.get", map[string]any{"id": c.ID.String()})
	e.mustInvoke(t, principal(e.admin.UserID), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if len(inv.calls) != 1 || inv.calls[0].p.Env != contract.EnvTest {
		t.Fatalf("确认后在冻结的环境中执行：%+v", inv.calls)
	}
}

// ChannelAgent 的确认必须冻结 allowedCaps 与 agentOrigin：确认后重跑管道仍通过 ①′ 与来源判定（第 20.4.5 节）。
func TestConfirmationFreezesAgentPrincipal(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	c := newConfirmation(e.admin.UserID, "agent:task-1", "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-agent"}`)
	c.Channel = contract.ChannelAgent
	c.AllowedCaps = []string{"crm.opportunity.delete", "crm.opportunity.query"}
	c.AgentOrigin = contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Channel != contract.ChannelAgent || len(got.AllowedCaps) != 2 || got.AllowedCaps[0] != "crm.opportunity.delete" || got.AgentOrigin != contract.AgentOriginUserDirective {
		t.Fatalf("冻结 Agent 字段 roundtrip: %+v", got)
	}
	ui := principal(e.admin.UserID)
	res := e.mustInvoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if res["status"] != "executed" || len(inv.calls) != 1 {
		t.Fatalf("decide: %v / %d", res, len(inv.calls))
	}
	call := inv.calls[0]
	if call.p.Channel != contract.ChannelAgent || call.p.ClientID != "agent:task-1" ||
		len(call.p.AllowedCaps) != 2 || call.p.AllowedCaps[0] != "crm.opportunity.delete" || call.p.AgentOrigin != contract.AgentOriginUserDirective {
		t.Fatalf("确认后冻结的 Agent Principal 丢失字段: %+v", call.p)
	}
}

// 审计 H4：Agent 任务取消/离开 waiting_approval 后，其冻结确认必须失效，确认页不得再执行副作用。
func TestAgentConfirmationInvalidatedWhenTaskCancelled(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h4conf_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-h4"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	// 取消任务：冻结确认应被置为 expired。
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil || got == nil || got.Status != ConfirmationExpired {
		t.Fatalf("取消后确认应 expired: %+v %v", got, err)
	}
	// 确认页再批准：conflict（已处理/过期），不执行冻结调用。
	ui := principal(user)
	if _, err := e.invoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"}); err == nil {
		t.Fatal("任务取消后确认不得再执行")
	}
	if len(inv.calls) != 0 {
		t.Fatalf("任务取消后不得执行副作用，invoker 调用数 = %d", len(inv.calls))
	}
	// 防御：即使绕过状态更新（手工把确认改回 pending、任务保持 cancelled），执行侧也应拒绝。
	e.exec(t, `UPDATE platform.pending_confirmation SET status = 'pending', expires_at = now() + interval '10 minutes' WHERE id = $1`, c.ID)
	if _, err := e.invoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"}); err != nil {
		t.Fatalf("decide 应返回结果（failed）: %v", err)
	}
	if len(inv.calls) != 0 {
		t.Fatalf("任务非 waiting_approval 时执行侧必须拒绝：invoker 调用数 = %d", len(inv.calls))
	}
}

// 审计 H4：审批路径——任务取消/离开 waiting_approval 后，审批通过也不得执行冻结调用。
func TestAgentApprovalExecutionGuard(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h4appr_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-123"},
	}); err != nil {
		t.Fatal(err)
	}
	clientID := "agent:" + task.ID.String()
	if err := e.svc.ValidateAgentApprovalExecution(ctx, clientID, "appr-123"); err != nil {
		t.Fatalf("任务仍在等待该审批时应放行: %v", err)
	}
	if err := e.svc.ValidateAgentApprovalExecution(ctx, clientID, "appr-other"); err == nil {
		t.Fatal("审批实例不匹配应拒绝")
	}
	if err := e.svc.ValidateAgentApprovalExecution(ctx, "agent-1", "appr-123"); err != nil {
		t.Fatalf("非 agent:<uuid> client 应放行: %v", err)
	}
	// 等待 TTL 已过（维护扫描尚未执行）：即使仍 waiting_approval 且 id 匹配也不得执行（审计 H4-1）。
	e.exec(t, `UPDATE platform.agent_task SET waiting_for = jsonb_set(waiting_for, '{expiresAt}', '"2020-01-01T00:00:00Z"') WHERE id = $1`, task.ID)
	if err := e.svc.ValidateAgentApprovalExecution(ctx, clientID, "appr-123"); err == nil {
		t.Fatal("等待审批已超时应拒绝执行")
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ValidateAgentApprovalExecution(ctx, clientID, "appr-123"); err == nil {
		t.Fatal("任务取消后审批执行必须拒绝")
	}
}

// 审计 H4：确认到期/被拒绝后，任务不应继续等满 waiting_approval 的 24h；维护扫描应转 blocked 并同步确认 expired。
func TestAgentWaitingApprovalExpiresWithConfirmation(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"ok": true}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h4exp_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-exp"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	// 确认过期（10m），任务 waiting_approval TTL 24h 尚未到；维护扫描应让任务转 blocked 并给出业务提示。
	e.exec(t, `UPDATE platform.pending_confirmation SET expires_at = now() - interval '1 minute' WHERE id = $1`, c.ID)
	// 共用测试部署里其他用例可能留下已过期的 waiting_* 任务；扫描上限不能小于这些遗留数量，
	// 否则本用例的任务会被 LIMIT 挤出，出现“测试顺序/时序相关”的假失败。
	ids, err := e.svc.ExpireWaitingTasks(ctx, 100)
	if err != nil {
		t.Fatalf("ExpireWaitingTasks: %v", err)
	}
	found := false
	for _, id := range ids {
		if id == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("ExpireWaitingTasks 应包含确认过期的任务: %v", ids)
	}
	got, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != TaskBlocked || got.Error == nil || got.Error.Reason != ReasonTimeout || !strings.Contains(got.Error.Message, "确认已过期") {
		t.Fatalf("应 blocked(timeout) 且提示确认过期: state=%s err=%+v", got.State, got.Error)
	}
	conf, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conf.Status != ConfirmationExpired {
		t.Fatalf("确认应同步为 expired: %s", conf.Status)
	}
	if len(inv.calls) != 0 {
		t.Fatalf("过期确认不得执行副作用: invoker=%d", len(inv.calls))
	}
}

// 审计 H4-1：确认执行侧同样校验任务等待 TTL；等待已过期但确认未过期时批准也不得执行。
func TestAgentConfirmationExecutionRejectedAfterWaitingExpiry(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"ok": true}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h4ttl_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-ttl"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	// 任务等待 TTL 已过期（确认本身仍有效）。
	e.exec(t, `UPDATE platform.agent_task SET waiting_for = jsonb_set(waiting_for, '{expiresAt}', '"2020-01-01T00:00:00Z"') WHERE id = $1`, task.ID)
	ui := principal(user)
	res, err := e.invoke(t, ui, "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"})
	if err != nil {
		t.Fatalf("decide 应返回结果: %v", err)
	}
	_ = res
	if len(inv.calls) != 0 {
		t.Fatalf("任务等待已过期时确认不得执行副作用: invoker=%d", len(inv.calls))
	}
	conf, err := e.svc.GetConfirmation(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conf.Status != ConfirmationFailed {
		t.Fatalf("确认应标记 failed: %s", conf.Status)
	}
}

// 审计 H4-2：确认允许并执行成功后，结果回灌等待中的回合/检查点，任务回到 running，模型下一回合能看到工具结果。
func TestAgentConfirmationResultResumesTaskAndFeedsModel(t *testing.T) {
	inv := &fakeInvoker{res: &contract.Result{Value: map[string]any{"deleted": true, "id": "r1"}}}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h42allow_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-h42a"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已删除商机 r1"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "approve"}); err != nil {
		t.Fatalf("decide: %v", err)
	}
	cur, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 回灌后任务 auto-claim 前为 running（lease NULL）；即使被立即领取也至少不应停在 waiting_approval。
	if cur.State == TaskWaitingApproval || cur.State == TaskBlocked || cur.State == TaskFailed {
		t.Fatalf("确认成功后任务应回 running，实际 %s err=%+v", cur.State, cur.Error)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	// Agent 回灌使用完整执行结果（deleted/id 都保留）；pending_confirmation.result 仍只存 identProjection。
	if len(turns) != 1 || turns[0].State != TurnDone || len(turns[0].ToolCalls) != 1 {
		t.Fatalf("等待回合应完成并写入工具结果: %+v", turns)
	}
	var toolRes map[string]any
	if err := json.Unmarshal(turns[0].ToolCalls[0].Result, &toolRes); err != nil || toolRes["deleted"] != true || toolRes["id"] != "r1" {
		t.Fatalf("Agent 回灌应为完整结果 {deleted,id}: %s", turns[0].ToolCalls[0].Result)
	}
	cp, err := e.svc.LatestCheckpoint(ctx, task.ID)
	if err != nil || cp == nil || cp.TurnSeq != 1 {
		t.Fatalf("应写入检查点: %+v %v", cp, err)
	}
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if model.callCount() != 1 {
		t.Fatalf("模型调用次数 = %d", model.callCount())
	}
	req := model.request(t, 0)
	joinedBytes, _ := json.Marshal(req.Messages)
	joined := string(joinedBytes)
	if !strings.Contains(joined, `"tool_result"`) || !strings.Contains(joined, `"tool_use"`) || !strings.Contains(joined, `deleted`) || !strings.Contains(joined, "删除商机 r1") {
		t.Fatalf("模型下一回合应看到成对 assistant tool_use + tool_result（含完整结果）: %s", joined)
	}
	// 严格配对：assistant tool_use 必须在 tool_result 之前（真实 provider 要求）。
	aiIdx := strings.Index(joined, `"tool_use"`)
	trIdx := strings.Index(joined, `"tool_result"`)
	if aiIdx < 0 || trIdx < 0 || aiIdx > trIdx {
		t.Fatalf("assistant tool_use 必须位于 tool_result 之前: %s", joined)
	}
	fin, _ := e.svc.GetTask(ctx, task.ID)
	if fin.State != TaskDone {
		t.Fatalf("任务最终应 done: %s err=%+v", fin.State, fin.Error)
	}
}

// 审计 H4-2：用户拒绝确认后，拒绝结果回灌模型（而非直接 blocked），任务继续完成/向用户解释。
func TestAgentConfirmationDeniedResumesTaskWithErrorResult(t *testing.T) {
	inv := &fakeInvoker{}
	e := confirmEnv(t, inv)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h42deny_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-h42d"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已取消删除"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	if _, err := e.invoke(t, principal(user), "platform.confirmation.decide", map[string]any{"id": c.ID.String(), "decision": "reject"}); err != nil {
		t.Fatalf("decide reject: %v", err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning {
		t.Fatalf("拒绝后任务应回 running: %s err=%+v", cur.State, cur.Error)
	}
	if len(inv.calls) != 0 {
		t.Fatalf("拒绝不得执行副作用: %d", len(inv.calls))
	}
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if model.callCount() != 1 {
		t.Fatalf("模型调用次数 = %d", model.callCount())
	}
	req := model.request(t, 0)
	joinedBytes, _ := json.Marshal(req.Messages)
	joined := string(joinedBytes)
	if !strings.Contains(joined, "confirmation_denied") || !strings.Contains(joined, "用户拒绝") {
		t.Fatalf("模型应看到拒绝结果: %s", joined)
	}
	fin, _ := e.svc.GetTask(ctx, task.ID)
	if fin.State != TaskDone {
		t.Fatalf("任务应继续到 done: %s err=%+v", fin.State, fin.Error)
	}
}

// 审计 H4-2：审批通过并执行成功后，结果回灌等待回合/检查点，任务回 running，模型下一回合能看到审批结果。
func TestAgentApprovalResultResumesTaskAndFeedsModel(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("h42appr_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-h42"},
	}); err != nil {
		t.Fatal(err)
	}
	clientID := "agent:" + task.ID.String()
	// 等待 ID 不匹配：幂等 no-op，不回灌。
	if err := e.svc.ResumeAgentApprovalResult(ctx, clientID, "appr-other", json.RawMessage(`{"ok":false}`)); err != nil {
		t.Fatalf("不匹配等待应 no-op: %v", err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskWaitingApproval {
		t.Fatalf("不匹配等待不应改变状态: %s", cur.State)
	}
	if err := e.svc.ResumeAgentApprovalResult(ctx, clientID, "appr-h42", json.RawMessage(`{"published":true,"id":"c1"}`)); err != nil {
		t.Fatalf("ResumeAgentApprovalResult: %v", err)
	}
	cur, _ = e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning || cur.WaitingFor != nil {
		t.Fatalf("审批回灌后应 running 且清空 waiting: state=%s waiting=%+v", cur.State, cur.WaitingFor)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 1 || turns[0].State != TurnDone || len(turns[0].ToolCalls) != 1 {
		t.Fatalf("回合应完成并写入审批结果: %+v", turns)
	}
	var resMap map[string]any
	if err := json.Unmarshal(turns[0].ToolCalls[0].Result, &resMap); err != nil || resMap["published"] != true || resMap["id"] != "c1" {
		t.Fatalf("审批结果应回写: %s err=%v", turns[0].ToolCalls[0].Result, err)
	}
	cp, err := e.svc.LatestCheckpoint(ctx, task.ID)
	if err != nil || cp == nil || cp.TurnSeq != 1 {
		t.Fatalf("应写检查点: %+v %v", cp, err)
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("合同已发布"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req := model.request(t, 0)
	joinedBytes, _ := json.Marshal(req.Messages)
	if !strings.Contains(string(joinedBytes), `\"published\":true`) {
		t.Fatalf("模型应看到审批执行结果: %s", joinedBytes)
	}
	fin, _ := e.svc.GetTask(ctx, task.ID)
	if fin.State != TaskDone {
		t.Fatalf("任务应 done: %s err=%+v", fin.State, fin.Error)
	}
}

// 审计 H3-1/H4-2：默认 15m 墙钟不因等待审批而被吃掉——等待 20 分钟后恢复仍可继续执行（默认墙钟顺延为 now+15m）。
func TestAgentResumeAfterLongWaitExtendsDefaultDeadline(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("h42wait_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "appr-wait"},
	}); err != nil {
		t.Fatal(err)
	}
	// 等待 20 分钟（超过默认 15m），审批才通过。
	now = now.Add(20 * time.Minute)
	if err := e.svc.ResumeAgentApprovalResult(ctx, "agent:"+task.ID.String(), "appr-wait", json.RawMessage(`{"published":true}`)); err != nil {
		t.Fatalf("ResumeAgentApprovalResult: %v", err)
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("合同已发布"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("等待 20m 后恢复应可继续完成（默认墙钟顺延）: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	if model.callCount() != 1 {
		t.Fatalf("模型调用次数 = %d", model.callCount())
	}
}

// recordWaitingToolUse 模拟真实等待回合：写入模型响应（assistant tool_use），使恢复检查点能与 tool_result 成对。
func recordWaitingToolUse(t *testing.T, e *testEnv, taskID uuid.UUID, callID, capName, args string) {
	t.Helper()
	raw, err := json.Marshal(AgentModelResponse{
		Content:    []AgentContentBlock{{Type: AgentBlockToolUse, ID: callID, Name: capName, Input: json.RawMessage(args)}},
		StopReason: "tool_use",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnResponse(context.Background(), taskID, 1, raw); err != nil {
		t.Fatalf("RecordTurnResponse: %v", err)
	}
}
