package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 自定义连接（个人 MCP）的浏览器登录授权（第 23.5.6.1 节，ADR-377～380）：本地 mock 授权服务器 + mock MCP 服务端。

const mcpCallback = "https://paas.example.com/federation/mcp-callback"

func (f *fixture) connectMCP(p *contract.Principal, args string) map[string]any {
	f.t.Helper()
	return f.mustCall(p, "platform.federation.mine.connect", args)
}

// authorizeAndFinish 模拟员工在浏览器里同意授权、回调页调用 finish。
func (f *fixture) authorizeAndFinish(p *contract.Principal, as *fakeAS, authorizeURL string) map[string]any {
	f.t.Helper()
	code, state := as.approve(authorizeURL)
	return f.mustCall(p, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"code":%q}`, state, code))
}

func expireToken(t *testing.T, f *fixture, id string) {
	t.Helper()
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.fed_personal_server SET oauth_expires_at = now() - interval '1 minute' WHERE id = $1`, id)
		return err
	})
}

func callIssue(f *fixture, p *contract.Principal, id string) (*PersonalCallOutput, error) {
	return f.svc.CallPersonal(context.Background(), PersonalCallMeta{UserID: p.UserID, ClientID: "agent:t", RequestID: "r"},
		uuid.MustParse(id), "get_issue", json.RawMessage(`{"id":"A-1"}`))
}

