package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewValidation(t *testing.T) {
	rec := &auditRecorder{}
	valid := func() Options {
		return Options{PublicURL: "https://paas.example.com", Auditor: rec}
	}
	cases := []struct {
		name string
		mod  func(*Options)
	}{
		{"缺少审计器", func(o *Options) { o.Auditor = nil }},
		{"缺少公网地址", func(o *Options) { o.PublicURL = "" }},
		{"公网地址非 https", func(o *Options) { o.PublicURL = "http://paas.example.com" }},
		{"公网地址带查询", func(o *Options) { o.PublicURL = "https://paas.example.com/?x=1" }},
		{"公网地址带用户信息", func(o *Options) { o.PublicURL = "https://u:p@paas.example.com" }},
		{"公网地址非法", func(o *Options) { o.PublicURL = "not a url" }},
		{"默认黑名单非法", func(o *Options) { o.BlockedHosts = []string{"https://bank.example"} }},
		{"会话 TTL 为负", func(o *Options) { o.SessionTTL = -time.Second }},
		{"清理周期为负", func(o *Options) { o.CleanupInterval = -time.Second }},
		{"活动容量为负", func(o *Options) { o.ActivityCapacity = -1 }},
		{"活动结果上限为负", func(o *Options) { o.MaxActivityResultBytes = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := valid()
			tc.mod(&o)
			if b, err := New(o); err == nil {
				_ = b.Close()
				t.Fatal("New 应报错")
			}
		})
	}
	b, err := New(valid())
	if err != nil {
		t.Fatalf("合法配置 New 失败: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等: %v", err)
	}
}

func TestBridgeCloseIsIdempotentAndStopsSessions(t *testing.T) {
	e := newBridgeEnv(t, nil)
	info := e.startSession("")
	if e.bridge.sessionCount() != 1 {
		t.Fatalf("sessionCount = %d", e.bridge.sessionCount())
	}
	if err := e.bridge.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := e.bridge.sessionCount(); n != 0 {
		t.Fatalf("Close 后会话数 = %d，want 0", n)
	}
	if _, err := e.bridge.StartSession(context.Background(), StartSessionRequest{UserID: e.user}); err == nil {
		t.Fatal("关闭后 StartSession 应报错")
	}
	_, err := e.bridge.Evaluate(context.Background(), EvaluateRequest{
		SessionID: info.SessionID, UserID: e.user, TabID: 1, ExpectedOrigin: "https://crm.example.com", Script: "1",
	})
	if CodeOf(err) != CodeSessionClosed && CodeOf(err) != CodeSessionNotFound {
		t.Fatalf("关闭后 Evaluate 错误码 = %q", CodeOf(err))
	}
}

func TestStartSessionAndConnectURL(t *testing.T) {
	e := newBridgeEnv(t, nil)
	before := time.Now()
	info := e.startSession("task-1")
	if info.SessionID == "" || info.Token == "" {
		t.Fatalf("SessionID/Token 不能为空: %+v", info)
	}
	if !strings.HasPrefix(info.Token, "zbt_") {
		t.Fatalf("Token 应有 zbt_ 前缀: %q", info.Token)
	}
	if info.SessionID == info.Token {
		t.Fatal("SessionID 与 Token 必须不同")
	}
	if want := e.wsURL(info.SessionID); info.ConnectURL != want {
		t.Fatalf("ConnectURL = %q，want %q", info.ConnectURL, want)
	}
	if !strings.HasPrefix(info.ConnectURL, "wss://") || !strings.Contains(info.ConnectURL, "/browser/bridge?session=") {
		t.Fatalf("ConnectURL 格式错误: %q", info.ConnectURL)
	}
	if strings.Contains(info.ConnectURL, info.Token) || strings.Contains(info.ConnectURL, "token=") {
		t.Fatalf("ConnectURL 不能包含 token: %q", info.ConnectURL)
	}
	if info.ExpiresAt.Before(before.Add(4*time.Minute)) || info.ExpiresAt.After(time.Now().Add(6*time.Minute)) {
		t.Fatalf("ExpiresAt 不符合 5 分钟 TTL: %v", info.ExpiresAt)
	}
	// 令牌只保存哈希：会话内不出现原始 token。
	s := e.bridge.sessions[info.SessionID]
	if s == nil {
		t.Fatal("会话未写入 Bridge")
	}
	if s.tokenHash == ([32]byte{}) {
		t.Fatal("tokenHash 未设置")
	}
	if tokenHashHex(info.Token) != fmt.Sprintf("%x", s.tokenHash) {
		t.Fatal("tokenHash 与 token 的 SHA-256 不一致")
	}
	if strings.Contains(mustJSONString(t, s), info.Token) {
		t.Fatal("会话对象不应保存原始 token")
	}

	info2 := e.startSession("")
	if info2.SessionID == info.SessionID || info2.Token == info.Token {
		t.Fatal("两次会话的 ID/Token 不应重复")
	}
}

