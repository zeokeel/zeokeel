package botweb

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
	"github.com/zeokeel/zeokeel/internal/outbound/wxmp/wxmptest"
)

const mpAESKey = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

type httpDoer struct{}

func (httpDoer) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return http.DefaultClient.Do(req.WithContext(ctx))
}

type mpEnv struct {
	b    *fakeBots
	h    *Handler
	srv  *wxmptest.Server
	bot  uuid.UUID
	cb   wxmptest.Callback
	path string
}

func newMPEnv(t *testing.T, safe bool) *mpEnv {
	t.Helper()
	b := newFakeBots()
	srv := wxmptest.New(t, "wxAPP", "sec")
	bot := uuid.New()
	tg := MPTarget{ChannelID: uuid.New(), BotID: bot, Name: "人事小助手", Greeting: "欢迎关注，有问题直接问我。", Token: "tok123", AppID: "wxAPP", AppSecret: "sec",
		BotEnabled: true, ChannelEnabled: true}
	cb := wxmptest.Callback{Token: "tok123", AppID: "wxAPP"}
	if safe {
		tg.AESKey, cb.AESKey = mpAESKey, mpAESKey
	}
	b.mp[bot] = tg
	o := testOptions(b)
	o.Sender = &wxmp.Client{HTTP: httpDoer{}, BaseURL: srv.URL}
	return &mpEnv{b: b, h: New(o), srv: srv, bot: bot, cb: cb, path: "/bot/mp/" + bot.String()}
}

func (e *mpEnv) push(t *testing.T, plain []byte) (*httptest.ResponseRecorder, wxmp.Message, bool) {
	t.Helper()
	q, body, err := e.cb.Push("oUser1", plain)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", e.path+"?"+q.Encode(), bytes.NewReader(body))
	w := httptest.NewRecorder()
	start := time.Now()
	e.h.ServeHTTP(w, r)
	if d := time.Since(start); d > 4500*time.Millisecond {
		t.Fatalf("被动回复必须在 5 秒内返回，用了 %v", d)
	}
	m, ok, err := e.cb.OpenReply(w.Body.Bytes())
	if err != nil {
		t.Fatalf("解开被动回复：%v（%s）", err, w.Body.String())
	}
	return w, m, ok
}

// 服务器配置校验：签名对就原样返回 echostr，并记为已连通；签名不对拒绝。
func TestMPVerify(t *testing.T) {
	for _, safe := range []bool{false, true} {
		e := newMPEnv(t, safe)
		q := e.cb.Verify("echo-123")
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, httptest.NewRequest("GET", e.path+"?"+q.Encode(), nil))
		if w.Code != 200 || w.Body.String() != "echo-123" {
			t.Fatalf("校验（安全模式=%v）：%d %q", safe, w.Code, w.Body.String())
		}
		if e.b.lastStatus() != "connected:" {
			t.Fatalf("校验通过应记为已连通：%v", e.b.statusList())
		}
		q.Set("signature", "0000")
		w = httptest.NewRecorder()
		e.h.ServeHTTP(w, httptest.NewRequest("GET", e.path+"?"+q.Encode(), nil))
		if w.Code != 403 || strings.Contains(w.Body.String(), "echo") {
			t.Fatalf("签名不对应拒绝：%d", w.Code)
		}
		if s := e.b.lastStatus(); !strings.HasPrefix(s, "error:") || !strings.Contains(s, "令牌") {
			t.Fatalf("签名不对应说明原因：%v", e.b.statusList())
		}
	}
	e := newMPEnv(t, false)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", "/bot/mp/"+uuid.NewString()+"?"+e.cb.Verify("x").Encode(), nil))
	if w.Code != 404 {
		t.Fatalf("没有这个服务号渠道：%d", w.Code)
	}
	w = httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", "/bot/mp/not-a-uuid", nil))
	if w.Code != 404 {
		t.Fatalf("非法地址：%d", w.Code)
	}
}

// 回答得快：直接被动回复答案（纯文本），不占用客服消息条数。
func TestMPFastAnswerPassive(t *testing.T) {
	for _, safe := range []bool{false, true} {
		e := newMPEnv(t, safe)
		e.b.answer = streamAnswer("**年假**：入职满 1 年 5 天。", nil, uuid.New())
		_, m, ok := e.push(t, wxmptest.Text("gh_test", "oUser1", "年假有几天", "1001"))
		if !ok || m.Type != "text" || m.Content != "年假：入职满 1 年 5 天。" || m.ToUser != "oUser1" || m.FromUser != "gh_test" {
			t.Fatalf("被动回复（安全模式=%v）：%+v %v", safe, m, ok)
		}
		q := e.b.qs()[0]
		if q.Channel != "mp" || q.PeerKey != "user:oUser1" || q.Text != "年假有几天" || q.MessageID != "1001" || q.BotID != e.bot {
			t.Fatalf("交给问答服务的提问：%+v", q)
		}
		time.Sleep(50 * time.Millisecond)
		if len(e.srv.Sent()) != 0 {
			t.Fatalf("已经被动回复的不再发客服消息：%+v", e.srv.Sent())
		}
	}
}

