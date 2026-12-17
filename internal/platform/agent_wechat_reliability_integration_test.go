package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// 微信渠道可靠性（ADR-321）。

// wechatSeedOutbox 直接写一条待发消息（created_at 决定发送顺序），并给绑定补上新鲜的会话凭据。
func wechatSeedOutbox(t *testing.T, e *testEnv, binding, user uuid.UUID, text string, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(t, `UPDATE platform.agent_wechat_binding SET context_token = 'ctx-x', context_at = $2 WHERE id = $1`, binding, at)
	e.exec(t, `INSERT INTO platform.agent_wechat_outbox (id, binding_id, user_id, dedup_key, kind, text, status, next_at, created_at)
VALUES ($1, $2, $3, $4, 'system', $5, 'pending', $6, $6)`, id, binding, user, "t:"+id.String(), text, at)
	return id
}

func outboxStatus(t *testing.T, e *testEnv, id uuid.UUID) (status string, attempts int) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, attempts FROM platform.agent_wechat_outbox WHERE id = $1`, id).Scan(&status, &attempts)
	})
	return
}

// TestWechatDeliverNoResendAfterLaterFailure（审计 6.3-1）：同一批里后面一条出错（凭据解密失败）不得让前面已发出的消息回滚成未发送、
// 下一轮再发一遍；出错的那条单独记失败。发送带上出站记录 ID 作为 client_id（幂等）。
func TestWechatDeliverNoResendAfterLaterFailure(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	e.exec(t, `UPDATE platform.agent_wechat_outbox SET status = 'dropped' WHERE status = 'pending'`)
	ctx := context.Background()
	u1 := e.seedUser(t, uniq("wx_dl1"))
	u2 := e.seedUser(t, uniq("wx_dl2"))
	b1 := bindWechat(t, e, api, u1)
	b2 := bindWechat(t, e, api, u2)
	e.exec(t, `UPDATE platform.agent_wechat_binding SET token_cipher = 'broken' WHERE id = $1`, b2)
	dec := e.svc.d.DecryptSecret
	e.svc.d.DecryptSecret = func(c string) (string, error) {
		if c == "broken" {
			return "", errors.New("密文损坏")
		}
		return dec(c)
	}
	o1 := wechatSeedOutbox(t, e, b1, u1, "第一条", now.Add(-2*time.Minute))
	o2 := wechatSeedOutbox(t, e, b2, u2, "第二条", now.Add(-time.Minute))
	for range 3 {
		_, _ = e.svc.WechatDeliver(ctx, 10)
	}
	if got := api.texts(); len(got) != 1 || got[0] != "第一条" {
		t.Fatalf("发出的消息 = %q，第一条应只发一次", got)
	}
	if api.sent[0].ClientID != o1.String() {
		t.Fatalf("client_id = %q，want 出站记录 ID %s", api.sent[0].ClientID, o1)
	}
	if st, _ := outboxStatus(t, e, o1); st != "sent" {
		t.Fatalf("第一条状态 = %s", st)
	}
	if st, _ := outboxStatus(t, e, o2); st != "failed" {
		t.Fatalf("凭据解密失败的消息应记 failed，得到 %s", st)
	}
}

// TestWechatDeliverTimeBudget（审计 6.3-2）：一轮投递有总时长上限；超出的消息留到下一轮，不占住调用方。
func TestWechatDeliverTimeBudget(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	e.exec(t, `UPDATE platform.agent_wechat_outbox SET status = 'dropped' WHERE status = 'pending'`)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_budget"))
	b := bindWechat(t, e, api, u)
	for i := range 5 {
		wechatSeedOutbox(t, e, b, u, "消息"+string(rune('A'+i)), now.Add(-time.Duration(10-i)*time.Second))
	}
	old := wechatDeliverBudget
	wechatDeliverBudget = 250 * time.Millisecond
	defer func() { wechatDeliverBudget = old }()
	api.sendDelay = 100 * time.Millisecond
	start := time.Now()
	n, err := e.svc.WechatDeliver(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second || n >= 5 || n == 0 {
		t.Fatalf("一轮投递 %d 条，耗时 %s：应在时长上限内停止", n, d)
	}
	api.sendDelay = 0
	for range 3 {
		if _, err := e.svc.WechatDeliver(ctx, 50); err != nil {
			t.Fatal(err)
		}
	}
	if got := api.texts(); len(got) != 5 {
		t.Fatalf("剩余消息应在后续轮次发出，共发出 %d 条: %q", len(got), got)
	}
}

// TestWechatActivateRaceKeepsOldBinding（审计 6.3-3）：确认扫码时，扫码中的绑定已被结束（员工重新获取二维码 / 取消），
// 不得解除员工原来已绑定的微信。
func TestWechatActivateRaceKeepsOldBinding(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_race"))
	old := bindWechat(t, e, api, u)
	if _, err := e.invoke(t, principal(u), "platform.assistant.wechat.bind", nil); err != nil {
		t.Fatal(err)
	}
	var pending uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_wechat_binding WHERE user_id = $1 AND status = 'pending'`, u).Scan(&pending)
	})
	b, cfg, err := e.svc.loadWechatBinding(ctx, pending)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.agent_wechat_binding SET status = 'unbound', ended_at = now() WHERE id = $1`, pending)
	st := ilink.QRStatus{Status: ilink.QRConfirmed, BotToken: "tok-owner", BotID: "bot-x@im.bot", UserID: ownerOf(u)}
	if err := e.svc.wechatActivate(ctx, b, cfg, st); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_binding WHERE id = $1 AND status = 'active'`, old); n != 1 {
		t.Fatal("扫码中的绑定已结束时，原来的绑定不应被解除")
	}
}