func TestStartSessionPolicyRequirements(t *testing.T) {
	// 未给默认策略与显式策略时拒绝（fail-closed）。
	rec := &auditRecorder{}
	b, err := New(Options{PublicURL: "https://paas.example.com", Auditor: rec, PingInterval: -1, CleanupInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	user := uuid.Must(uuid.NewV7())
	if _, err := b.StartSession(context.Background(), StartSessionRequest{UserID: user}); err == nil {
		t.Fatal("缺少站点策略时应拒绝创建会话")
	}
	info, err := b.StartSession(context.Background(), StartSessionRequest{UserID: user, BlockedHosts: []string{"Example.COM."}})
	if err != nil {
		t.Fatalf("显式策略应可创建会话: %v", err)
	}
	if got := b.sessions[info.SessionID].blockedHosts; len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("会话策略未归一化: %v", got)
	}
	if _, err := b.StartSession(context.Background(), StartSessionRequest{UserID: user, BlockedHosts: []string{"https://x"}}); err == nil {
		t.Fatal("非法策略应拒绝创建会话")
	}
	if _, err := b.StartSession(context.Background(), StartSessionRequest{}); err == nil {
		t.Fatal("缺少用户应拒绝创建会话")
	}
	if _, err := b.StartSession(context.Background(), StartSessionRequest{UserID: user, BlockedHosts: []string{}, TaskID: strings.Repeat("t", 200)}); err == nil {
		t.Fatal("超长 taskId 应拒绝")
	}
}

func TestStartSessionTTLAndCleanup(t *testing.T) {
	e := newBridgeEnv(t, func(o *Options) { o.CleanupInterval = 10 * time.Millisecond })
	info, err := e.bridge.StartSession(context.Background(), StartSessionRequest{UserID: e.user, TTL: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if until := time.Until(info.ExpiresAt); until > time.Second {
		t.Fatalf("TTL 未生效: %v", until)
	}
	if e.bridge.sessionCount() != 1 {
		t.Fatal("会话应存在")
	}
	waitFor(t, 2*time.Second, "过期会话被清理", func() bool { return e.bridge.sessionCount() == 0 })
	_, err = e.bridge.Evaluate(context.Background(), EvaluateRequest{
		SessionID: info.SessionID, UserID: e.user, TabID: 1, ExpectedOrigin: "https://crm.example.com", Script: "1",
	})
	if CodeOf(err) != CodeSessionNotFound {
		t.Fatalf("过期清理后 Evaluate 错误码 = %q，want session_not_found", CodeOf(err))
	}
}

func TestStopSessionOwnership(t *testing.T) {
	e := newBridgeEnv(t, nil)
	ctx := context.Background()
	infoA := e.startSession("")
	infoB, err := e.bridge.StartSession(ctx, StartSessionRequest{UserID: e.other})
	if err != nil {
		t.Fatal(err)
	}
	// 他人（非管理员）不能停止。
	if stopped, err := e.bridge.StopSession(ctx, infoA.SessionID, e.other, false); err != nil || stopped {
		t.Fatalf("非所有者停止应返回 false, nil；got %v, %v", stopped, err)
	}
	if e.bridge.sessionCount() != 2 {
		t.Fatal("非所有者操作不应移除会话")
	}
	// 平台管理员（allowAdmin=true）可停止任意会话。
	if stopped, err := e.bridge.StopSession(ctx, infoA.SessionID, e.other, true); err != nil || !stopped {
		t.Fatalf("管理员停止应成功；got %v, %v", stopped, err)
	}
	if stopped, _ := e.bridge.StopSession(ctx, infoA.SessionID, e.user, false); stopped {
		t.Fatal("已停止的会话再次停止应返回 false")
	}
	if e.bridge.sessionCount() != 1 {
		t.Fatalf("剩余会话数 = %d，want 1", e.bridge.sessionCount())
	}
	// 停止本人全部会话。
	infoA2 := e.startSession("")
	infoA3 := e.startSession("")
	_ = infoA2
	_ = infoA3
	n, err := e.bridge.StopUserSessions(ctx, e.user)
	if err != nil || n != 2 {
		t.Fatalf("StopUserSessions = %d, %v；want 2", n, err)
	}
	if e.bridge.sessionCount() != 1 {
		t.Fatalf("只应保留他人的会话，实际 %d", e.bridge.sessionCount())
	}
	if exists := e.bridge.sessions[infoB.SessionID]; exists == nil {
		t.Fatal("他人的会话不应被停止")
	}
}

func TestActivityRing(t *testing.T) {
	u1, u2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	base := time.Unix(1760000000, 0).UTC()
	r := newActivityRing(3)
	for i := 1; i <= 5; i++ {
		r.add(ActivityEntry{
			At: base.Add(time.Duration(i) * time.Second), UserID: u1, SessionID: "s1", Action: "evaluate",
			URL: fmt.Sprintf("https://crm.example.com/%d", i), Result: json.RawMessage(`{"ok":true}`),
		})
	}
	// 容量 3：只保留最后 3 条，最新在前。
	page := r.query(ActivityFilter{UserID: u1, Limit: 10})
	if len(page.Items) != 3 || page.NextCursor != "" {
		t.Fatalf("items=%d nextCursor=%q", len(page.Items), page.NextCursor)
	}
	if page.Items[0].URL != "https://crm.example.com/5" || page.Items[2].URL != "https://crm.example.com/3" {
		t.Fatalf("顺序或淘汰错误: %v", page.Items)
	}
	// 分页：limit=2 → 取 5、4，nextCursor 指向 4 的序号。
	p1 := r.query(ActivityFilter{UserID: u1, Limit: 2})
	if len(p1.Items) != 2 || p1.Items[0].URL != "https://crm.example.com/5" || p1.Items[1].URL != "https://crm.example.com/4" {
		t.Fatalf("第一页错误: %v", p1.Items)
	}
	if p1.NextCursor == "" {
		t.Fatal("应返回 nextCursor")
	}
	cur, err := parseActivityCursor(p1.NextCursor)
	if err != nil {
		t.Fatalf("nextCursor 应可解析: %v", err)
	}
	p2 := r.query(ActivityFilter{UserID: u1, Limit: 2, Cursor: cur})
	if len(p2.Items) != 1 || p2.Items[0].URL != "https://crm.example.com/3" {
		t.Fatalf("第二页错误: %v", p2.Items)
	}
	if p2.NextCursor != "" {
		t.Fatalf("末页不应有 nextCursor: %q", p2.NextCursor)
	}
	// 用户/会话过滤；空结果返回非 nil 切片。
	if got := r.query(ActivityFilter{UserID: u2}); got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("无记录应返回空切片: %#v", got.Items)
	}
	r.add(ActivityEntry{At: base, UserID: u2, SessionID: "s2", Action: "evaluate", URL: "https://oa.example.com/", Result: json.RawMessage(`{}`)})
	if got := r.query(ActivityFilter{UserID: u2, SessionID: "s2"}); len(got.Items) != 1 {
		t.Fatalf("会话过滤结果 = %d", len(got.Items))
	}
	if got := r.query(ActivityFilter{UserID: u2, SessionID: "s1"}); len(got.Items) != 0 {
		t.Fatalf("不匹配会话不应返回: %v", got.Items)
	}
	// 时间范围：From 含、To 不含（最新在前）。
	rr := newActivityRing(10)
	for i := 1; i <= 5; i++ {
		rr.add(ActivityEntry{
			At: base.Add(time.Duration(i) * time.Second), UserID: u1, SessionID: "s-range", Action: "evaluate",
			URL: fmt.Sprintf("https://crm.example.com/r%d", i), Result: json.RawMessage(`{"ok":true}`),
		})
	}
	ranged := rr.query(ActivityFilter{UserID: u1, SessionID: "s-range", From: base.Add(2 * time.Second), To: base.Add(4 * time.Second)})
	if len(ranged.Items) != 2 || ranged.Items[0].URL != "https://crm.example.com/r3" || ranged.Items[1].URL != "https://crm.example.com/r2" {
		t.Fatalf("时间范围过滤错误: %+v", ranged.Items)
	}
	if !ranged.Items[0].At.Before(base.Add(4*time.Second)) || ranged.Items[0].At.Before(base.Add(2*time.Second)) {
		t.Fatalf("时间范围边界错误: %v", ranged.Items[0].At)
	}
	// To 不含边界：恰好在 To 的条目不应返回。
	before := rr.query(ActivityFilter{UserID: u1, SessionID: "s-range", To: base.Add(3 * time.Second)})
	if len(before.Items) != 2 || before.Items[0].URL != "https://crm.example.com/r2" {
		t.Fatalf("To 不含边界过滤错误: %+v", before.Items)
	}

	// 默认 / 上限 limit。
	big := newActivityRing(300)
	for i := 0; i < 250; i++ {
		big.add(ActivityEntry{At: base, UserID: u1, Action: "evaluate", URL: "https://x/", Result: json.RawMessage(`{}`)})
	}
	if n := len(big.query(ActivityFilter{UserID: u1}).Items); n != 50 {
		t.Fatalf("默认 limit 应为 50，got %d", n)
	}
	if n := len(big.query(ActivityFilter{UserID: u1, Limit: 999}).Items); n != 200 {
		t.Fatalf("limit 上限应为 200，got %d", n)
	}
	if _, err := parseActivityCursor("not-a-number"); err == nil {
		t.Fatal("非法 cursor 应报错")
	}
}

func TestBridgeActivityFiltersByUser(t *testing.T) {
	e := newBridgeEnv(t, func(o *Options) { o.ActivityCapacity = 10 })
	now := time.Now()
	e.bridge.addActivity(ActivityEntry{At: now, UserID: e.user, SessionID: "s1", Action: "evaluate", URL: "https://crm.example.com/", Result: json.RawMessage(`{"ok":true}`)})
	e.bridge.addActivity(ActivityEntry{At: now, UserID: e.other, SessionID: "s2", Action: "evaluate", URL: "https://oa.example.com/", Result: json.RawMessage(`{"ok":true}`)})
	page, err := e.bridge.Activity(context.Background(), ActivityFilter{UserID: e.user})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].URL != "https://crm.example.com/" {
		t.Fatalf("按用户过滤错误: %+v", page.Items)
	}
	if out := mustJSONString(t, page.Items); strings.Contains(out, "userId") || strings.Contains(out, "UserID") {
		t.Fatalf("活动条目输出不应暴露用户 ID 字段: %s", out)
	}
	page, _ = e.bridge.Activity(context.Background(), ActivityFilter{UserID: e.user, SessionID: "other"})
	if page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("无匹配应返回空切片: %#v", page.Items)
	}
}

