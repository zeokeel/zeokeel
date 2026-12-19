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

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
)

// FeishuReply 是 mock 收到的一次"回复消息"调用。
type FeishuReply struct {
	MessageID string // 被回复的消息
	MsgType   string
	Content   string // content 字段原文（卡片 JSON）
	Markdown  string // 从卡片中取出的 markdown 组件内容
	CardID    string // 引用卡片实体发送时的 card_id（content 为 {"type":"card","data":{"card_id"}}）
}

// FeishuAck 是客户端对数据帧的应答。
type FeishuAck struct {
	MessageID string
	BizRT     string
	Payload   string
}

// FeishuMention 是消息里的一个 @。
type FeishuMention struct {
	Key, OpenID, Name string
}

// Feishu 是飞书长连接与开放接口的 mock 服务器（协议见 larksuite/oapi-sdk-go ws/）：
// /callback/ws/endpoint 发放连接地址；WebSocket 收发 protobuf 帧（ping/pong、事件数据帧与应答）；
// 另模拟 tenant_access_token、bot/v3/info 与"回复消息"接口。
type Feishu struct {
	AppID, AppSecret string
	BotOpenID        string
	PingSeconds      int // 下发的 ClientConfig.PingInterval

	srv *httptest.Server

	mu        sync.Mutex
	cur       *conn
	conns     int
	pings     int
	ignore    bool
	acks      []FeishuAck
	replies   []FeishuReply
	replyCode int
	endpoints int
	seq       uint64

	cardkit     bool
	cardUpdCode int
	cards       map[string]*FeishuCard
	cardOrder   []string
}

// NewFeishu 启动 mock 服务器。
func NewFeishu(appID, secret string) *Feishu {
	m := &Feishu{AppID: appID, AppSecret: secret, BotOpenID: "ou_bot", PingSeconds: 120}
	ws := websocket.Server{Handshake: func(*websocket.Config, *http.Request) error { return nil }, Handler: m.serve}
	// 用一个分发函数而不是 ServeMux 注册路由：这是测试用的 mock，不属于平台路由（routecheck 只认 ServeMux 注册）。
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if m.cardkitRoute(w, r) {
			return
		}
		switch {
		case r.Method == http.MethodPost && p == "/callback/ws/endpoint":
			m.endpoint(w, r)
		case r.Method == http.MethodPost && p == "/open-apis/auth/v3/tenant_access_token/internal":
			m.token(w, r)
		case r.Method == http.MethodGet && p == "/open-apis/bot/v3/info":
			m.botInfo(w, r)
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/open-apis/im/v1/messages/") && strings.HasSuffix(p, "/reply"):
			m.reply(w, r)
		case p == "/ws":
			ws.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	return m
}

// replyMessageID 取 /open-apis/im/v1/messages/{id}/reply 中的消息 ID。
func replyMessageID(p string) string {
	return strings.TrimSuffix(strings.TrimPrefix(p, "/open-apis/im/v1/messages/"), "/reply")
}

// URL 返回开放平台基地址（http://127.0.0.1:port）。
func (m *Feishu) URL() string { return m.srv.URL }

// Close 关闭服务器。
func (m *Feishu) Close() { m.Drop(); m.srv.Close() }

// SetIgnorePing 为真时不回 pong（模拟半死连接）。
func (m *Feishu) SetIgnorePing(v bool) { m.mu.Lock(); m.ignore = v; m.mu.Unlock() }

// SetReplyCode 设置"回复消息"接口返回的 code。
func (m *Feishu) SetReplyCode(c int) { m.mu.Lock(); m.replyCode = c; m.mu.Unlock() }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (m *Feishu) endpoint(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppID     string `json:"AppID"`
		AppSecret string `json:"AppSecret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	m.endpoints++
	ok := in.AppID == m.AppID && in.AppSecret == m.AppSecret
	ping := m.PingSeconds
	m.mu.Unlock()
	if !ok {
		writeJSON(w, map[string]any{"code": 10003, "msg": "invalid app_id or app_secret"})
		return
	}
	url := "ws" + strings.TrimPrefix(m.srv.URL, "http") + "/ws?device_id=dev1&service_id=33"
	writeJSON(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{
		"URL": url, "ClientConfig": map[string]any{"ReconnectCount": -1, "ReconnectInterval": 120, "ReconnectNonce": 30, "PingInterval": ping},
	}})
}

func (m *Feishu) token(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppID     string `json:"app_id"`
		AppSecret string `json:"app_secret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.AppID != m.AppID || in.AppSecret != m.AppSecret {
		writeJSON(w, map[string]any{"code": 10014, "msg": "app secret invalid"})
		return
	}
	writeJSON(w, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t-mock", "expire": 7200})
}

func (m *Feishu) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer t-mock"
}