// 回答得慢：5 秒内先回"正在查询…"，答案生成后用客服消息发出；引用附在后面。
func TestMPSlowAnswerViaCustomerMessage(t *testing.T) {
	e := newMPEnv(t, true)
	release := make(chan struct{})
	e.b.answer = func(ctx context.Context, q Question, sink Sink) error {
		<-release
		sink.Done("工作日加班按 1.5 倍计算。", []Citation{{Title: "加班规定", KBName: "人事制度", Link: "/assistant/knowledge/k?page=p"}}, uuid.New())
		return nil
	}
	_, m, ok := e.push(t, wxmptest.Text("gh_test", "oUser1", "加班费怎么算", "2001"))
	if !ok || !strings.Contains(m.Content, "正在查询") {
		t.Fatalf("应先回正在查询：%+v", m)
	}
	close(release)
	waitFor(t, "客服消息", func() bool { return len(e.srv.Sent()) == 1 })
	s := e.srv.Sent()[0]
	if s.ToUser != "oUser1" || !strings.Contains(s.Content, "工作日加班按 1.5 倍计算。") || !strings.Contains(s.Content, "加班规定（人事制度）") {
		t.Fatalf("客服消息：%+v", s)
	}
	if strings.Contains(s.Content, "](") || strings.Contains(s.Content, "**") {
		t.Fatalf("服务号不支持 Markdown，应为纯文本：%q", s.Content)
	}
}

// 长回答：按上限分成多条客服消息（不超过 5 条）。
func TestMPLongAnswerSplit(t *testing.T) {
	e := newMPEnv(t, false)
	long := strings.Repeat("制", 1300)
	e.b.answer = func(ctx context.Context, q Question, sink Sink) error {
		sink.Done(long, nil, uuid.New())
		return nil
	}
	_, m, _ := e.push(t, wxmptest.Text("gh_test", "oUser1", "长问题", "3001"))
	if len([]rune(m.Content)) != mpPartRunes {
		t.Fatalf("答案已经好了但一条装不下：被动回复第一条，其余用客服消息：%d 字", len([]rune(m.Content)))
	}
	waitFor(t, "分条", func() bool { return len(e.srv.Sent()) == 2 })
	got := m.Content
	for _, s := range e.srv.Sent() {
		if n := len([]rune(s.Content)); n > mpPartRunes {
			t.Fatalf("每条不超过 %d 字，实际 %d", mpPartRunes, n)
		}
		got += s.Content
	}
	if got != long {
		t.Fatalf("分条后内容应完整")
	}
}

func TestMPEventsAndNonText(t *testing.T) {
	e := newMPEnv(t, false)
	_, m, ok := e.push(t, wxmptest.Event("gh_test", "oUser1", "subscribe"))
	if !ok || m.Content != "欢迎关注，有问题直接问我。" {
		t.Fatalf("关注时回开场白：%+v", m)
	}
	w, _, ok := e.push(t, wxmptest.Event("gh_test", "oUser1", "unsubscribe"))
	if ok || w.Body.String() != "success" {
		t.Fatalf("其他事件回 success：%q", w.Body.String())
	}
	_, m, ok = e.push(t, wxmptest.Media("gh_test", "oUser1", "image", "4001"))
	if !ok || !strings.Contains(m.Content, "文字") {
		t.Fatalf("图片：%+v", m)
	}
	if len(e.b.qs()) != 0 {
		t.Fatal("事件与图片不调用问答服务")
	}
}

// 同一条消息（微信超时重试）只回答一次。
func TestMPDuplicateMessage(t *testing.T) {
	e := newMPEnv(t, false)
	plain := wxmptest.Text("gh_test", "oUser1", "年假", "5001")
	e.push(t, plain)
	w, _, ok := e.push(t, plain)
	if ok || w.Body.String() != "success" {
		t.Fatalf("重试的消息回 success：%q", w.Body.String())
	}
	if n := len(e.b.qs()); n != 1 {
		t.Fatalf("只回答一次，实际 %d", n)
	}
}

