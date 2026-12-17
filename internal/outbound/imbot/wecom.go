package imbot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 企业微信智能机器人长连接（规格第 23.6.3.1 节；协议对照 WecomTeam/aibot-node-sdk src/ws.ts）。
const (
	// WeComURL 是官方长连接地址（私有化版本到管理端查）。
	WeComURL = "wss://openws.work.weixin.qq.com"
	// WeComMaxBytes 是流式回复 content 的上限（UTF-8 字节，官方文档 101031）。
	WeComMaxBytes = 20480

	wecomCmdSubscribe = "aibot_subscribe"
	wecomCmdPing      = "ping"
	wecomCmdRespond   = "aibot_respond_msg"
	wecomCmdCallback  = "aibot_msg_callback"
	wecomCmdEvent     = "aibot_event_callback"
	wecomEventKicked  = "disconnected_event"
	wecomMaxMissed    = 2
)

// WeCom 是企业微信智能机器人的长连接客户端（BotID / Secret 认证，原生流式回复）。
type WeCom struct {
	WS            Dialer
	URL           string // 为空时为 WeComURL
	BotID, Secret string
	// Heartbeat 是心跳间隔，默认 30 秒；连续 2 次心跳没有回执即断开。
	Heartbeat time.Duration
	// AckTimeout 是等待回复回执与认证回执的时限，默认 5 秒（认证为 2 倍）。
	AckTimeout time.Duration
}

type wecomFrame struct {
	Cmd     string            `json:"cmd,omitempty"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body,omitempty"`
	ErrCode *int              `json:"errcode,omitempty"`
	ErrMsg  string            `json:"errmsg,omitempty"`
}

type wecomSession struct {
	b       *WeCom
	ws      *outbound.WebSocket
	done    chan struct{}
	missed  atomic.Int32
	kicked  atomic.Bool
	authAck chan wecomFrame

	mu    sync.Mutex
	acks  map[string]chan wecomFrame
	locks map[string]*reqLock
}

type reqLock struct {
	ch chan struct{}
	n  int
}

// Run 实现 Bot。
func (b *WeCom) Run(ctx context.Context, onReady func(), h Handler) error {
	url := b.URL
	if url == "" {
		url = WeComURL
	}
	ws, err := b.WS.DialWebSocket(ctx, url, nil)
	if err != nil {
		return fmt.Errorf("连接企业微信: %w", err)
	}
	s := &wecomSession{b: b, ws: ws, done: make(chan struct{}), authAck: make(chan wecomFrame, 1),
		acks: map[string]chan wecomFrame{}, locks: map[string]*reqLock{}}
	defer close(s.done)
	defer ws.Close()
	g, gctx := run.WithContext(ctx)
	stop := context.AfterFunc(gctx, func() { _ = ws.Close() })
	defer stop()
	g.Go("wecom-read", func(context.Context) error { return s.readLoop(h) })
	g.Go("wecom-main", func(ctx context.Context) error {
		if err := s.subscribe(ctx); err != nil {
			return err
		}
		if onReady != nil {
			onReady()
		}
		return s.heartbeat(ctx)
	})
	err = g.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (s *wecomSession) ackTimeout() time.Duration { return orDur(s.b.AckTimeout, 5*time.Second) }

func (s *wecomSession) subscribe(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"bot_id": s.b.BotID, "secret": s.b.Secret})
	if err := s.write(wecomFrame{Cmd: wecomCmdSubscribe, Headers: map[string]string{"req_id": newReqID(wecomCmdSubscribe)}, Body: body}); err != nil {
		return fmt.Errorf("发送订阅: %w", err)
	}
	t := time.NewTimer(2 * s.ackTimeout())
	defer t.Stop()
	select {
	case f := <-s.authAck:
		if f.ErrCode != nil && *f.ErrCode != 0 {
			return fmt.Errorf("%w：企业微信拒绝订阅（%d %s）", ErrAuth, *f.ErrCode, f.ErrMsg)
		}
		return nil
	case <-t.C:
		return errors.New("等待企业微信订阅回执超时")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *wecomSession) heartbeat(ctx context.Context) error {
	t := time.NewTicker(orDur(s.b.Heartbeat, 30*time.Second))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if s.missed.Load() >= wecomMaxMissed {
				return fmt.Errorf("%w：连续 %d 次心跳没有回执", ErrStale, wecomMaxMissed)
			}
			s.missed.Add(1)
			if err := s.write(wecomFrame{Cmd: wecomCmdPing, Headers: map[string]string{"req_id": newReqID(wecomCmdPing)}}); err != nil {
				return fmt.Errorf("%w：发送心跳: %v", ErrClosed, err)
			}
		}
	}
}

