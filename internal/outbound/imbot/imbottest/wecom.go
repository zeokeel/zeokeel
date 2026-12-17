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

// WeComReply 是 mock 收到的一条 aibot_respond_msg（流式回复）。
type WeComReply struct {
	ReqID    string
	StreamID string
	Finish   bool
	Content  string
}

// WeComMsg 是推送给客户端的一条消息（aibot_msg_callback 的 body）。
type WeComMsg struct {
	MsgID    string
	ChatID   string // 群聊时非空
	ChatType string // single / group
	UserID   string
	MsgType  string // text / mixed / voice / image；空为 text
	Text     string
}

// WeCom 是企业微信智能机器人长连接的 mock 服务器（协议见 aibot-node-sdk src/ws.ts）：
// 校验 aibot_subscribe 的 bot_id / secret，应答 ping，记录 aibot_respond_msg 并应答回执。
type WeCom struct {
	BotID, Secret string

	srv *httptest.Server

	mu          sync.Mutex
	cur         *conn
	conns       int
	subscribed  int
	pings       int
	ignorePing  bool
	replyErr    int // 非 0 时回复回执带该 errcode
	replies     []WeComReply
	frames      []map[string]any
	seq         int
	authFailMsg string
}

// NewWeCom 启动 mock 服务器。
func NewWeCom(botID, secret string) *WeCom {
	m := &WeCom{BotID: botID, Secret: secret}
	m.srv = httptest.NewServer(websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler:   m.serve,
	})
	return m
}

// URL 返回 ws:// 地址。
func (m *WeCom) URL() string { return "ws" + strings.TrimPrefix(m.srv.URL, "http") }

// Close 关闭服务器。
func (m *WeCom) Close() { m.Drop(); m.srv.Close() }

// SetIgnorePing 为真时不应答心跳（模拟半死连接）。
func (m *WeCom) SetIgnorePing(v bool) { m.mu.Lock(); m.ignorePing = v; m.mu.Unlock() }

// SetReplyErr 设置回复回执的 errcode（0 为成功）。
func (m *WeCom) SetReplyErr(code int) { m.mu.Lock(); m.replyErr = code; m.mu.Unlock() }

// SetCredentials 修改期望的凭据。
func (m *WeCom) SetCredentials(botID, secret string) {
	m.mu.Lock()
	m.BotID, m.Secret = botID, secret
	m.mu.Unlock()
}

func (m *WeCom) serve(ws *websocket.Conn) {
	c := &conn{ws: ws}
	m.mu.Lock()
	m.conns++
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
			return
		}
		var in struct {
			Cmd     string            `json:"cmd"`
			Headers map[string]string `json:"headers"`
			Body    json.RawMessage   `json:"body"`
		}
		if err := json.Unmarshal(f.data, &in); err != nil {
			return
		}
		var raw map[string]any
		_ = json.Unmarshal(f.data, &raw)
		m.mu.Lock()
		m.frames = append(m.frames, raw)
		m.mu.Unlock()
		reqID := in.Headers["req_id"]
		switch in.Cmd {
		case "aibot_subscribe":
			var b struct {
				BotID  string `json:"bot_id"`
				Secret string `json:"secret"`
			}
			_ = json.Unmarshal(in.Body, &b)
			m.mu.Lock()
			ok := b.BotID == m.BotID && b.Secret == m.Secret
			m.mu.Unlock()
			if !ok {
				_ = c.send(ack(reqID, 40058, "invalid bot_id or secret"))
				return
			}
			m.mu.Lock()
			old := m.cur
			m.cur = c
			m.subscribed++
			m.mu.Unlock()
			if old != nil { // 同一机器人只能有一条连接：通知旧连接后关闭
				_ = old.send(eventFrame("disconnected_event"))
				_ = old.ws.Close()
			}
			_ = c.send(ack(reqID, 0, "ok"))
		case "ping":
			m.mu.Lock()
			m.pings++
			ignore := m.ignorePing
			m.mu.Unlock()
			if !ignore {
				_ = c.send(ack(reqID, 0, "ok"))
			}
		case "aibot_respond_msg":
			var b struct {
				MsgType string `json:"msgtype"`
				Stream  struct {
					ID      string `json:"id"`
					Finish  bool   `json:"finish"`
					Content string `json:"content"`
				} `json:"stream"`
			}
			_ = json.Unmarshal(in.Body, &b)
			m.mu.Lock()
			m.replies = append(m.replies, WeComReply{ReqID: reqID, StreamID: b.Stream.ID, Finish: b.Stream.Finish, Content: b.Stream.Content})
			code := m.replyErr
			m.mu.Unlock()
			if len(b.Stream.Content) > 20480 {
				code = 40080
			}
			if code != 0 {
				_ = c.send(ack(reqID, code, "reply failed"))
			} else {
				_ = c.send(ack(reqID, 0, "ok"))
			}
		}
	}
}

