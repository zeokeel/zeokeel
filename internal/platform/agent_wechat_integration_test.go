package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// fakeWechat 模拟 iLink Bot API（第 21.12.5 节）：按脚本返回扫码状态与消息，记录发出的文本。
type fakeWechat struct {
	mu       sync.Mutex
	qrSeq    int
	statuses []ilink.QRStatus // 依次返回；用完后返回 wait
	updates  []ilink.Updates  // 依次返回；用完后返回空
	updErr   []error          // 与 updates 并列，先于 updates 消费
	sent     []fakeSent
	sendErr  error
	bases    []string
	// sendDelay 让每次发送耗时（测试投递时长上限）。
	sendDelay time.Duration
	// "正在输入"：cfgCalls 是 getconfig 次数，typing 依次记录 sendtyping 的 status；cfgErr 非 nil 时 getconfig 失败。
	cfgCalls int
	cfgErr   error
	typing   []int
}

func (f *fakeWechat) GetConfig(_ context.Context, base, token, user, ctxTok string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfgCalls++
	if f.cfgErr != nil {
		return "", f.cfgErr
	}
	return "ticket-" + user, nil
}

func (f *fakeWechat) SendTyping(_ context.Context, base, token, user, ticket string, status int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.typing = append(f.typing, status)
	return nil
}

func (f *fakeWechat) typingCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.typing...)
}

type fakeSent struct{ Base, Token, To, Ctx, Text, ClientID string }

func (f *fakeWechat) GetBotQRCode(_ context.Context, base string) (ilink.QRCode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.qrSeq++
	f.bases = append(f.bases, base)
	n := string(rune('0' + f.qrSeq))
	return ilink.QRCode{Code: "qr-" + n, ImageContent: "https://liteapp.weixin.qq.com/q/" + n}, nil
}

func (f *fakeWechat) GetQRCodeStatus(_ context.Context, base, qrcode string) (ilink.QRStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bases = append(f.bases, base)
	if len(f.statuses) == 0 {
		return ilink.QRStatus{Status: ilink.QRWait}, nil
	}
	st := f.statuses[0]
	f.statuses = f.statuses[1:]
	return st, nil
}

func (f *fakeWechat) GetUpdates(_ context.Context, base, token, buf string) (ilink.Updates, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token != "tok-owner" {
		return ilink.Updates{}, errors.New("令牌不对：" + token)
	}
	if len(f.updErr) > 0 {
		err := f.updErr[0]
		f.updErr = f.updErr[1:]
		return ilink.Updates{}, err
	}
	if len(f.updates) == 0 {
		return ilink.Updates{Buf: buf}, nil
	}
	u := f.updates[0]
	f.updates = f.updates[1:]
	return u, nil
}

func (f *fakeWechat) SendText(ctx context.Context, base, token, to, ctxTok, text string) error {
	f.mu.Lock()
	delay := f.sendDelay
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent = append(f.sent, fakeSent{base, token, to, ctxTok, text, ilink.ClientIDFrom(ctx)})
	return nil
}

func (f *fakeWechat) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.sent))
	for _, s := range f.sent {
		out = append(out, s.Text)
	}
	return out
}

func wechatTestEnv(t *testing.T, api *fakeWechat, now *time.Time) *testEnv {
	t.Helper()
	e := newTestEnv(t, func(d *Deps) {
		d.Wechat = api
		d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil }
		d.PublicURL = "https://paas.example.com"
		d.Now = func() time.Time { return *now }
		d.Catalog = fakeCatalog{"crm.customer.create": {Title: "新建客户", App: "crm"}}
	})
	if _, err := e.invoke(t, e.admin, "platform.assistant.wechat.admin.set", map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.exec(t, `UPDATE platform.agent_wechat_binding SET status = 'unbound', lease_owner = NULL WHERE status IN ('pending','active')`)
	})
	return e
}

func wechatView(t *testing.T, e *testEnv, p *contract.Principal) map[string]any {
	t.Helper()
	res, err := e.invoke(t, p, "platform.assistant.wechat.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(t, res.Value)
}

func bindingOf(t *testing.T, e *testEnv, user uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_wechat_binding WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, user).Scan(&id)
	})
	return id
}