func (m *Feishu) botInfo(w http.ResponseWriter, r *http.Request) {
	if !m.authorized(r) {
		writeJSON(w, map[string]any{"code": 99991663, "msg": "invalid token"})
		return
	}
	writeJSON(w, map[string]any{"code": 0, "msg": "ok", "bot": map[string]any{"open_id": m.BotOpenID, "app_name": "小助手"}})
}

func (m *Feishu) reply(w http.ResponseWriter, r *http.Request) {
	if !m.authorized(r) {
		writeJSON(w, map[string]any{"code": 99991663, "msg": "invalid token"})
		return
	}
	var in struct {
		MsgType string `json:"msg_type"`
		Content string `json:"content"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	rep := FeishuReply{MessageID: replyMessageID(r.URL.Path), MsgType: in.MsgType, Content: in.Content}
	var card struct {
		Body struct {
			Elements []struct {
				Tag     string `json:"tag"`
				Content string `json:"content"`
			} `json:"elements"`
		} `json:"body"`
	}
	var ref struct {
		Type string `json:"type"`
		Data struct {
			CardID string `json:"card_id"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(in.Content), &ref) == nil && ref.Type == "card" {
		rep.CardID = ref.Data.CardID
	}
	if json.Unmarshal([]byte(in.Content), &card) == nil {
		for _, e := range card.Body.Elements {
			if e.Tag == "markdown" {
				rep.Markdown += e.Content
			}
		}
	}
	m.mu.Lock()
	m.replies = append(m.replies, rep)
	code := m.replyCode
	m.mu.Unlock()
	if len(in.Content) > 30*1024 {
		code = 230025
	}
	if code != 0 {
		writeJSON(w, map[string]any{"code": code, "msg": "reply failed"})
		return
	}
	writeJSON(w, map[string]any{"code": 0, "msg": "success", "data": map[string]any{"message_id": "om_reply"}})
}

func (m *Feishu) serve(ws *websocket.Conn) {
	c := &conn{ws: ws}
	m.mu.Lock()
	m.conns++
	old := m.cur
	m.cur = c
	m.mu.Unlock()
	_ = old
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
			return
		}
		if !f.binary {
			continue
		}
		var fr imbot.FeishuFrame
		if err := fr.Unmarshal(f.data); err != nil {
			continue
		}
		switch fr.Method {
		case 0:
			if fr.Header("type") == "ping" {
				m.mu.Lock()
				m.pings++
				ignore := m.ignore
				ping := m.PingSeconds
				m.mu.Unlock()
				if ignore {
					continue
				}
				payload, _ := json.Marshal(map[string]any{"PingInterval": ping})
				pong := imbot.FeishuFrame{Service: fr.Service, Method: 0, Headers: []imbot.FeishuHeader{{Key: "type", Value: "pong"}}, Payload: payload}
				_ = c.send(frame{data: pong.Marshal(), binary: true})
			}
		case 1:
			m.mu.Lock()
			m.acks = append(m.acks, FeishuAck{MessageID: fr.Header("message_id"), BizRT: fr.Header("biz_rt"), Payload: string(fr.Payload)})
			m.mu.Unlock()
		}
	}
}