func TestApplyPolicyValidation(t *testing.T) {
	e := newBridgeEnv(t, nil)
	info := e.startSession("")
	ctx := context.Background()
	if err := e.bridge.ApplyPolicy(ctx, []string{"https://bank.example"}); err == nil {
		t.Fatal("非法策略应报错")
	}
	if err := e.bridge.ApplyPolicy(ctx, nil); err == nil {
		t.Fatal("nil 策略应报错")
	}
	if got := e.bridge.sessions[info.SessionID].blockedHosts; len(got) != 2 || got[0] != "*.bank.example" {
		t.Fatalf("非法更新不应修改会话策略: %v", got)
	}
	if err := e.bridge.ApplyPolicy(ctx, []string{"*.bank.example", "gov.cn", "*.Example.ORG"}); err != nil {
		t.Fatalf("合法策略更新失败: %v", err)
	}
	got := e.bridge.sessions[info.SessionID].blockedHosts
	if len(got) != 3 || got[2] != "*.example.org" {
		t.Fatalf("策略快照未更新/归一化: %v", got)
	}
	// 显式空数组是合法的策略（清空黑名单，硬禁止仍由协议层拦截）。
	if err := e.bridge.ApplyPolicy(ctx, []string{}); err != nil {
		t.Fatalf("空策略应合法: %v", err)
	}
	if got := e.bridge.sessions[info.SessionID].blockedHosts; got == nil || len(got) != 0 {
		t.Fatalf("空策略快照 = %#v", got)
	}
}