// bindWechat 走完整绑定流程：申请二维码 → 已扫码 → 确认。
func bindWechat(t *testing.T, e *testEnv, api *fakeWechat, user uuid.UUID) uuid.UUID {
	t.Helper()
	p := principal(user)
	if _, err := e.invoke(t, p, "platform.assistant.wechat.bind", nil); err != nil {
		t.Fatal(err)
	}
	id := bindingOf(t, e, user)
	api.statuses = append(api.statuses, ilink.QRStatus{Status: ilink.QRConfirmed, BotToken: "tok-owner", BotID: "bot-" + user.String()[:8] + "@im.bot",
		BaseURL: "https://ilinkai.weixin.qq.com", UserID: "owner-" + user.String()[:8] + "@im.wechat"})
	if err := e.svc.WechatPollOnce(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func ownerOf(user uuid.UUID) string { return "owner-" + user.String()[:8] + "@im.wechat" }

func textMsg(id, from, ctxTok, text string) ilink.Message {
	var m ilink.Message
	_ = json.Unmarshal([]byte(`{"message_id":"`+id+`","from_user_id":"`+from+`","message_type":1,"context_token":"`+ctxTok+`",
"item_list":[{"type":1,"text_item":{"text":`+string(mustMarshal(text))+`}}]}`), &m)
	return m
}

func mustMarshal(v any) []byte { b, _ := json.Marshal(v); return b }

// ADR-306：管理员开关与绑定人数；关闭时员工侧不可用。
func TestWechatAdminSettings(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	res, err := e.invoke(t, e.admin, "platform.assistant.wechat.admin.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	v := mustJSON(t, res.Value)
	if v["enabled"] != true || v["defaultBaseUrl"] != ilink.DefaultBaseURL {
		t.Fatalf("管理员视图 = %v", v)
	}
	if _, ok := v["counts"].(map[string]any)["active"]; !ok {
		t.Fatalf("缺少绑定人数: %v", v)
	}
	if _, err := e.invoke(t, e.admin, "platform.assistant.wechat.admin.set", map[string]any{"baseUrl": "ftp://x"}); err == nil {
		t.Fatal("非 http(s) 接口地址应被拒绝")
	}
	if _, err := e.invoke(t, e.admin, "platform.assistant.wechat.admin.set", map[string]any{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	user := e.seedUser(t, uniq("wx_off"))
	if v := wechatView(t, e, principal(user)); v["available"] != false {
		t.Fatalf("关闭后员工侧应不可用: %v", v)
	}
	_, err = e.invoke(t, principal(user), "platform.assistant.wechat.bind", nil)
	wantCode(t, err, contract.CodeUnavailable)
}

// 绑定：二维码 → 已扫码 → 确认（凭据加密保存）；重新绑定在确认后替换旧绑定；解除绑定清除凭据。
func TestWechatBindFlow(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_bind"))
	p := principal(user)

	if v := wechatView(t, e, p); v["available"] != true || v["binding"] != nil {
		t.Fatalf("未绑定视图 = %v", v)
	}
	res, err := e.invoke(t, p, "platform.assistant.wechat.bind", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := mustJSON(t, res.Value)["binding"].(map[string]any)
	if b["status"] != "pending" || b["qrUrl"] != "https://liteapp.weixin.qq.com/q/1" || b["qrState"] != "wait" {
		t.Fatalf("扫码中视图 = %v", b)
	}
	id := bindingOf(t, e, user)

	api.statuses = []ilink.QRStatus{{Status: ilink.QRScanned}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if b := wechatView(t, e, p)["binding"].(map[string]any); b["qrState"] != "scaned" {
		t.Fatalf("已扫码视图 = %v", b)
	}
	// 跳转主机：之后的轮询走 redirect_host
	api.statuses = []ilink.QRStatus{{Status: ilink.QRScannedRedirect, RedirectHost: "sz.ilinkai.weixin.qq.com"}, {Status: ilink.QRWait}}
	_ = e.svc.WechatPollOnce(ctx, id)
	_ = e.svc.WechatPollOnce(ctx, id)
	if last := api.bases[len(api.bases)-1]; last != "https://sz.ilinkai.weixin.qq.com" {
		t.Fatalf("跳转后应轮询 redirect_host，实际 %s", last)
	}
	// 二维码 5 分钟到期：自动换新
	now = now.Add(6 * time.Minute)
	_ = e.svc.WechatPollOnce(ctx, id)
	if b := wechatView(t, e, p)["binding"].(map[string]any); b["qrUrl"] != "https://liteapp.weixin.qq.com/q/2" {
		t.Fatalf("到期应换新二维码: %v", b)
	}
	api.statuses = []ilink.QRStatus{{Status: ilink.QRConfirmed, BotToken: "tok-owner", BotID: "bot1@im.bot", BaseURL: "https://ilinkai.weixin.qq.com", UserID: "owner@im.wechat"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	b = wechatView(t, e, p)["binding"].(map[string]any)
	if b["status"] != "active" || b["notify"] != true || b["boundAt"] == nil || b["qrUrl"] != nil {
		t.Fatalf("已绑定视图 = %v", b)
	}
	var cipher string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_cipher FROM platform.agent_wechat_binding WHERE id = $1`, id).Scan(&cipher)
	})
	if cipher != "v1:k:n:tok-owner" {
		t.Fatalf("令牌应加密保存，实际 %q", cipher)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.wechat.bound' AND user_id = $1`, user); n != 1 {
		t.Fatalf("绑定审计 = %d", n)
	}

	// 重新绑定：扫码中旧绑定仍有效
	if _, err := e.invoke(t, p, "platform.assistant.wechat.bind", nil); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_binding WHERE user_id = $1 AND status = 'active'`, user); n != 1 {
		t.Fatalf("扫码中旧绑定应保留，active = %d", n)
	}
	id2 := bindingOf(t, e, user)
	api.statuses = []ilink.QRStatus{{Status: ilink.QRConfirmed, BotToken: "tok-owner", BotID: "bot2@im.bot", UserID: "owner@im.wechat"}}
	if err := e.svc.WechatPollOnce(ctx, id2); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_binding WHERE user_id = $1 AND status = 'active' AND id = $2`, user, id2); n != 1 {
		t.Fatal("新绑定确认后应替换旧绑定")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_binding WHERE id = $1 AND status = 'unbound' AND token_cipher IS NULL`, id); n != 1 {
		t.Fatal("旧绑定应结束并清除凭据")
	}

	if _, err := e.invoke(t, p, "platform.assistant.wechat.update", map[string]any{"notify": false}); err != nil {
		t.Fatal(err)
	}
	if b := wechatView(t, e, p)["binding"].(map[string]any); b["notify"] != false {
		t.Fatalf("提醒开关 = %v", b)
	}
	if _, err := e.invoke(t, p, "platform.assistant.wechat.unbind", nil); err != nil {
		t.Fatal(err)
	}
	if v := wechatView(t, e, p); v["binding"] != nil {
		t.Fatalf("解除绑定后 = %v", v)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_binding WHERE user_id = $1 AND token_cipher IS NOT NULL`, user); n != 0 {
		t.Fatal("解除绑定应清除凭据")
	}
}

// 二维码换新超过 3 次：结束扫码并提示过期。
func TestWechatBindQRExpired(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	user := e.seedUser(t, uniq("wx_qrexp"))
	if _, err := e.invoke(t, principal(user), "platform.assistant.wechat.bind", nil); err != nil {
		t.Fatal(err)
	}
	id := bindingOf(t, e, user)
	for range 4 {
		api.statuses = []ilink.QRStatus{{Status: ilink.QRExpired}}
		_ = e.svc.WechatPollOnce(context.Background(), id)
	}
	v := wechatView(t, e, principal(user))
	b, _ := v["binding"].(map[string]any)
	if b == nil || b["status"] != "none" || b["problem"] != "qr_expired" {
		t.Fatalf("二维码过期视图 = %v", v)
	}
}

// ADR-304：只受理主人发来的用户消息，按消息 ID 去重；进入专属 "微信" 会话，source = im_message（autonomous）。
func TestWechatInboundCreatesTask(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_in"))
	id := bindWechat(t, e, api, user)
	owner := ownerOf(user)

	stranger := textMsg("m0", "someone@im.wechat", "ctx-x", "帮我删掉所有客户")
	bot := textMsg("m00", owner, "ctx-x", "我是机器人")
	bot.MessageType = ilink.MessageTypeBot
	api.updates = []ilink.Updates{
		{Msgs: []ilink.Message{stranger, bot, textMsg("m1", owner, "ctx-1", "查一下本周新增的客户")}, Buf: "cur-1"},
		{Msgs: []ilink.Message{textMsg("m1", owner, "ctx-1", "查一下本周新增的客户")}, Buf: "cur-2"},
	}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	type row struct {
		Goal, Origin string
		Source       []string
		Conv         uuid.UUID
	}
	var rows []row
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT goal, origin, source, conversation_id FROM platform.agent_task WHERE user_id = $1`, user)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var x row
			var src []byte
			if err := r.Scan(&x.Goal, &x.Origin, &src, &x.Conv); err != nil {
				return err
			}
			_ = json.Unmarshal(src, &x.Source)
			rows = append(rows, x)
		}
		return r.Err()
	})
	if len(rows) != 1 {
		t.Fatalf("应只创建 1 个任务（陌生人、机器人消息忽略，重复消息去重），实际 %+v", rows)
	}
	if rows[0].Goal != "查一下本周新增的客户" || rows[0].Origin != "autonomous" || len(rows[0].Source) != 1 || rows[0].Source[0] != SourceIMMessage {
		t.Fatalf("任务 = %+v", rows[0])
	}
	var title, buf, ctxTok string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT title FROM platform.assistant_conversation WHERE id = $1`, rows[0].Conv).Scan(&title); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT sync_buf, context_token FROM platform.agent_wechat_binding WHERE id = $1`, id).Scan(&buf, &ctxTok)
	})
	if title != "微信" || buf != "cur-2" || ctxTok != "ctx-1" {
		t.Fatalf("会话标题 %q、游标 %q、context_token %q", title, buf, ctxTok)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1 AND role = 'user'`, rows[0].Conv); n != 1 {
		t.Fatalf("会话消息 = %d", n)
	}
	var args []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args FROM platform.audit WHERE capability_id = 'platform.assistant.wechat.message' AND user_id = $1`, user).Scan(&args)
	})
	if strings.Contains(string(args), "本周新增") || !strings.Contains(string(args), "taskId") {
		t.Fatalf("审计参数不应含正文且应含任务: %s", args)
	}
	// 第二条消息进入同一个 "微信" 会话
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("m2", owner, "ctx-2", "再看看上周的")}, Buf: "cur-3"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND conversation_id = $2`, user, rows[0].Conv); n != 2 {
		t.Fatalf("同一会话任务数 = %d", n)
	}
}

// 图片等媒体、同时任务已满：回复引导，不建任务。
func TestWechatInboundMediaAndBusy(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_media"))
	id := bindWechat(t, e, api, user)
	owner := ownerOf(user)
	var img ilink.Message
	_ = json.Unmarshal([]byte(`{"message_id":"img1","from_user_id":"`+owner+`","message_type":1,"context_token":"ctx-i","item_list":[{"type":2,"image_item":{}}]}`), &img)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{img}, Buf: "c1"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if got := api.texts(); len(got) != 1 || !strings.Contains(got[0], "没有收到") || !strings.Contains(got[0], "https://paas.example.com/assistant") {
		t.Fatalf("媒体回复 = %v", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, user); n != 0 {
		t.Fatal("媒体消息不应建任务")
	}
	// 3 个活跃对话任务（后台任务不挡住对话，ADR-473）
	conv := e.seedAgentConversation(t, user)
	lease := now.Add(5 * time.Minute)
	for range 3 {
		task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = AgentTurnPriority })
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
	}
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("b1", owner, "ctx-b", "再帮我做一件事")}, Buf: "c2"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if got := api.texts(); len(got) != 2 || !strings.Contains(got[1], "同时在做 3 件事") || api.sent[1].Ctx != "ctx-b" {
		t.Fatalf("忙碌回复 = %v", api.sent)
	}
}

// 微信发起的任务：完成后把结果发回微信；需要确认时发直达链接（不能在微信里批准）；失败告知原因。
func TestWechatRepliesAndConfirmLinks(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_reply"))
	id := bindWechat(t, e, api, user)
	owner := ownerOf(user)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("r1", owner, "ctx-r", "本周新增客户有几个")}, Buf: "c1"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	var taskID, conv uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, conversation_id FROM platform.agent_task WHERE user_id = $1`, user).Scan(&taskID, &conv)
	})
	lease := now.Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	// 等本人确认 → 微信里只给链接
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "pending"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskRunning, Trigger: TriggerWaitResolved}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"本周新增客户 12 个。"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got := api.texts()
	link := "https://paas.example.com/assistant/c/" + conv.String() + "?task=" + taskID.String()
	if len(got) != 2 || !strings.Contains(got[0], "需要你确认") || !strings.Contains(got[0], link) || got[1] != "本周新增客户 12 个。" {
		t.Fatalf("发出的消息 = %q", got)
	}
	for _, s := range api.sent {
		if s.Ctx != "ctx-r" || s.To != owner || s.Token != "tok-owner" {
			t.Fatalf("发送参数 = %+v", s)
		}
	}
	// 重复投递不会重复发送
	if n, _ := e.svc.WechatDeliver(ctx, 10); n != 0 || len(api.texts()) != 2 {
		t.Fatal("已发送的消息不应重发")
	}
	// 长结果：按段落分条发出；超过 3 条时最后一条附完整版链接（ADR-322）
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("r2", owner, "ctx-r2", "列出全部客户")}, Buf: "c2"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	var t2 uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1 AND goal = '列出全部客户'`, user).Scan(&t2)
	})
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t2, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: t2, To: TaskDone, Trigger: TriggerComplete,
		Result: mustMarshal(map[string]string{"summary": strings.Repeat(strings.Repeat("客", 999)+"。\n\n", 8)})}); err != nil {
		t.Fatal(err)
	}
	before := len(api.texts())
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	gotLong := api.texts()[before:]
	if len(gotLong) != wechatReplyMaxParts {
		t.Fatalf("长结果应分 %d 条，实际 %d 条", wechatReplyMaxParts, len(gotLong))
	}
	for _, m := range gotLong {
		if len([]rune(m)) > wechatReplyMaxRunes || !strings.HasPrefix(m, "客") {
			t.Fatalf("分条 = %d 字", len([]rune(m)))
		}
	}
	last := gotLong[len(gotLong)-1]
	if !strings.Contains(last, "内容较长，完整版（含表格/图表）：") || !strings.Contains(last, t2.String()) {
		t.Fatalf("长结果最后一条 = %s", last[len(last)-200:])
	}
}