// PushEvent 推送一个事件（payload 为事件 JSON）；parts > 1 时拆包发送（sum / seq）。没有连接时返回 false。
func (m *Feishu) PushEvent(messageID string, payload []byte, parts int) bool {
	m.mu.Lock()
	c := m.cur
	m.seq++
	seq := m.seq
	m.mu.Unlock()
	if c == nil {
		return false
	}
	if parts < 1 {
		parts = 1
	}
	size := (len(payload) + parts - 1) / parts
	for i := 0; i < parts; i++ {
		lo, hi := i*size, (i+1)*size
		if hi > len(payload) {
			hi = len(payload)
		}
		fr := imbot.FeishuFrame{SeqID: seq, LogID: seq, Service: 33, Method: 1, Headers: []imbot.FeishuHeader{
			{Key: "type", Value: "event"}, {Key: "message_id", Value: messageID},
			{Key: "sum", Value: fmt.Sprint(parts)}, {Key: "seq", Value: fmt.Sprint(i)}, {Key: "trace_id", Value: "tr1"},
		}, Payload: payload[lo:hi]}
		if err := c.send(frame{data: fr.Marshal(), binary: true}); err != nil {
			return false
		}
	}
	return true
}

// FeishuText 描述一条 im.message.receive_v1 文本消息。
type FeishuText struct {
	MessageID, ChatID string
	ChatType          string // p2p / group
	SenderOpenID      string
	Text              string // 可含 @_user_N 占位符
	Mentions          []FeishuMention
	MessageType       string // 空为 text；"image" 等用于非文字消息
}

// TextEvent 生成 im.message.receive_v1 事件 JSON（schema 2.0）。
func TextEvent(t FeishuText) []byte {
	mt := t.MessageType
	if mt == "" {
		mt = "text"
	}
	content, _ := json.Marshal(map[string]string{"text": t.Text})
	if mt == "image" {
		content = []byte(`{"image_key":"img_v2_x"}`)
	}
	mentions := make([]any, 0, len(t.Mentions))
	for _, mt := range t.Mentions {
		mentions = append(mentions, map[string]any{"key": mt.Key, "id": map[string]string{"open_id": mt.OpenID}, "name": mt.Name})
	}
	ev := map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": "ev_" + t.MessageID, "event_type": "im.message.receive_v1", "create_time": "1700000000000", "app_id": "cli_x", "tenant_key": "tk"},
		"event": map[string]any{
			"sender": map[string]any{"sender_id": map[string]string{"open_id": t.SenderOpenID, "union_id": "on_x"}, "sender_type": "user"},
			"message": map[string]any{"message_id": t.MessageID, "chat_id": t.ChatID, "chat_type": t.ChatType,
				"message_type": mt, "content": string(content), "mentions": mentions},
		},
	}
	b, _ := json.Marshal(ev)
	return b
}

// PushText 推送一条文本消息事件。
func (m *Feishu) PushText(t FeishuText) bool { return m.PushEvent(t.MessageID, TextEvent(t), 1) }

// Drop 断开当前连接。
func (m *Feishu) Drop() {
	m.mu.Lock()
	c := m.cur
	m.cur = nil
	m.mu.Unlock()
	if c != nil {
		_ = c.ws.Close()
	}
}

// Connected 报告当前是否有连接。
func (m *Feishu) Connected() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.cur != nil }

// WaitConnected 等待出现连接。
func (m *Feishu) WaitConnected(d time.Duration) bool { return waitFor(d, m.Connected) }

// Connections 返回建立过的连接数。
func (m *Feishu) Connections() int { m.mu.Lock(); defer m.mu.Unlock(); return m.conns }

// Pings 返回收到的 ping 数。
func (m *Feishu) Pings() int { m.mu.Lock(); defer m.mu.Unlock(); return m.pings }

// Acks 返回客户端对数据帧的应答。
func (m *Feishu) Acks() []FeishuAck {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]FeishuAck(nil), m.acks...)
}

// Replies 返回"回复消息"调用。
func (m *Feishu) Replies() []FeishuReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]FeishuReply(nil), m.replies...)
}

// WaitReplies 等待至少 n 次回复。
func (m *Feishu) WaitReplies(n int, d time.Duration) bool {
	return waitFor(d, func() bool { return len(m.Replies()) >= n })
}