func (s *wecomSession) write(f wecomFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return s.ws.WriteText(b)
}

func (s *wecomSession) readLoop(h Handler) error {
	for {
		raw, _, err := s.ws.ReadMessage()
		if err != nil {
			if s.kicked.Load() {
				return ErrKicked
			}
			return fmt.Errorf("%w：%v", ErrClosed, err)
		}
		var f wecomFrame
		if err := json.Unmarshal(raw, &f); err != nil {
			continue // 忽略无法解析的帧
		}
		reqID := f.Headers["req_id"]
		switch f.Cmd {
		case wecomCmdCallback:
			if m, ok := parseWeComMessage(f.Body); ok && h != nil {
				h(m, &wecomReplier{s: s, reqID: reqID})
			}
		case wecomCmdEvent:
			var b struct {
				Event struct {
					EventType string `json:"eventtype"`
				} `json:"event"`
			}
			_ = json.Unmarshal(f.Body, &b)
			if b.Event.EventType == wecomEventKicked {
				s.kicked.Store(true)
				return ErrKicked
			}
		case "":
			switch {
			case strings.HasPrefix(reqID, wecomCmdSubscribe):
				if f.ErrCode != nil && *f.ErrCode != 0 { // 认证失败后对方会断开：由读循环直接返回，避免被随后的 EOF 覆盖
					return fmt.Errorf("%w：企业微信拒绝订阅（%d %s）", ErrAuth, *f.ErrCode, f.ErrMsg)
				}
				select {
				case s.authAck <- f:
				default:
				}
			case strings.HasPrefix(reqID, wecomCmdPing):
				s.missed.Store(0)
			default:
				s.mu.Lock()
				ch := s.acks[reqID]
				s.mu.Unlock()
				if ch != nil {
					select {
					case ch <- f:
					default:
					}
				}
			}
		}
	}
}

func parseWeComMessage(body json.RawMessage) (Message, bool) {
	var b struct {
		MsgID    string `json:"msgid"`
		ChatID   string `json:"chatid"`
		ChatType string `json:"chattype"`
		From     struct {
			UserID string `json:"userid"`
		} `json:"from"`
		MsgType string `json:"msgtype"`
		Text    *struct {
			Content string `json:"content"`
		} `json:"text"`
		Voice *struct {
			Content string `json:"content"`
		} `json:"voice"`
		Mixed *struct {
			Items []struct {
				MsgType string `json:"msgtype"`
				Text    *struct {
					Content string `json:"content"`
				} `json:"text"`
			} `json:"msg_item"`
		} `json:"mixed"`
	}
	if err := json.Unmarshal(body, &b); err != nil || b.MsgID == "" {
		return Message{}, false
	}
	m := Message{ID: b.MsgID, SenderID: b.From.UserID, Kind: b.MsgType, ChatID: b.From.UserID}
	if b.ChatType == "group" {
		// 群里只有 @ 机器人的消息才会推送（官方文档 100719）。
		m.IsGroup, m.Mentioned, m.ChatID = true, true, b.ChatID
	}
	switch {
	case b.Text != nil:
		m.Text = b.Text.Content
	case b.Voice != nil:
		m.Text = b.Voice.Content
	case b.Mixed != nil:
		var parts []string
		for _, it := range b.Mixed.Items {
			if it.Text != nil && strings.TrimSpace(it.Text.Content) != "" {
				parts = append(parts, strings.TrimSpace(it.Text.Content))
			}
		}
		m.Text = strings.Join(parts, "\n")
	}
	m.Text = StripLeadingMentions(m.Text)
	return m, true
}

