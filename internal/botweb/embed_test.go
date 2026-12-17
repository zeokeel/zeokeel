package botweb

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const testKey = "AbCdEfGhIjKlMnOpQrStUvWxYz012345"

type sseEvent struct {
	Event string
	Data  map[string]any
}

func readSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var out []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &cur.Data); err != nil {
				t.Fatalf("事件数据不是 JSON：%s", line)
			}
		case line == "" && cur.Event != "":
			out = append(out, cur)
			cur = sseEvent{}
		}
	}
	return out
}

func newEmbedEnv(t *testing.T) (*fakeBots, *Handler, uuid.UUID) {
	t.Helper()
	b := newFakeBots()
	bot := uuid.New()
	b.web[testKey] = WebTarget{ChannelID: uuid.New(), BotID: bot, Name: "人事小助手", Avatar: "🤖", Intro: "回答考勤与假期", Greeting: "你好，有什么可以帮你？",
		Internal: true, BotEnabled: true, ChannelEnabled: true}
	return b, New(testOptions(b)), bot
}

func do(h http.Handler, method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "198.51.100.7:5555"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func jsonOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是 JSON（%d）：%s", w.Code, w.Body.String())
	}
	return m
}

// 嵌入页面：任何网站都可以用 iframe 嵌入；不缓存；脚本与样式来自平台自身。
func TestEmbedPageAndAssets(t *testing.T) {
	_, h, _ := newEmbedEnv(t)
	w := do(h, "GET", "/bot/web/"+testKey, "")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("嵌入页：%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors *") || strings.Contains(csp, "'unsafe-inline'") && strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("嵌入页应允许任何网站嵌入、不允许内联脚本：%s", csp)
	}
	if w.Header().Get("X-Frame-Options") != "" {
		t.Fatal("嵌入页不能带 X-Frame-Options")
	}
	body := w.Body.String()
	for _, want := range []string{`<script src="/bot/static/embed-core.js"`, `<script src="/bot/static/embed.js"`, `/bot/static/embed.css`, `name="viewport"`, `lang="zh-CN"`} {
		if !strings.Contains(body, want) {
			t.Errorf("嵌入页缺少 %s", want)
		}
	}
	for _, f := range []string{"embed.js", "embed-core.js", "embed.css"} {
		w := do(h, "GET", "/bot/static/"+f, "")
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("静态文件 %s：%d", f, w.Code)
		}
	}
	if w := do(h, "GET", "/bot/static/../botweb.go", ""); w.Code == 200 {
		t.Fatal("不能读到静态目录以外的文件")
	}
	if w := do(h, "GET", "/bot/static/nope.js", ""); w.Code != 404 {
		t.Fatalf("不存在的静态文件应 404：%d", w.Code)
	}
}

func TestEmbedInfo(t *testing.T) {
	b, h, _ := newEmbedEnv(t)
	m := jsonOf(t, do(h, "GET", "/bot/web/"+testKey+"/info", ""))
	if m["available"] != true || m["name"] != "人事小助手" || m["greeting"] != "你好，有什么可以帮你？" || m["avatar"] != "🤖" || m["intro"] != "回答考勤与假期" {
		t.Fatalf("可用时的信息：%v", m)
	}
	if _, leaked := m["botId"]; leaked {
		t.Fatal("访客不需要机器人 ID")
	}
	// 渠道停用、机器人停用：给出友好的原因
	tg := b.web[testKey]
	tg.ChannelEnabled = false
	b.web[testKey] = tg
	m = jsonOf(t, do(h, "GET", "/bot/web/"+testKey+"/info", ""))
	if m["available"] != false || m["reason"] != "off" || !strings.Contains(m["message"].(string), "暂时停用") || m["name"] != "人事小助手" {
		t.Fatalf("渠道停用：%v", m)
	}
	tg.ChannelEnabled, tg.BotEnabled = true, false
	b.web[testKey] = tg
	m = jsonOf(t, do(h, "GET", "/bot/web/"+testKey+"/info", ""))
	if m["available"] != false || m["reason"] != "off" {
		t.Fatalf("机器人停用：%v", m)
	}
	// 密钥不存在或已重置
	w := do(h, "GET", "/bot/web/ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ/info", "")
	m = jsonOf(t, w)
	if w.Code != 404 || m["available"] != false || m["reason"] != "invalid" || !strings.Contains(m["message"].(string), "链接已失效") {
		t.Fatalf("无效密钥：%d %v", w.Code, m)
	}
}