func TestEvaluateValidationWithoutConnection(t *testing.T) {
	e := newBridgeEnv(t, nil)
	ctx := context.Background()
	info := e.startSession("task-x")
	base := EvaluateRequest{
		SessionID: info.SessionID, UserID: e.user, TabID: 12,
		ExpectedOrigin: "https://crm.example.com", Script: "document.title", TimeoutMS: 5000,
	}
	// 未知会话。
	unknown := base
	unknown.SessionID = "not-exist"
	if _, err := e.bridge.Evaluate(ctx, unknown); CodeOf(err) != CodeSessionNotFound {
		t.Fatalf("未知会话错误码 = %q", CodeOf(err))
	}
	// 非会话所有者。
	other := base
	other.UserID = e.other
	if _, err := e.bridge.Evaluate(ctx, other); CodeOf(err) != CodeForbidden {
		t.Fatalf("非所有者错误码 = %q", CodeOf(err))
	}
	// 参数校验错误（均不写审计/活动）。
	bad := []struct {
		name string
		mod  func(*EvaluateRequest)
	}{
		{"requestId 过长", func(r *EvaluateRequest) { r.RequestID = strings.Repeat("a", 129) }},
		{"tabId 为 0", func(r *EvaluateRequest) { r.TabID = 0 }},
		{"tabId 为负", func(r *EvaluateRequest) { r.TabID = -1 }},
		{"空脚本", func(r *EvaluateRequest) { r.Script = "" }},
		{"超大脚本", func(r *EvaluateRequest) { r.Script = strings.Repeat("x", MaxScriptBytes+1) }},
		{"非法 UTF-8 脚本", func(r *EvaluateRequest) { r.Script = string([]byte{0xff, 0xfe}) }},
		{"超时过大", func(r *EvaluateRequest) { r.TimeoutMS = MaxTimeoutMS + 1 }},
		{"超时为负", func(r *EvaluateRequest) { r.TimeoutMS = -1 }},
		{"origin 为空", func(r *EvaluateRequest) { r.ExpectedOrigin = "" }},
		{"origin 带路径", func(r *EvaluateRequest) { r.ExpectedOrigin = "https://crm.example.com/a" }},
		{"origin 为硬禁止协议", func(r *EvaluateRequest) { r.ExpectedOrigin = "chrome://settings" }},
		{"origin 带查询", func(r *EvaluateRequest) { r.ExpectedOrigin = "https://crm.example.com?x=1" }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.mod(&r)
			if _, err := e.bridge.Evaluate(ctx, r); CodeOf(err) != CodeInvalidRequest {
				t.Fatalf("错误码 = %q，want invalid_request（%v）", CodeOf(err), err)
			}
		})
	}
	if len(e.audit.list()) != 0 {
		t.Fatalf("非法参数不应写审计: %+v", e.audit.list())
	}
	if page, _ := e.bridge.Activity(ctx, ActivityFilter{UserID: e.user}); len(page.Items) != 0 {
		t.Fatalf("非法参数不应写活动: %+v", page.Items)
	}

	// 阻塞站点：在未连接时也应先拒绝并写拒绝审计（记录完整脚本与 SHA）。
	blocked := base
	blocked.ExpectedOrigin = "https://www.bank.example/"
	blocked.RequestID = "r-blocked"
	blocked.Script = "fetch('/transfer', {method:'POST'})"
	if _, err := e.bridge.Evaluate(ctx, blocked); CodeOf(err) != CodeSiteForbidden {
		t.Fatalf("阻塞站点错误码 = %q，want site_forbidden", CodeOf(err))
	}
	recs := e.audit.list()
	if len(recs) != 1 {
		t.Fatalf("阻塞站点应写 1 条拒绝审计，got %d", len(recs))
	}
	rec := recs[0]
	if rec.Kind != AuditKindAction || rec.Action != "evaluate" || rec.Outcome != OutcomeDenied {
		t.Fatalf("拒绝审计字段错误: %+v", rec)
	}
	if rec.ErrorCode != CodeSiteForbidden || rec.Script != blocked.Script || rec.ScriptSHA256 != ScriptSHA256(blocked.Script) {
		t.Fatalf("拒绝审计应记录完整脚本与 SHA: %+v", rec)
	}
	if rec.UserID != e.user || rec.TaskID != "task-x" || rec.SessionID != info.SessionID || rec.RequestID != "r-blocked" {
		t.Fatalf("拒绝审计缺少用户/任务/会话/请求关联: %+v", rec)
	}
	if rec.URL != "https://www.bank.example" || rec.Origin != "https://www.bank.example" {
		t.Fatalf("拒绝审计 URL/Origin = %q/%q", rec.URL, rec.Origin)
	}
	page, _ := e.bridge.Activity(ctx, ActivityFilter{UserID: e.user})
	if len(page.Items) != 1 || page.Items[0].Action != "evaluate" || page.Items[0].Outcome != OutcomeDenied {
		t.Fatalf("拒绝活动记录错误: %+v", page.Items)
	}
	if !strings.Contains(string(page.Items[0].Result), "site_forbidden") {
		t.Fatalf("活动结果应含错误码: %s", page.Items[0].Result)
	}

	// 合法请求但扩展未连接。
	if _, err := e.bridge.Evaluate(ctx, base); CodeOf(err) != CodeNotConnected {
		t.Fatalf("未连接错误码 = %q，want not_connected", CodeOf(err))
	}
	if len(e.audit.list()) != 1 {
		t.Fatalf("未连接不应新增审计: %d", len(e.audit.list()))
	}
}

