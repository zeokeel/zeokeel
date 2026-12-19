package imbottest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// DingTalkMsg 描述一条机器人消息（CALLBACK /v1.0/im/bot/messages/get 的 data）。
type DingTalkMsg struct {
	MsgID          string
	ConversationID string
	Group          bool
	InAtList       bool
	SenderStaffID  string
	SenderID       string
	MsgType        string // 空为 text
	Text           string
	// WebhookExpired 为真时 sessionWebhookExpiredTime 取过去的时间。
	WebhookExpired bool
}

// DingTalkReply 是 sessionWebhook 收到的一次回复。
type DingTalkReply struct {
	Session string
	MsgType string
	Title   string
	Text    string
}

// DingTalkAck 是客户端对一帧的应答。
type DingTalkAck struct {
	Code      int
	MessageID string
	Message   string
	Data      string
}

// DingTalk 是钉钉 Stream 的 mock 服务器（协议见 open-dingtalk/dingtalk-stream-sdk-go）：
// /v1.0/gateway/connections/open 发放 endpoint 与 ticket；WebSocket 收发 JSON 帧（SYSTEM ping / disconnect、
// CALLBACK 机器人消息与应答）；另模拟 sessionWebhook 回复接口。
type DingTalk struct {
	ClientID, ClientSecret string

	srv *httptest.Server

	mu        sync.Mutex
	cur       *conn
	conns     int
	opens     int
	subs      []map[string]string
	ua        string
	acks      []DingTalkAck
	replies   []DingTalkReply
	replyCode int
	seq       int
	tickets   map[string]bool
	silent    bool

	cardFail  bool
	cards     map[string]*DingTalkCard
	cardOrder []string
}

// SetSilent 为真时服务端停止读取（也就不再回 WebSocket pong，模拟半死连接）。
func (m *DingTalk) SetSilent(v bool) {
	m.mu.Lock()
	m.silent = v
	c := m.cur
	m.mu.Unlock()
	if v && c != nil {
		_ = c.ws.SetReadDeadline(time.Now()) // 打断正在进行的读取
	}
}

// NewDingTalk 启动 mock 服务器。
func NewDingTalk(clientID, secret string) *DingTalk {
	m := &DingTalk{ClientID: clientID, ClientSecret: secret, tickets: map[string]bool{}}
	ws := websocket.Server{Handshake: m.handshake, Handler: m.serve}
	// 用一个分发函数而不是 ServeMux 注册路由：这是测试用的 mock，不属于平台路由（routecheck 只认 ServeMux 注册）。
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.cardRoute(w, r) {
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1.0/gateway/connections/open":
			m.open(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/robot/sendBySession":
			m.webhook(w, r)
		case r.URL.Path == "/connect":
			ws.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	return m
}

// URL 返回 OpenAPI 基地址。
func (m *DingTalk) URL() string { return m.srv.URL }

// Close 关闭服务器。
func (m *DingTalk) Close() { m.Drop(); m.srv.Close() }

// SetReplyCode 设置 sessionWebhook 返回的 errcode。
func (m *DingTalk) SetReplyCode(c int) { m.mu.Lock(); m.replyCode = c; m.mu.Unlock() }

func (m *DingTalk) open(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID      string              `json:"clientId"`
		ClientSecret  string              `json:"clientSecret"`
		Subscriptions []map[string]string `json:"subscriptions"`
		UA            string              `json:"ua"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	m.opens++
	ok := in.ClientID == m.ClientID && in.ClientSecret == m.ClientSecret
	if ok {
		m.subs, m.ua = in.Subscriptions, in.UA
	}
	m.seq++
	ticket := fmt.Sprintf("tk%d", m.seq)
	if ok {
		m.tickets[ticket] = true
	}
	m.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"InvalidAuthentication","message":"clientId or clientSecret invalid"}`))
		return
	}
	writeJSON(w, map[string]string{"endpoint": "ws" + strings.TrimPrefix(m.srv.URL, "http") + "/connect", "ticket": ticket})
}

func (m *DingTalk) handshake(_ *websocket.Config, r *http.Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := r.URL.Query().Get("ticket")
	if !m.tickets[t] {
		return fmt.Errorf("无效的 ticket %q", t)
	}
	delete(m.tickets, t) // ticket 只能用一次
	return nil
}