func ack(reqID string, code int, msg string) frame {
	b, _ := json.Marshal(map[string]any{"headers": map[string]string{"req_id": reqID}, "errcode": code, "errmsg": msg})
	return frame{data: b}
}

func eventFrame(eventType string) frame {
	b, _ := json.Marshal(map[string]any{
		"cmd":     "aibot_event_callback",
		"headers": map[string]string{"req_id": fmt.Sprintf("evt_%d", time.Now().UnixNano())},
		"body":    map[string]any{"msgtype": "event", "event": map[string]any{"eventtype": eventType}},
	})
	return frame{data: b}
}

// Push 向当前连接推送一条消息，返回回调的 req_id；没有连接时返回空串。
func (m *WeCom) Push(msg WeComMsg) string {
	m.mu.Lock()
	c := m.cur
	m.seq++
	reqID := fmt.Sprintf("cb_%d", m.seq)
	botID := m.BotID
	m.mu.Unlock()
	if c == nil {
		return ""
	}
	mt := msg.MsgType
	if mt == "" {
		mt = "text"
	}
	body := map[string]any{
		"msgid": msg.MsgID, "aibotid": botID, "chattype": msg.ChatType,
		"from": map[string]string{"userid": msg.UserID}, "msgtype": mt,
	}
	if msg.ChatID != "" {
		body["chatid"] = msg.ChatID
	}
	switch mt {
	case "text":
		body["text"] = map[string]string{"content": msg.Text}
	case "voice":
		body["voice"] = map[string]string{"content": msg.Text}
	case "mixed":
		body["mixed"] = map[string]any{"msg_item": []any{
			map[string]any{"msgtype": "text", "text": map[string]string{"content": msg.Text}},
			map[string]any{"msgtype": "image", "image": map[string]string{"url": "https://example.invalid/a.png"}},
		}}
	case "image":
		body["image"] = map[string]string{"url": "https://example.invalid/a.png"}
	}
	b, _ := json.Marshal(map[string]any{"cmd": "aibot_msg_callback", "headers": map[string]string{"req_id": reqID}, "body": body})
	if err := c.send(frame{data: b}); err != nil {
		return ""
	}
	return reqID
}

// Kick 模拟"在别处建立了新连接"：发 disconnected_event 后关闭当前连接。
func (m *WeCom) Kick() {
	m.mu.Lock()
	c := m.cur
	m.cur = nil
	m.mu.Unlock()
	if c != nil {
		_ = c.send(eventFrame("disconnected_event"))
		_ = c.ws.Close()
	}
}

// Drop 直接断开当前连接（模拟网络中断）。
func (m *WeCom) Drop() {
	m.mu.Lock()
	c := m.cur
	m.cur = nil
	m.mu.Unlock()
	if c != nil {
		_ = c.ws.Close()
	}
}

// Connected 报告当前是否有已订阅的连接。
func (m *WeCom) Connected() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.cur != nil }

// WaitConnected 等待出现已订阅的连接。
func (m *WeCom) WaitConnected(d time.Duration) bool { return waitFor(d, m.Connected) }

// Subscribed 返回成功订阅的次数（含重连）。
func (m *WeCom) Subscribed() int { m.mu.Lock(); defer m.mu.Unlock(); return m.subscribed }

// Connections 返回建立过的 WebSocket 连接数（含认证失败的）。
func (m *WeCom) Connections() int { m.mu.Lock(); defer m.mu.Unlock(); return m.conns }

// Pings 返回收到的心跳数。
func (m *WeCom) Pings() int { m.mu.Lock(); defer m.mu.Unlock(); return m.pings }

// Frames 返回收到的全部帧（解析为 JSON 对象）。
func (m *WeCom) Frames() []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]map[string]any(nil), m.frames...)
}

// Replies 返回收到的全部回复。
func (m *WeCom) Replies() []WeComReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]WeComReply(nil), m.replies...)
}

// WaitReplies 等待至少收到 n 条 finish=true 的回复。
func (m *WeCom) WaitReplies(n int, d time.Duration) bool {
	return waitFor(d, func() bool {
		k := 0
		for _, r := range m.Replies() {
			if r.Finish {
				k++
			}
		}
		return k >= n
	})
}

// FinalContents 按出现顺序返回每个流最后一次（finish=true）的内容。
func (m *WeCom) FinalContents() []string {
	var out []string
	for _, r := range m.Replies() {
		if r.Finish {
			out = append(out, r.Content)
		}
	}
	return out
}