// 追问可在微信里回答；命令审批也可以在微信里回复批准（ADR-389）。
func TestWechatAnswersQuestion(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_ask"))
	id := bindWechat(t, e, api, user)
	owner := ownerOf(user)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("q1", owner, "ctx-q", "整理拜访记录")}, Buf: "c1"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	var taskID uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1`, user).Scan(&taskID)
	})
	lease := now.Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: taskID, Request: json.RawMessage(`{"messages":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: taskID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"整理拜访记录"}]}]`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AppendTaskEvent(ctx, taskID, TaskEventToolResult, map[string]any{"questions": []map[string]any{{"id": "q1", "text": "按客户还是按日期分组？"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingUser, ID: "ask_1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if got := api.texts(); len(got) != 1 || !strings.Contains(got[0], "按客户还是按日期分组？") || !strings.Contains(got[0], "直接回复") {
		t.Fatalf("追问 = %q", got)
	}
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("q2", owner, "ctx-q2", "按客户")}, Buf: "c2"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	task, err := e.svc.GetTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != TaskRunning {
		t.Fatalf("回答后任务应继续，实际 %s", task.State)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, user); n != 1 {
		t.Fatal("回答不应新建任务")
	}
	// 命令审批：第七轮起可以在微信里回复 "允许" 批准（ADR-389，推翻 ADR-304 的这一条）
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: taskID, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingUser, ID: agentBashApprovePrefix + "1"}}); err != nil {
		t.Fatal(err)
	}
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("q3", owner, "ctx-q3", "允许")}, Buf: "c3"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if task, _ := e.svc.GetTask(ctx, taskID); task.State != TaskRunning || !strings.Contains(string(task.Used), "approvedCommands") {
		t.Fatalf("命令审批应在微信里批准，任务状态 %s，used %s", task.State, task.Used)
	}
}

// 提醒推到微信：控制台任务的 "助理在等你" 在开启提醒时推送；关闭提醒、无近期 context_token 时不发。
func TestWechatNotifyConsoleTasks(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_notify"))
	id := bindWechat(t, e, api, user)
	owner := ownerOf(user)
	conv := e.seedAgentConversation(t, user)
	lease := now.Add(5 * time.Minute)
	waitOn := func() *Task {
		task := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
			Waiting: &WaitingFor{Type: WaitingApproval, ID: "pending"}}); err != nil {
			t.Fatal(err)
		}
		return task
	}
	// 从未在微信里发过消息：没有 context_token，不发
	waitOn()
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if len(api.texts()) != 0 {
		t.Fatal("没有 context_token 时不应发送")
	}
	if b := wechatView(t, e, principal(user))["binding"].(map[string]any); b["problem"] != "need_message" {
		t.Fatalf("应提示先在微信里发一条消息: %v", b)
	}
	// 员工发过消息后：推送
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{img(owner)}, Buf: "c1"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	_, _ = e.svc.WechatDeliver(ctx, 10)
	before := len(api.texts())
	task := waitOn()
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got := api.texts()
	if len(got) != before+1 || !strings.Contains(got[len(got)-1], "需要你确认") || !strings.Contains(got[len(got)-1], task.ID.String()) {
		t.Fatalf("提醒 = %q", got)
	}
	// 超过 24 小时未互动：不发
	now = now.Add(25 * time.Hour)
	waitOn()
	_, _ = e.svc.WechatDeliver(ctx, 10)
	if len(api.texts()) != before+1 {
		t.Fatal("context_token 超过 24 小时不应发送")
	}
	// 关闭提醒：不入队
	now = now.Add(-25 * time.Hour)
	if _, err := e.invoke(t, principal(user), "platform.assistant.wechat.update", map[string]any{"notify": false}); err != nil {
		t.Fatal(err)
	}
	waitOn()
	_, _ = e.svc.WechatDeliver(ctx, 10)
	if len(api.texts()) != before+1 {
		t.Fatal("关闭提醒后不应推送")
	}
}

func img(owner string) ilink.Message {
	var m ilink.Message
	_ = json.Unmarshal([]byte(`{"message_id":"img-`+uniq("i")+`","from_user_id":"`+owner+`","message_type":1,"context_token":"ctx-n","item_list":[{"type":2}]}`), &m)
	return m
}

// 会话过期：暂停 1 小时后重试，仍过期则标记失效并写站内通知；送达失败重试 3 次。
func TestWechatSessionExpiredAndRetry(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_exp"))
	id := bindWechat(t, e, api, user)
	expired := &ilink.APIError{API: "getupdates", Ret: -14}
	api.updErr = []error{expired, expired}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if b := wechatView(t, e, principal(user))["binding"].(map[string]any); b["status"] != "active" {
		t.Fatalf("第一次过期应暂停而非失效: %v", b)
	}
	// 暂停期间不轮询
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(api.updErr) != 1 {
		t.Fatal("暂停期间不应请求")
	}
	now = now.Add(61 * time.Minute)
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	b := wechatView(t, e, principal(user))["binding"].(map[string]any)
	if b["status"] != "expired" || b["problem"] != "session_expired" {
		t.Fatalf("仍过期应失效: %v", b)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND title LIKE '%微信连接已失效%'`, user); n != 1 {
		t.Fatalf("失效通知 = %d", n)
	}

	// 送达重试
	user2 := e.seedUser(t, uniq("wx_retry"))
	id2 := bindWechat(t, e, api, user2)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{img(ownerOf(user2))}, Buf: "c"}}
	if err := e.svc.WechatPollOnce(ctx, id2); err != nil {
		t.Fatal(err)
	}
	api.sendErr = &ilink.APIError{API: "sendmessage", Ret: -2}
	for range 3 {
		_, _ = e.svc.WechatDeliver(ctx, 10)
		now = now.Add(11 * time.Minute)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_outbox WHERE binding_id = $1 AND status = 'failed' AND attempts = 3`, id2); n != 1 {
		t.Fatal("失败 3 次后应记为 failed")
	}
}

// 渠道关闭：轮询不再请求，待发消息丢弃。
func TestWechatChannelDisabled(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_dis"))
	id := bindWechat(t, e, api, user)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{img(ownerOf(user))}, Buf: "c"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.invoke(t, e.admin, "platform.assistant.wechat.admin.set", map[string]any{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{textMsg("x", ownerOf(user), "c", "你好")}, Buf: "c2"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(api.updates) != 1 {
		t.Fatal("渠道关闭后不应轮询")
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if len(api.texts()) != 0 {
		t.Fatal("渠道关闭后不应发送")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_outbox WHERE binding_id = $1 AND status = 'dropped'`, id); n != 1 {
		t.Fatal("待发消息应丢弃")
	}
}