func TestEmbedChatStreamsWithCitations(t *testing.T) {
	b, h, bot := newEmbedEnv(t)
	msgID := uuid.New()
	b.answer = streamAnswer("入职满 1 年享 5 天年假。", []Citation{{KBName: "人事制度", Title: "年假规定", Link: "/assistant/knowledge/kb1?page=x"}}, msgID)
	w := do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"v-1234567890","text":"  年假有几天？ "}`)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("聊天应以 SSE 返回：%d %s", w.Code, w.Body.String())
	}
	evs := readSSE(t, w.Body.String())
	var text string
	for _, e := range evs[:len(evs)-1] {
		if e.Event != "delta" {
			t.Fatalf("中间应只有 delta：%+v", e)
		}
		text += e.Data["text"].(string)
	}
	done := evs[len(evs)-1]
	if text != "入职满 1 年享 5 天年假。" || done.Event != "done" || done.Data["text"] != text || done.Data["messageId"] != msgID.String() {
		t.Fatalf("流式内容与结束事件：%q %+v", text, done)
	}
	cites := done.Data["citations"].([]any)
	c0 := cites[0].(map[string]any)
	if len(cites) != 1 || c0["title"] != "年假规定" || c0["kbName"] != "人事制度" || c0["url"] != "https://ai.example.com/assistant/knowledge/kb1?page=x" {
		t.Fatalf("内部机器人的引用带可点击的链接：%v", cites)
	}
	q := b.qs()[0]
	if q.BotID != bot || q.Channel != "web" || q.PeerKey != "web:v-1234567890" || q.Text != "年假有几天？" || q.IsGroup {
		t.Fatalf("交给问答服务的提问：%+v", q)
	}

	// 面向外部的机器人：访客打不开员工页面，引用只给标题
	tg := b.web[testKey]
	tg.Internal = false
	b.web[testKey] = tg
	evs = readSSE(t, do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"v-1234567890","text":"年假"}`).Body.String())
	c0 = evs[len(evs)-1].Data["citations"].([]any)[0].(map[string]any)
	if _, ok := c0["url"]; ok || c0["title"] != "年假规定" {
		t.Fatalf("外部机器人不给链接：%v", c0)
	}
}