// 发现 → 动态注册 → 授权 → 回调 → 调用工具 → 刷新令牌。
func TestPersonalOAuthFullFlow(t *testing.T) {
	f := newFixture(t)
	as := newFakeAS(t)
	m := protectedMCP(t, as)
	alice := f.user()

	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"工单系统","url":%q}`, m.URL()))
	if r["result"] != "authorize" || r["flowId"] == nil || r["callbackUrl"] != mcpCallback {
		t.Fatalf("应进入登录授权：%v", r)
	}
	au, _ := url.Parse(r["authorizeUrl"].(string))
	q := au.Query()
	if !strings.HasPrefix(r["authorizeUrl"].(string), as.srv.URL+"/authorize") || q.Get("client_id") != "dyn-client-1" ||
		q.Get("redirect_uri") != mcpCallback || q.Get("resource") != m.URL() || q.Get("scope") != "issues:read" {
		t.Fatalf("授权地址错误：%s", au)
	}
	if regs := as.registrations(); len(regs) != 1 {
		t.Fatalf("应动态注册一次：%v", regs)
	}
	// 授权完成前不创建连接（不留半成品）
	if l := f.mustCall(alice, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 0 {
		t.Fatalf("授权完成前不应有连接：%v", l)
	}
	flow := r["flowId"].(string)
	if st := f.mustCall(alice, "platform.federation.mine.auth.status", fmt.Sprintf(`{"flowId":%q}`, flow)); st["status"] != "waiting" {
		t.Fatalf("应在等待：%v", st)
	}

	code, state := as.approve(r["authorizeUrl"].(string))
	done := f.mustCall(alice, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"code":%q}`, state, code))
	if done["status"] != "done" {
		t.Fatalf("回调应完成：%v", done)
	}
	conn := done["connection"].(map[string]any)
	id := conn["id"].(string)
	if conn["authKind"] != "oauth" || conn["needsReauth"] != false || conn["toolCount"].(float64) != 1 || conn["title"] != "工单系统" {
		t.Fatalf("连接错误：%v", conn)
	}
	if tf := as.lastTokenForm(); tf.Get("grant_type") != "authorization_code" || tf.Get("resource") != m.URL() || tf.Get("code_verifier") == "" {
		t.Fatalf("换令牌请求错误：%v", tf)
	}
	st := f.mustCall(alice, "platform.federation.mine.auth.status", fmt.Sprintf(`{"flowId":%q}`, flow))
	if st["status"] != "done" || st["connection"].(map[string]any)["id"] != id {
		t.Fatalf("状态应为完成并带连接：%v", st)
	}
	// state 只能用一次
	if _, err := f.call(alice, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"code":%q}`, state, code)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("重复使用 state 应为校验错误：%v", err)
	}
	// 令牌只存密文；输出不回显
	raw, _ := json.Marshal(done)
	if strings.Contains(string(raw), "at-") || strings.Contains(string(raw), "rt-") {
		t.Fatalf("输出不得含令牌：%s", raw)
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var at, rt string
		if err := tx.QueryRow(ctx, `SELECT oauth_access, oauth_refresh FROM platform.fed_personal_server WHERE id = $1`, id).Scan(&at, &rt); err != nil {
			return err
		}
		if !strings.HasPrefix(at, "enc:") || !strings.HasPrefix(rt, "enc:") {
			t.Fatalf("令牌应加密保存：%q %q", at, rt)
		}
		return nil
	})

	// 调用工具：带访问令牌
	out, err := callIssue(f, alice, id)
	if err != nil || out.IsError {
		t.Fatalf("调用工具失败：%v %+v", err, out)
	}
	if last := m.seenAuth()[len(m.seenAuth())-1]; !strings.HasPrefix(last, "Bearer at-") {
		t.Fatalf("应带访问令牌：%q", last)
	}

	// 到期前自动刷新（带 resource），之后用新令牌
	expireToken(t, f, id)
	if _, err := callIssue(f, alice, id); err != nil {
		t.Fatalf("刷新后调用失败：%v", err)
	}
	if tf := as.lastTokenForm(); tf.Get("grant_type") != "refresh_token" || tf.Get("resource") != m.URL() || tf.Get("client_id") != "dyn-client-1" {
		t.Fatalf("刷新请求错误：%v", tf)
	}

	// 对方提前吊销访问令牌：收到 401 后强制刷新一次再重试
	as.revokeAccess()
	if out, err := callIssue(f, alice, id); err != nil || out.IsError {
		t.Fatalf("401 后应刷新重试成功：%v %+v", err, out)
	}
	// 刷新工具也能用授权
	if rr := f.mustCall(alice, "platform.federation.mine.refresh", fmt.Sprintf(`{"id":%q}`, id)); rr["lastError"] != nil || rr["toolCount"].(float64) != 1 {
		t.Fatalf("刷新工具失败：%v", rr)
	}
	// 别人看不到流程
	bob := f.user()
	if _, err := f.call(bob, "platform.federation.mine.auth.status", fmt.Sprintf(`{"flowId":%q}`, flow)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人的授权流程应 not_found：%v", err)
	}
	// 已授权的连接不能改地址、不能填令牌
	if _, err := f.call(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"url":"http://other.example.com/mcp"}`, id)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("登录授权的连接改地址应被拒：%v", err)
	}
}