func (m *DingTalk) webhook(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
		Text struct {
			Content string `json:"content"`
		} `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	rep := DingTalkReply{Session: r.URL.Query().Get("session"), MsgType: in.MsgType, Title: in.Markdown.Title, Text: in.Markdown.Text}
	if in.MsgType == "text" {
		rep.Text = in.Text.Content
	}
	m.mu.Lock()
	m.replies = append(m.replies, rep)
	code := m.replyCode
	m.mu.Unlock()
	writeJSON(w, map[string]any{"errcode": code, "errmsg": map[bool]string{true: "ok", false: "send failed"}[code == 0]})
}

func (m *DingTalk) serve(ws *websocket.Conn) {
	c := &conn{ws: ws}
	m.mu.Lock()
	m.conns++
	m.cur = c
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.cur == c {
			m.cur = nil
		}
		m.mu.Unlock()
		_ = ws.Close()
	}()
	for {
		var f frame
		if err := codec.Receive(ws, &f); err != nil {
			for { // 静默：不再读取，直到连接被替换或断开
				m.mu.Lock()
				silent, cur := m.silent, m.cur
				m.mu.Unlock()
				if !silent || cur != c {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		var a struct {
			Code    int               `json:"code"`
			Headers map[string]string `json:"headers"`
			Message string            `json:"message"`
			Data    string            `json:"data"`
		}
		if json.Unmarshal(f.data, &a) != nil {
			continue
		}
		m.mu.Lock()
		m.acks = append(m.acks, DingTalkAck{Code: a.Code, MessageID: a.Headers["messageId"], Message: a.Message, Data: a.Data})
		m.mu.Unlock()
	}
}

func (m *DingTalk) push(typ, topic, data string) (string, bool) {
	m.mu.Lock()
	c := m.cur
	m.seq++
	id := fmt.Sprintf("mid_%d", m.seq)
	m.mu.Unlock()
	if c == nil {
		return "", false
	}
	b, _ := json.Marshal(map[string]any{
		"specVersion": "1.0", "type": typ,
		"headers": map[string]string{"topic": topic, "messageId": id, "contentType": "application/json", "time": fmt.Sprint(time.Now().UnixMilli())},
		"data":    data,
	})
	return id, c.send(frame{data: b}) == nil
}

// Ping 发 SYSTEM / ping，返回 messageId。
func (m *DingTalk) Ping(opaque string) string {
	id, _ := m.push("SYSTEM", "ping", fmt.Sprintf(`{"opaque":%q}`, opaque))
	return id
}

// Disconnect 发 SYSTEM / disconnect（要求客户端重连）。
func (m *DingTalk) Disconnect() { _, _ = m.push("SYSTEM", "disconnect", `{"reason":"server restart"}`) }

// Push 推送一条机器人消息，返回 messageId。
func (m *DingTalk) Push(msg DingTalkMsg) string {
	mt := msg.MsgType
	if mt == "" {
		mt = "text"
	}
	ct := "1"
	if msg.Group {
		ct = "2"
	}
	exp := time.Now().Add(90 * time.Minute).UnixMilli()
	if msg.WebhookExpired {
		exp = time.Now().Add(-time.Minute).UnixMilli()
	}
	data := map[string]any{
		"msgId": msg.MsgID, "conversationId": msg.ConversationID, "conversationType": ct, "isInAtList": msg.InAtList,
		"senderStaffId": msg.SenderStaffID, "senderId": msg.SenderID, "senderNick": "张三", "chatbotUserId": "bot",
		"sessionWebhook": m.srv.URL + "/robot/sendBySession?session=" + msg.MsgID, "sessionWebhookExpiredTime": exp,
		"createAt": time.Now().UnixMilli(), "msgtype": mt, "robotCode": m.ClientID,
	}
	switch mt {
	case "text":
		data["text"] = map[string]string{"content": msg.Text}
	case "richText":
		data["content"] = map[string]any{"richText": []any{map[string]string{"text": msg.Text}, map[string]string{"type": "picture", "downloadCode": "x"}}}
	case "audio":
		data["content"] = map[string]string{"recognition": msg.Text, "downloadCode": "x"}
	case "picture":
		data["content"] = map[string]string{"downloadCode": "x"}
	}
	b, _ := json.Marshal(data)
	id, _ := m.push("CALLBACK", "/v1.0/im/bot/messages/get", string(b))
	return id
}

// Drop 断开当前连接。
func (m *DingTalk) Drop() {
	m.mu.Lock()
	c := m.cur
	m.cur = nil
	m.mu.Unlock()
	if c != nil {
		_ = c.ws.Close()
	}
}

// Connected 报告是否有连接。
func (m *DingTalk) Connected() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.cur != nil }

// WaitConnected 等待出现连接。
func (m *DingTalk) WaitConnected(d time.Duration) bool { return waitFor(d, m.Connected) }

// Connections 返回建立过的连接数。
func (m *DingTalk) Connections() int { m.mu.Lock(); defer m.mu.Unlock(); return m.conns }

// Subscriptions 返回最近一次 connections/open 的订阅与 ua。
func (m *DingTalk) Subscriptions() ([]map[string]string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]map[string]string(nil), m.subs...), m.ua
}

// Acks 返回客户端的全部应答。
func (m *DingTalk) Acks() []DingTalkAck {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]DingTalkAck(nil), m.acks...)
}

// AckOf 返回对某个 messageId 的应答。
func (m *DingTalk) AckOf(id string) (DingTalkAck, bool) {
	for _, a := range m.Acks() {
		if a.MessageID == id {
			return a, true
		}
	}
	return DingTalkAck{}, false
}

// Replies 返回 sessionWebhook 收到的回复。
func (m *DingTalk) Replies() []DingTalkReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]DingTalkReply(nil), m.replies...)
}

// WaitReplies 等待至少 n 次回复。
func (m *DingTalk) WaitReplies(n int, d time.Duration) bool {
	return waitFor(d, func() bool { return len(m.Replies()) >= n })
}