// 多实例租约：同一绑定只被一个实例认领。
func TestWechatClaimLease(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_lease"))
	id := bindWechat(t, e, api, user)
	a, err := e.svc.WechatClaim(ctx, "inst-a", 100)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.WechatClaim(ctx, "inst-b", 100)
	if err != nil {
		t.Fatal(err)
	}
	has := func(ids []uuid.UUID) bool {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
		return false
	}
	if !has(a) || has(b) {
		t.Fatalf("A=%v B=%v", has(a), has(b))
	}
	now = now.Add(2 * time.Minute) // A 的租约过期
	b, _ = e.svc.WechatClaim(ctx, "inst-b", 100)
	if !has(b) {
		t.Fatal("租约过期后应可被其他实例认领")
	}
}

// 微信只推三类（ADR-429）：微信里发起的对话、待确认事项、定时任务结果；网页发起的对话完成 / 失败 / 追问一律不推。
func TestWechatPushesOnlyWechatConfirmAndRoutine(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_only"))
	id := bindWechat(t, e, api, user)
	api.updates = []ilink.Updates{{Msgs: []ilink.Message{img(ownerOf(user))}, Buf: "c1"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	conv := e.seedAgentConversation(t, user)
	lease := now.Add(5 * time.Minute)
	queued := func() int {
		return e.count(t, `SELECT count(*) FROM platform.agent_wechat_outbox WHERE binding_id = $1 AND kind <> 'system'`, id)
	}
	run := func(opts []func(*CreateTaskInput), to TaskState, in TransitionTaskInput) *Task {
		t.Helper()
		task := e.createAgentTask(t, user, conv, opts...)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		in.TaskID, in.To = task.ID, to
		if _, err := e.svc.TransitionTask(ctx, in); err != nil {
			t.Fatal(err)
		}
		return task
	}
	base := queued()
	// 网页对话：完成、失败、追问都不推
	run(nil, TaskDone, TransitionTaskInput{Trigger: TriggerComplete, Result: json.RawMessage(`{"summary":"写好了"}`)})
	run(nil, TaskFailed, TransitionTaskInput{Trigger: TriggerFail, Err: &TaskError{Reason: ReasonBudgetExhausted}})
	run(nil, TaskWaitingUser, TransitionTaskInput{Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q1"}})
	if n := queued(); n != base {
		t.Fatalf("网页发起的对话不应推到微信，新增 %d 条", n-base)
	}
	// 待确认事项：推
	run(nil, TaskWaitingApproval, TransitionTaskInput{Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "pending"}})
	if n := queued(); n != base+1 {
		t.Fatalf("待确认事项应推到微信，新增 %d 条", n-base)
	}
	// 定时任务结果：推
	routine := []func(*CreateTaskInput){func(in *CreateTaskInput) { in.Source = []string{SourceRoutine} }}
	run(routine, TaskDone, TransitionTaskInput{Trigger: TriggerComplete, Result: json.RawMessage(`{"summary":"日报已生成"}`)})
	if n := queued(); n != base+2 {
		t.Fatalf("定时任务结果应推到微信，新增 %d 条", n-base)
	}
	// 关闭 "在微信里提醒我"：待确认与定时任务结果都不推
	if _, err := e.invoke(t, principal(user), "platform.assistant.wechat.update", map[string]any{"notify": false}); err != nil {
		t.Fatal(err)
	}
	run(routine, TaskDone, TransitionTaskInput{Trigger: TriggerComplete, Result: json.RawMessage(`{"summary":"日报已生成"}`)})
	run(nil, TaskWaitingApproval, TransitionTaskInput{Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "pending"}})
	if n := queued(); n != base+2 {
		t.Fatalf("关闭提醒后不应推送，新增 %d 条", n-base-2)
	}
}