func TestEmbedChatErrors(t *testing.T) {
	b, h, _ := newEmbedEnv(t)
	cases := []struct {
		body string
		code int
		msg  string
	}{
		{`{"visitor":"v-1234567890","text":"   "}`, 400, "请输入问题"},
		{`{"visitor":"bad id!","text":"hi"}`, 400, "刷新页面"},
		{`{"visitor":"v-1234567890","text":"` + strings.Repeat("长", 2001) + `"}`, 400, "2000 字"},
		{`not json`, 400, "刷新页面"},
	}
	for _, c := range cases {
		w := do(h, "POST", "/bot/web/"+testKey+"/chat", c.body)
		m := jsonOf(t, w)
		if w.Code != c.code || !strings.Contains(m["message"].(string), c.msg) {
			t.Errorf("%s：%d %v", c.body[:min(len(c.body), 40)], w.Code, m)
		}
	}
	if w := do(h, "POST", "/bot/web/ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ/chat", `{"visitor":"v-1234567890","text":"hi"}`); w.Code != 404 {
		t.Fatalf("无效密钥：%d", w.Code)
	}
	tg := b.web[testKey]
	tg.BotEnabled = false
	b.web[testKey] = tg
	w := do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"v-1234567890","text":"hi"}`)
	if m := jsonOf(t, w); w.Code != 409 || m["reason"] != "off" {
		t.Fatalf("停用时：%d %v", w.Code, m)
	}
	if len(b.qs()) != 0 {
		t.Fatal("出错的请求不应调用问答服务")
	}
	// 问答服务出错且没有给出回答：给一句业务化的提示
	tg.BotEnabled = true
	b.web[testKey] = tg
	b.answer = func(context.Context, Question, Sink) error { return ErrUnavailable }
	evs := readSSE(t, do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"v-1234567890","text":"hi"}`).Body.String())
	if len(evs) != 1 || evs[0].Event != "error" || !strings.Contains(evs[0].Data["message"].(string), "暂时停用") {
		t.Fatalf("问答服务不可用：%+v", evs)
	}
	b.answer = func(context.Context, Question, Sink) error { return context.DeadlineExceeded }
	evs = readSSE(t, do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"v-1234567890","text":"hi"}`).Body.String())
	if len(evs) != 1 || evs[0].Event != "error" || !strings.Contains(evs[0].Data["message"].(string), "稍后再试") {
		t.Fatalf("问答服务出错：%+v", evs)
	}
}

// 简单限流：每个访客每分钟若干次；同一 IP 另有总量上限（防止换访客标识刷）。
func TestEmbedRateLimit(t *testing.T) {
	b, _, _ := newEmbedEnv(t)
	o := testOptions(b)
	o.VisitorPerMinute, o.IPPerMinute = 2, 3
	h := New(o)
	ask := func(visitor string) *httptest.ResponseRecorder {
		return do(h, "POST", "/bot/web/"+testKey+"/chat", `{"visitor":"`+visitor+`","text":"hi"}`)
	}
	ask("visitor-aaaa")
	ask("visitor-aaaa")
	w := ask("visitor-aaaa")
	m := jsonOf(t, w)
	if w.Code != 429 || !strings.Contains(m["message"].(string), "提问太频繁") || w.Header().Get("Retry-After") == "" {
		t.Fatalf("同一访客超限：%d %v", w.Code, m)
	}
	if w := ask("visitor-bbbb"); w.Code != 200 {
		t.Fatalf("另一位访客不受影响：%d", w.Code)
	}
	if w := ask("visitor-cccc"); w.Code != 429 {
		t.Fatalf("同一 IP 超过总量：%d", w.Code)
	}
	if n := len(b.qs()); n != 3 {
		t.Fatalf("应只回答 3 次，实际 %d", n)
	}
}

// 访客 IP 解析与 httpx.ClientIP 一致（第 15.1.2 节）：全部 XFF 跳可信时取最左；解析失败回退对端；无效来源不参与 IP 限流。
func TestEmbedIPLimitUsesTrustedProxyRules(t *testing.T) {
	b, _, _ := newEmbedEnv(t)
	now := time.Unix(1000, 0)
	o := testOptions(b)
	o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	o.VisitorPerMinute, o.IPPerMinute = 100, 1
	o.Now = func() time.Time { return now }
	h := New(o)
	ask := func(remote, xff, visitor string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/bot/web/"+testKey+"/chat", strings.NewReader(`{"visitor":"`+visitor+`","text":"hi"}`))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// 全部跳可信：取最左的 XFF 地址作为限流键（不同可信代理对端共享同一客户端桶）。
	if w := ask("10.0.0.2:1", "10.1.1.1, 10.0.0.9", "visitor-aaaa"); w.Code != 200 {
		t.Fatalf("首次应允许：%d %s", w.Code, w.Body)
	}
	if w := ask("10.0.0.3:1", "10.1.1.1, 10.0.0.9", "visitor-bbbb"); w.Code != 429 {
		t.Fatalf("同一最左 XFF 应共用 IP 限额：%d %s", w.Code, w.Body)
	}
	// 可信代理链：从右往左取第一个不可信地址。
	if w := ask("10.0.0.2:1", "203.0.113.9, 10.0.0.1", "visitor-cccc"); w.Code != 200 {
		t.Fatalf("另一个客户端应允许：%d %s", w.Code, w.Body)
	}
	if w := ask("10.0.0.2:1", "203.0.113.9, 10.0.0.1", "visitor-dddd"); w.Code != 429 {
		t.Fatalf("同一客户端应受限：%d %s", w.Code, w.Body)
	}
	// 不可信对端：忽略 XFF，按对端地址限流。
	if w := ask("198.51.100.7:1", "203.0.113.20", "visitor-eeee"); w.Code != 200 {
		t.Fatalf("不可信来源首次应允许：%d %s", w.Code, w.Body)
	}
	if w := ask("198.51.100.7:1", "203.0.113.21", "visitor-ffff"); w.Code != 429 {
		t.Fatalf("不可信来源忽略 XFF，按对端限流：%d %s", w.Code, w.Body)
	}
	// XFF 解析失败：回退到对端地址。
	if w := ask("10.0.0.4:1", "garbage", "visitor-gggg"); w.Code != 200 {
		t.Fatalf("解析失败回退对端首次应允许：%d %s", w.Code, w.Body)
	}
	if w := ask("10.0.0.4:1", "also-bad", "visitor-hhhh"); w.Code != 429 {
		t.Fatalf("解析失败回退对端后应受限：%d %s", w.Code, w.Body)
	}
	// 对端无法解析：不参与 IP 限流（不把带端口/原始字符串当作 IP 键）。
	if w := ask("not-an-ip", "", "visitor-iiii"); w.Code != 200 {
		t.Fatalf("无效来源首次应允许：%d %s", w.Code, w.Body)
	}
	if w := ask("not-an-ip", "", "visitor-jjjj"); w.Code != 200 {
		t.Fatalf("无效来源不参与 IP 限流：%d %s", w.Code, w.Body)
	}
}

func TestEmbedFeedback(t *testing.T) {
	b, h, _ := newEmbedEnv(t)
	id := uuid.New()
	w := do(h, "POST", "/bot/web/"+testKey+"/feedback", `{"visitor":"v-1234567890","messageId":"`+id.String()+`","value":-1}`)
	if w.Code != 200 || len(b.feedback) != 1 || b.feedback[0] != -1 {
		t.Fatalf("点踩：%d %v", w.Code, b.feedback)
	}
	if w := do(h, "POST", "/bot/web/"+testKey+"/feedback", `{"visitor":"v-1234567890","messageId":"`+id.String()+`","value":5}`); w.Code != 400 {
		t.Fatalf("非法评价：%d", w.Code)
	}
	if w := do(h, "POST", "/bot/web/"+testKey+"/feedback", `{"visitor":"v-1234567890","messageId":"`+uuid.Nil.String()+`","value":1}`); w.Code != 404 {
		t.Fatalf("回答不存在：%d", w.Code)
	}
}