// TestWechatPoisonInboundSkipped（审计 6.3-4）：一条入站消息处理反复失败时，达到上限后跳过它（推进游标、回复员工），
// 不再卡住整个绑定；之后的消息照常处理。
func TestWechatPoisonInboundSkipped(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_poison"))
	id := bindWechat(t, e, api, u)
	owner := ownerOf(u)
	// 文本里含 NUL：写入数据库必然失败（确定性错误）。
	bad := textMsg("p1", owner, "ctx-p", "坏\x00消息")
	for i := 0; i < wechatInboundMaxFailures; i++ {
		api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{bad}, Buf: "p1"})
		_ = e.svc.WechatPollOnce(ctx, id)
	}
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("p2", owner, "ctx-p", "你好")}, Buf: "p2"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND goal = '你好'`, u); n != 1 {
		t.Fatal("毒消息被跳过后，后续消息应照常处理")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_wechat_outbox WHERE binding_id = $1 AND text LIKE '%没能处理%'`, id); n != 1 {
		t.Fatal("跳过的消息应回复员工一次")
	}
}

// TestWechatPollBackoff（审计 6.3-5）：连续出错的退避从 5 秒倍增到 60 秒封顶。
func TestWechatPollBackoff(t *testing.T) {
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}
	for i, w := range want {
		if got := wechatPollBackoff(i + 1); got != w {
			t.Fatalf("第 %d 次出错退避 = %s，want %s", i+1, got, w)
		}
	}
	if wechatPollBackoff(0) != 0 {
		t.Fatal("没有出错时不退避")
	}
}