func TestEvaluateDeniedWithoutConfirmer(t *testing.T) {
	// 没有 Confirmer 时域级授权默认拒绝，不能自动放行；未连接前会先报 not_connected，故用独立连接测试见 wss_test。
	// 这里仅验证审计器缺失时 New 拒绝（fail-closed 的第一道闸）。
	if _, err := New(Options{PublicURL: "https://paas.example.com"}); err == nil {
		t.Fatal("缺少 Auditor 应拒绝构造 Bridge")
	}
}

func TestHintErrorsAreTyped(t *testing.T) {
	// 确保 Error 模型可被调用方稳定识别（errors.As / CodeOf / IsCode）。
	var err error = &Error{Code: CodeSessionClosed, Message: "会话已关闭"}
	if !IsCode(err, CodeSessionClosed) {
		t.Fatal("IsCode 应识别错误码")
	}
	wrapped := fmt.Errorf("外层: %w", err)
	if CodeOf(wrapped) != CodeSessionClosed {
		t.Fatalf("包装后的错误码 = %q", CodeOf(wrapped))
	}
	var target *Error
	if !errors.As(wrapped, &target) || target.Code != CodeSessionClosed {
		t.Fatal("errors.As 应取出 *Error")
	}
}

// 真实 ApplyPolicy 推送失败必须返回错误（不能总是 nil），平台层据此提示“已保存但推送失败”（审计阻断项）。
func TestBridgeApplyPolicyReturnsPushError(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, err := env.bridge.StartSession(context.Background(), StartSessionRequest{UserID: env.user})
	if err != nil {
		t.Fatal(err)
	}
	// 注入一个已关闭的连接：sendJSON 会失败且 shutdown 幂等返回，不依赖真实网络时序。
	env.bridge.mu.Lock()
	s := env.bridge.sessions[info.SessionID]
	c := &connState{bridge: env.bridge, ctx: context.Background(), cancel: func() {}}
	c.closed.Store(true)
	s.conn = c
	env.bridge.mu.Unlock()
	if err := env.bridge.ApplyPolicy(context.Background(), []string{"*.example.com"}); err == nil {
		t.Fatal("推送失败时 ApplyPolicy 必须返回错误")
	}
	// 内存策略仍已更新（供后续新会话使用）。
	env.bridge.mu.Lock()
	hosts := append([]string(nil), s.blockedHosts...)
	env.bridge.mu.Unlock()
	if len(hosts) != 1 || hosts[0] != "*.example.com" {
		t.Fatalf("策略应已更新到会话内存: %v", hosts)
	}
}