// lock 串行化同一 req_id 的回复（官方 SDK 同样等上一条回执再发下一条）。
func (s *wecomSession) lock(ctx context.Context, reqID string) (func(), error) {
	s.mu.Lock()
	l := s.locks[reqID]
	if l == nil {
		l = &reqLock{ch: make(chan struct{}, 1)}
		s.locks[reqID] = l
	}
	l.n++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		l.n--
		if l.n == 0 {
			delete(s.locks, reqID)
		}
		s.mu.Unlock()
	}
	select {
	case l.ch <- struct{}{}:
		return func() { <-l.ch; release() }, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-s.done:
		release()
		return nil, ErrClosed
	}
}

// respond 发送一条 aibot_respond_msg 并等待回执。
func (s *wecomSession) respond(ctx context.Context, reqID string, body any) error {
	select {
	case <-s.done:
		return fmt.Errorf("回复企业微信：%w", ErrClosed)
	default:
	}
	unlock, err := s.lock(ctx, reqID)
	if err != nil {
		return fmt.Errorf("回复企业微信：%w", err)
	}
	defer unlock()
	ch := make(chan wecomFrame, 1)
	s.mu.Lock()
	s.acks[reqID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.acks, reqID)
		s.mu.Unlock()
	}()
	b, _ := json.Marshal(body)
	if err := s.write(wecomFrame{Cmd: wecomCmdRespond, Headers: map[string]string{"req_id": reqID}, Body: b}); err != nil {
		return fmt.Errorf("回复企业微信: %w", err)
	}
	t := time.NewTimer(s.ackTimeout())
	defer t.Stop()
	select {
	case f := <-ch:
		if f.ErrCode != nil && *f.ErrCode != 0 {
			return fmt.Errorf("企业微信拒绝回复（%d %s）", *f.ErrCode, f.ErrMsg)
		}
		return nil
	case <-t.C:
		return errors.New("等待企业微信回复回执超时")
	case <-s.done:
		return fmt.Errorf("回复企业微信：%w", ErrClosed)
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wecomReplier struct {
	s     *wecomSession
	reqID string
}

func (r *wecomReplier) MaxBytes() int { return WeComMaxBytes }

// Send 用一个立即结束的流发送整条回复。
func (r *wecomReplier) Send(ctx context.Context, text string) error {
	return r.s.respond(ctx, r.reqID, streamBody(newStreamID(), text, true))
}

// OpenStream 开启一个新的流（第一次 Update 即创建）。
func (r *wecomReplier) OpenStream(context.Context) (Stream, error) {
	return &wecomStream{r: r, id: newStreamID()}, nil
}

type wecomStream struct {
	r  *wecomReplier
	id string
}

func (s *wecomStream) Update(ctx context.Context, full string) error {
	return s.r.s.respond(ctx, s.r.reqID, streamBody(s.id, full, false))
}

func (s *wecomStream) Finish(ctx context.Context, full string) error {
	return s.r.s.respond(ctx, s.r.reqID, streamBody(s.id, full, true))
}

func streamBody(id, content string, finish bool) map[string]any {
	return map[string]any{"msgtype": "stream", "stream": map[string]any{"id": id, "finish": finish, "content": content}}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newReqID 生成 "<前缀>_<毫秒时间戳>_<随机>"，与官方 SDK 一致（回执按前缀区分类型）。
func newReqID(prefix string) string {
	return prefix + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "_" + randHex(4)
}

func newStreamID() string { return randHex(16) }