// TestWechatWorkerForgetGeneration（审计 6.3-12）：旧轮询协程退出时不得把同一绑定新启动的轮询取消掉。
func TestWechatWorkerForgetGeneration(t *testing.T) {
	w := &WechatWorker{pollers: map[uuid.UUID]wechatPoller{}}
	id := uuid.New()
	cancelled := false
	w.pollers[id] = wechatPoller{cancel: func() { cancelled = true }, gen: 2}
	w.forget(id, 1)
	if cancelled || len(w.pollers) != 1 {
		t.Fatal("旧代次的协程不应取消新轮询")
	}
	w.forget(id, 2)
	if !cancelled || len(w.pollers) != 0 {
		t.Fatal("同代次应移除")
	}
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWechatTyping（ADR-322）：员工在微信发来消息、助理开始处理时显示"对方正在输入"，处理期间每隔一段时间续发；
// 任务结束（含出错、等待确认）后取消。"/" 开头的指令不触发；typing_ticket 按用户缓存；取不到 ticket 时不发送、不影响回复。
func TestWechatTyping(t *testing.T) {
	now := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	old := wechatTypingInterval
	wechatTypingInterval = 30 * time.Millisecond
	defer func() { wechatTypingInterval = old }()
	u := e.seedUser(t, uniq("wx_typing"))
	id := bindWechat(t, e, api, u)
	owner := ownerOf(u)
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("t1", owner, "ctx-t", "帮我查一下本周的客户")}, Buf: "t1"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "续发正在输入", 3*time.Second, func() bool {
		n := 0
		for _, s := range api.typingCalls() {
			if s == ilink.TypingStart {
				n++
			}
		}
		return n >= 3
	})
	var taskID uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1`, u).Scan(&taskID)
	})
	if _, err := e.svc.CancelTask(ctx, taskID, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "任务结束后取消正在输入", 3*time.Second, func() bool {
		c := api.typingCalls()
		return len(c) > 0 && c[len(c)-1] == ilink.TypingCancel
	})
	n := len(api.typingCalls())
	time.Sleep(150 * time.Millisecond)
	if len(api.typingCalls()) != n {
		t.Fatal("取消后不应再续发")
	}
	if api.cfgCalls != 1 {
		t.Fatalf("getconfig 次数 = %d", api.cfgCalls)
	}
	// "/" 开头的指令不触发
	before := len(api.typingCalls())
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("t2", owner, "ctx-t", "/help")}, Buf: "t2"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(api.typingCalls()) != before {
		t.Fatal("指令不应触发正在输入")
	}
	// ticket 已缓存：同一用户的下一条消息不再 getconfig
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("t3", owner, "ctx-t", "再查一下上周的")}, Buf: "t3"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "第二条消息正在输入", 3*time.Second, func() bool { return len(api.typingCalls()) > before })
	if api.cfgCalls != 1 {
		t.Fatalf("ticket 应缓存，getconfig 次数 = %d", api.cfgCalls)
	}
	e.svc.wechatStopAllTyping()
}

// getconfig 失败：不发送正在输入，消息照常建任务。
func TestWechatTypingNoTicket(t *testing.T) {
	now := time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)
	api := &fakeWechat{cfgErr: errors.New("网络错误")}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_typing_nt"))
	id := bindWechat(t, e, api, u)
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("n1", ownerOf(u), "ctx-n", "你好")}, Buf: "n1"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(api.typingCalls()) != 0 {
		t.Fatal("没有 ticket 时不应发送")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, u); n != 1 {
		t.Fatal("取不到 ticket 不应影响处理")
	}
}

// ticket 缓存的刷新与失败退避（官方插件：成功后 24 小时内随机刷新；失败 2 秒起倍增、上限 1 小时；失败时沿用旧 ticket）。
func TestWechatTicketCacheBackoff(t *testing.T) {
	c := &wechatTicketEntry{}
	t0 := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	c.fail(t0)
	if c.nextAt.Sub(t0) != 2*time.Second {
		t.Fatalf("首次失败退避 = %s", c.nextAt.Sub(t0))
	}
	c.fail(t0)
	if c.nextAt.Sub(t0) != 4*time.Second {
		t.Fatalf("第二次失败退避 = %s", c.nextAt.Sub(t0))
	}
	for range 30 {
		c.fail(t0)
	}
	if c.nextAt.Sub(t0) != time.Hour {
		t.Fatalf("退避上限 = %s", c.nextAt.Sub(t0))
	}
	c.ok(t0, "tk")
	if d := c.nextAt.Sub(t0); d < 0 || d > 24*time.Hour || c.ticket != "tk" || c.delay != 0 {
		t.Fatalf("成功后 = %+v", c)
	}
	c.fail(t0)
	if c.ticket != "tk" {
		t.Fatal("失败时沿用旧 ticket")
	}
}

// 助理回复与提醒里的 Markdown 转成纯文本；中等长度的回复按段落分条、按顺序发出（ADR-322）。
func TestWechatReplyMarkdownAndSplit(t *testing.T) {
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_md"))
	id := bindWechat(t, e, api, u)
	finish := func(msgID, goal, summary string) uuid.UUID {
		t.Helper()
		api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg(msgID, ownerOf(u), "ctx-md", goal)}, Buf: msgID})
		if err := e.svc.WechatPollOnce(ctx, id); err != nil {
			t.Fatal(err)
		}
		var tid uuid.UUID
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1 AND goal = $2`, u, goal).Scan(&tid)
		})
		lease := now.Add(5 * time.Minute)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tid, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tid, To: TaskDone, Trigger: TriggerComplete,
			Result: mustMarshal(map[string]string{"summary": summary})}); err != nil {
			t.Fatal(err)
		}
		return tid
	}
	finish("m1", "本周客户", "## 本周客户\n\n| 客户 | 金额 |\n|---|---|\n| 华东 | **1,200** |\n\n- 跟进 [详情](https://x.y/z)")
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got := api.texts()
	if len(got) != 1 || got[0] != "【本周客户】\n\n客户：华东；金额：1,200\n\n• 跟进 详情（https://x.y/z）" {
		t.Fatalf("Markdown 回复 = %q", got)
	}
	// 中等长度（两段各 1000 字）→ 两条，顺序不变，不附链接
	finish("m2", "长一点", strings.Repeat("甲", 999)+"。\n\n"+strings.Repeat("乙", 999)+"。")
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got = api.texts()[1:]
	if len(got) != 2 || !strings.HasPrefix(got[0], "甲") || !strings.HasPrefix(got[1], "乙") || strings.Contains(got[1], "完整版") {
		t.Fatalf("分条 = %d 条", len(got))
	}
}