func TestMPDisabled(t *testing.T) {
	e := newMPEnv(t, false)
	tg := e.b.mp[e.bot]
	tg.ChannelEnabled = false
	e.b.mp[e.bot] = tg
	w, _, ok := e.push(t, wxmptest.Text("gh_test", "oUser1", "年假", "6001"))
	if ok || w.Body.String() != "success" {
		t.Fatalf("渠道停用：静默回 success：%q", w.Body.String())
	}
	tg.ChannelEnabled, tg.BotEnabled = true, false
	e.b.mp[e.bot] = tg
	_, m, ok := e.push(t, wxmptest.Text("gh_test", "oUser1", "年假", "6002"))
	if !ok || !strings.Contains(m.Content, "暂时停用") {
		t.Fatalf("机器人停用：告诉提问人：%+v", m)
	}
	if len(e.b.qs()) != 0 {
		t.Fatal("停用时不调用问答服务")
	}
}

func TestMPSignatureAndDecryptErrors(t *testing.T) {
	e := newMPEnv(t, true)
	q, body, _ := e.cb.Push("oUser1", wxmptest.Text("gh_test", "oUser1", "hi", "7001"))
	q.Set("msg_signature", "bad")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("POST", e.path+"?"+q.Encode(), bytes.NewReader(body)))
	if w.Code != 403 {
		t.Fatalf("消息签名不对：%d", w.Code)
	}
	// 平台填的 EncodingAESKey 与公众平台不一致
	tg := e.b.mp[e.bot]
	tg.AESKey = strings.Repeat("B", 43)
	e.b.mp[e.bot] = tg
	q, body, _ = e.cb.Push("oUser1", wxmptest.Text("gh_test", "oUser1", "hi", "7002"))
	w = httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("POST", e.path+"?"+q.Encode(), bytes.NewReader(body)))
	if w.Code != 200 || w.Body.String() != "success" {
		t.Fatalf("解不开时回 success 并记录原因：%d %q", w.Code, w.Body.String())
	}
	if s := e.b.lastStatus(); !strings.Contains(s, "EncodingAESKey") {
		t.Fatalf("应说明密钥不一致：%v", e.b.statusList())
	}
	// 公众平台选了安全模式，这里没填密钥
	tg.AESKey = ""
	e.b.mp[e.bot] = tg
	q, body, _ = e.cb.Push("oUser1", wxmptest.Text("gh_test", "oUser1", "hi", "7003"))
	w = httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("POST", e.path+"?"+q.Encode(), bytes.NewReader(body)))
	if s := e.b.lastStatus(); w.Body.String() != "success" || !strings.Contains(s, "安全模式") {
		t.Fatalf("没填密钥：%q %v", w.Body.String(), e.b.statusList())
	}
	// URL 签名不对
	q, body, _ = e.cb.Push("oUser1", wxmptest.Text("gh_test", "oUser1", "hi", "7004"))
	q.Set("signature", "bad")
	w = httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("POST", e.path+"?"+q.Encode(), bytes.NewReader(body)))
	if w.Code != 403 {
		t.Fatalf("URL 签名不对：%d", w.Code)
	}
	_ = url.Values{}
}

// 客服消息发不出去：凭据、IP 白名单、接口权限的问题记到渠道状态，管理员能看到原因。
func TestMPCustomerMessageErrorsRecorded(t *testing.T) {
	e := newMPEnv(t, false)
	e.b.answer = func(ctx context.Context, q Question, sink Sink) error {
		time.Sleep(400 * time.Millisecond)
		sink.Done("答案", nil, uuid.New())
		return nil
	}
	e.srv.FailToken(40164)
	e.push(t, wxmptest.Text("gh_test", "oUser1", "问", "8001"))
	waitFor(t, "记录原因", func() bool { return strings.Contains(e.b.lastStatus(), "IP 白名单") })
	if !strings.HasPrefix(e.b.lastStatus(), "error:") {
		t.Fatalf("应记为出错：%v", e.b.statusList())
	}
	// 48 小时窗口：只影响这一位用户，不改渠道状态
	e.srv.FailToken(0)
	e.srv.FailSend(45015)
	before := len(e.b.statusList())
	e.push(t, wxmptest.Text("gh_test", "oUser1", "问", "8002"))
	time.Sleep(700 * time.Millisecond)
	for _, s := range e.b.statusList()[before:] {
		if strings.HasPrefix(s, "error:") {
			t.Fatalf("48 小时窗口不应把渠道记为出错：%v", e.b.statusList())
		}
	}
}