// 401 但没有授权元数据 → 提示填令牌；填令牌后 ready，不保存。
func TestPersonalOAuthNoMetadataNeedsToken(t *testing.T) {
	f := newFixture(t)
	m := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	m.requireToken = "secret-tok"
	alice := f.user()
	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"内网工单","url":%q}`, m.URL()))
	if r["result"] != "need_token" || r["flowId"] != nil {
		t.Fatalf("没有元数据应提示填令牌：%v", r)
	}
	r = f.connectMCP(alice, fmt.Sprintf(`{"title":"内网工单","url":%q,"token":"wrong"}`, m.URL()))
	if r["result"] != "need_token" || r["error"] == nil {
		t.Fatalf("令牌不对应继续提示并给出原因：%v", r)
	}
	r = f.connectMCP(alice, fmt.Sprintf(`{"title":"内网工单","url":%q,"token":"secret-tok"}`, m.URL()))
	if r["result"] != "ready" || r["toolCount"].(float64) != 1 {
		t.Fatalf("令牌正确应 ready：%v", r)
	}
	if l := f.mustCall(alice, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 0 {
		t.Fatalf("探测不保存连接：%v", l)
	}
	// 连不上
	r = f.connectMCP(alice, `{"title":"x","url":"http://127.0.0.1:1/mcp"}`)
	if r["result"] != "unreachable" || r["error"] == nil {
		t.Fatalf("连不上应 unreachable：%v", r)
	}
}

// 不支持动态注册 → need_client_id（带回调地址）；填 Client ID 后走授权。
func TestPersonalOAuthNoDynamicRegistration(t *testing.T) {
	f := newFixture(t)
	as := newFakeAS(t)
	as.noRegistration = true
	m := protectedMCP(t, as)
	alice := f.user()
	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"工单","url":%q}`, m.URL()))
	if r["result"] != "need_client_id" || r["callbackUrl"] != mcpCallback || r["flowId"] != nil {
		t.Fatalf("不支持动态注册应要求填 Client ID：%v", r)
	}
	r = f.connectMCP(alice, fmt.Sprintf(`{"title":"工单","url":%q,"clientId":"manual-1"}`, m.URL()))
	if r["result"] != "authorize" {
		t.Fatalf("填了 Client ID 应走授权：%v", r)
	}
	au, _ := url.Parse(r["authorizeUrl"].(string))
	if au.Query().Get("client_id") != "manual-1" {
		t.Fatalf("应使用员工填的 Client ID：%s", au)
	}
	done := f.authorizeAndFinish(alice, as, r["authorizeUrl"].(string))
	if done["status"] != "done" {
		t.Fatalf("%v", done)
	}
	if as.lastTokenForm().Get("client_id") != "manual-1" {
		t.Fatalf("换令牌应使用填写的 Client ID")
	}
}

// 员工在对方页面拒绝授权 → 流程失败、给业务化原因、不留连接。
func TestPersonalOAuthDenied(t *testing.T) {
	f := newFixture(t)
	as := newFakeAS(t)
	m := protectedMCP(t, as)
	alice := f.user()
	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"工单","url":%q}`, m.URL()))
	_, state := as.approve(r["authorizeUrl"].(string))
	out := f.mustCall(alice, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"error":"access_denied"}`, state))
	if out["status"] != "failed" || !strings.Contains(out["error"].(string), "没有同意") {
		t.Fatalf("拒绝授权应失败并说明原因：%v", out)
	}
	st := f.mustCall(alice, "platform.federation.mine.auth.status", fmt.Sprintf(`{"flowId":%q}`, r["flowId"]))
	if st["status"] != "failed" || st["error"] == nil {
		t.Fatalf("状态应为失败：%v", st)
	}
	if l := f.mustCall(alice, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 0 {
		t.Fatalf("拒绝授权不应留下连接：%v", l)
	}
	for _, v := range []string{"OAuth", "oauth", "token", "scope", "access_denied"} {
		if strings.Contains(out["error"].(string), v) {
			t.Fatalf("员工看到的原因不应出现技术词 %q：%v", v, out["error"])
		}
	}
}