// 分条发送时前一条失败，后面的不能先发（同一任务的消息按顺序送达）。
func TestWechatSplitReplyKeepsOrderOnFailure(t *testing.T) {
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	api := &fakeWechat{}
	e := wechatTestEnv(t, api, &now)
	ctx := context.Background()
	u := e.seedUser(t, uniq("wx_order"))
	id := bindWechat(t, e, api, u)
	api.updates = append(api.updates, ilink.Updates{Msgs: []ilink.Message{textMsg("o1", ownerOf(u), "ctx-o", "两段")}, Buf: "o1"})
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	var tid uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM platform.agent_task WHERE user_id = $1`, u).Scan(&tid)
	})
	lease := now.Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tid, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tid, To: TaskDone, Trigger: TriggerComplete,
		Result: mustMarshal(map[string]string{"summary": strings.Repeat("甲", 999) + "。\n\n" + strings.Repeat("乙", 999) + "。"})}); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	api.sendErr = errors.New("网络错误")
	api.mu.Unlock()
	_, _ = e.svc.WechatDeliver(ctx, 10)
	api.mu.Lock()
	api.sendErr = nil
	api.mu.Unlock()
	// 第一条在退避中；第二条不能抢先发出
	_, _ = e.svc.WechatDeliver(ctx, 10)
	if got := api.texts(); len(got) != 0 {
		t.Fatalf("前一条未送达时后一条不应先发：%d 条", len(got))
	}
	now = now.Add(10 * time.Minute)
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got := api.texts()
	if len(got) != 2 || !strings.HasPrefix(got[0], "甲") || !strings.HasPrefix(got[1], "乙") {
		t.Fatalf("顺序 = %d 条", len(got))
	}
}