// state 不匹配 / 别人的 state / 取消后 → 校验错误，不换令牌。
func TestPersonalOAuthStateMismatch(t *testing.T) {
	f := newFixture(t)
	as := newFakeAS(t)
	m := protectedMCP(t, as)
	alice, bob := f.user(), f.user()
	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"工单","url":%q}`, m.URL()))
	code, state := as.approve(r["authorizeUrl"].(string))
	if _, err := f.call(alice, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":"bogus","code":%q}`, code)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("state 不匹配应为校验错误：%v", err)
	}
	if _, err := f.call(bob, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"code":%q}`, state, code)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("别人的 state 应为校验错误：%v", err)
	}
	if tf := as.lastTokenForm(); tf != nil {
		t.Fatalf("state 不匹配时不应换令牌：%v", tf)
	}
	// 取消后不能再完成
	if c := f.mustCall(alice, "platform.federation.mine.auth.cancel", fmt.Sprintf(`{"flowId":%q}`, r["flowId"])); c["cancelled"] != true {
		t.Fatalf("%v", c)
	}
	if _, err := f.call(alice, "platform.federation.mine.auth.finish", fmt.Sprintf(`{"state":%q,"code":%q}`, state, code)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("取消后应为校验错误：%v", err)
	}
	if st := f.mustCall(alice, "platform.federation.mine.auth.status", fmt.Sprintf(`{"flowId":%q}`, r["flowId"])); st["status"] != "expired" {
		t.Fatalf("取消后状态应为 expired：%v", st)
	}
}

// 令牌过期后刷新失败 → 需要重新授权：卡片标记、助理调用返回可识别结构；重新授权后恢复。
func TestPersonalOAuthRefreshFailsNeedsReauth(t *testing.T) {
	f := newFixture(t)
	as := newFakeAS(t)
	m := protectedMCP(t, as)
	alice := f.user()
	r := f.connectMCP(alice, fmt.Sprintf(`{"title":"工单系统","url":%q}`, m.URL()))
	id := f.authorizeAndFinish(alice, as, r["authorizeUrl"].(string))["connection"].(map[string]any)["id"].(string)

	as.set(func(a *fakeAS) { a.refreshInvalid = true })
	expireToken(t, f, id)
	_, err := callIssue(f, alice, id)
	ce := contract.AsError(err)
	if ce == nil || ce.Details["reauthorize"] != true || ce.Details["connectionId"] != id || ce.Details["connection"] != "工单系统" ||
		ce.Details["connectUrl"] != "/me/mcp-connections?reauthorize="+id {
		t.Fatalf("应返回可识别的需要重新授权错误：%#v", err)
	}
	if !strings.Contains(ce.Message, "重新授权") {
		t.Fatalf("消息应说明需要重新授权：%q", ce.Message)
	}
	l := f.mustCall(alice, "platform.federation.mine.list", `{}`)
	if s := l["servers"].([]any)[0].(map[string]any); s["needsReauth"] != true {
		t.Fatalf("卡片应显示需要重新授权：%v", s)
	}
	// 授权过期的连接不把工具给助理（ADR-502）：重新授权后恢复
	conv := uuid.Must(uuid.NewV7())
	if tl, err := f.svc.PersonalToolsFor(context.Background(), alice.UserID, conv); err != nil || len(tl) != 0 {
		t.Fatalf("需要重新授权的连接不应提供工具：%d %v", len(tl), err)
	}
	// 再次调用不再请求令牌地址，直接返回需要重新授权
	n := len(as.tokForms)
	if _, err := callIssue(f, alice, id); contract.AsError(err).Details["reauthorize"] != true || len(as.tokForms) != n {
		t.Fatalf("已标记过期时直接返回：%v", err)
	}
	// 重新授权
	as.set(func(a *fakeAS) { a.refreshInvalid = false })
	ra := f.mustCall(alice, "platform.federation.mine.reauthorize", fmt.Sprintf(`{"id":%q}`, id))
	if ra["authorizeUrl"] == nil || ra["flowId"] == nil {
		t.Fatalf("%v", ra)
	}
	done := f.authorizeAndFinish(alice, as, ra["authorizeUrl"].(string))
	if c := done["connection"].(map[string]any); c["id"] != id || c["needsReauth"] != false {
		t.Fatalf("重新授权应更新原连接：%v", done)
	}
	if tl, _ := f.svc.PersonalToolsFor(context.Background(), alice.UserID, conv); len(tl) == 0 {
		t.Fatal("重新授权后应恢复提供工具")
	}
	if out, err := callIssue(f, alice, id); err != nil || out.IsError {
		t.Fatalf("重新授权后调用失败：%v", err)
	}
	if l := f.mustCall(alice, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 1 {
		t.Fatalf("重新授权不应新增连接：%v", l)
	}
	// 令牌连接不能"重新授权"
	tm := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", nil))
	plain := f.mustCall(alice, "platform.federation.mine.add", fmt.Sprintf(`{"title":"内网","url":%q}`, tm.URL()))
	if _, err := f.call(alice, "platform.federation.mine.reauthorize", fmt.Sprintf(`{"id":%q}`, plain["id"])); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("非登录授权的连接重新授权应为校验错误：%v", err)
	}
}
