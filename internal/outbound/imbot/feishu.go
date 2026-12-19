package imbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 飞书长连接（规格第 23.6.3.1 节；协议对照 larksuite/oapi-sdk-go ws/）。
const (
	FeishuBaseURL = "https://open.feishu.cn"
	LarkBaseURL   = "https://open.larksuite.com"
	// FeishuMaxBytes 是单条回复的分条上限：卡片请求体 30 KB，留出 JSON 转义余量（ADR-400）。
	FeishuMaxBytes = 20000

	feishuEventMessage   = "im.message.receive_v1"
	feishuCodeBusy       = 1
	feishuCodeInternal   = 1000040343
	feishuDefaultPing    = 120 * time.Second
	feishuFragmentExpiry = 10 * time.Second
)

// TenantTokener 取企业自建应用的 tenant_access_token（*imapi.Feishu 满足）。
type TenantTokener interface {
	TenantToken(ctx context.Context, domain, appID, secret string) (string, error)
}

// Feishu 是飞书企业自建应用的长连接客户端（App ID / App Secret），收 im.message.receive_v1，用卡片回复。
type Feishu struct {
	WS     Dialer
	HTTP   HTTPDoer
	Tokens TenantTokener
	// BaseURL 非空时覆盖按 Domain 选择的地址（测试指向 mock）。
	BaseURL string
	// Domain 为 "lark" 时用国际版地址。
	Domain           string
	AppID, AppSecret string
	// PingInterval 非 0 时固定心跳间隔（测试用）；否则用服务端下发的 ClientConfig.PingInterval（默认 120 秒）。
	PingInterval time.Duration
	// Grace 是存活判定的宽限，默认 5 秒。
	Grace time.Duration

	// cardOffUntil 是暂停尝试流式卡片的截止时间（UnixNano；0 为不暂停），见 feishu_card.go。
	cardOffUntil atomic.Int64
}

func (b *Feishu) base() string {
	switch {
	case b.BaseURL != "":
		return strings.TrimRight(b.BaseURL, "/")
	case b.Domain == "lark":
		return LarkBaseURL
	}
	return FeishuBaseURL
}

type feishuSession struct {
	b         *Feishu
	ws        *outbound.WebSocket
	serviceID int32
	botOpenID string
	ping      atomic.Int64 // 当前心跳间隔（纳秒）
	wmu       sync.Mutex

	fmu   sync.Mutex
	frags map[string]*feishuFrags
}

type feishuFrags struct {
	parts [][]byte
	at    time.Time
}

// Run 实现 Bot。
func (b *Feishu) Run(ctx context.Context, onReady func(), h Handler) error {
	wsURL, ping, err := b.endpoint(ctx)
	if err != nil {
		return err
	}
	u, err := url.Parse(wsURL)
	if err != nil {
		return fmt.Errorf("飞书下发的连接地址无效: %w", err)
	}
	svc, _ := strconv.ParseInt(u.Query().Get("service_id"), 10, 32)
	s := &feishuSession{b: b, serviceID: int32(svc), frags: map[string]*feishuFrags{}}
	s.botOpenID = b.botOpenID(ctx)
	if b.PingInterval > 0 {
		ping = b.PingInterval
	}
	s.ping.Store(int64(orDur(ping, feishuDefaultPing)))
	ws, err := b.WS.DialWebSocket(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("连接飞书: %w", err)
	}
	s.ws = ws
	defer ws.Close()
	if onReady != nil {
		onReady()
	}
	g, gctx := run.WithContext(ctx)
	stop := context.AfterFunc(gctx, func() { _ = ws.Close() })
	defer stop()
	g.Go("feishu-read", func(context.Context) error { return s.readLoop(h) })
	g.Go("feishu-ping", s.pingLoop)
	err = g.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// endpoint 向 /callback/ws/endpoint 换取连接地址与心跳间隔。
func (b *Feishu) endpoint(ctx context.Context) (string, time.Duration, error) {
	body, _ := json.Marshal(map[string]string{"AppID": b.AppID, "AppSecret": b.AppSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base()+"/callback/ws/endpoint", bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("locale", "zh")
	resp, err := b.HTTP.Do(ctx, req)
	if err != nil {
		return "", 0, fmt.Errorf("获取飞书长连接地址: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, fmt.Errorf("获取飞书长连接地址: %w", err)
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			URL          string `json:"URL"`
			ClientConfig *struct {
				PingInterval int `json:"PingInterval"`
			} `json:"ClientConfig"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", 0, fmt.Errorf("获取飞书长连接地址：HTTP %d，响应无法解析", resp.StatusCode)
	}
	switch {
	case r.Code == feishuCodeBusy || r.Code == feishuCodeInternal || resp.StatusCode >= 500:
		return "", 0, fmt.Errorf("获取飞书长连接地址：对方繁忙（%d %s）", r.Code, r.Msg)
	case r.Code != 0 || resp.StatusCode != http.StatusOK:
		return "", 0, fmt.Errorf("%w：飞书拒绝建立长连接（%d %s）", ErrAuth, r.Code, r.Msg)
	case r.Data == nil || r.Data.URL == "":
		return "", 0, errors.New("获取飞书长连接地址：响应缺少地址")
	}
	var ping time.Duration
	if r.Data.ClientConfig != nil && r.Data.ClientConfig.PingInterval > 0 {
		ping = time.Duration(r.Data.ClientConfig.PingInterval) * time.Second
	}
	return r.Data.URL, ping, nil
}

// botOpenID 取机器人自己的 open_id（判断群里 @ 的是不是机器人）；失败返回空串。
func (b *Feishu) botOpenID(ctx context.Context) string {
	var r struct {
		Code int `json:"code"`
		Bot  struct {
			OpenID string `json:"open_id"`
		} `json:"bot"`
	}
	if err := b.api(ctx, http.MethodGet, "/open-apis/bot/v3/info", nil, &r); err != nil || r.Code != 0 {
		return ""
	}
	return r.Bot.OpenID
}

// api 以 tenant_access_token 调用开放接口，把响应解析到 out。
func (b *Feishu) api(ctx context.Context, method, path string, body any, out any) error {
	tok, err := b.Tokens.TenantToken(ctx, b.Domain, b.AppID, b.AppSecret)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return err
		}
		rd = &buf
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base()+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := b.HTTP.Do(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("HTTP %d，响应无法解析", resp.StatusCode)
	}
	return nil
}

func (s *feishuSession) write(f FeishuFrame) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.ws.WriteBinary(f.Marshal())
}

func (s *feishuSession) pingLoop(ctx context.Context) error {
	next := time.Now()
	check := time.NewTicker(feishuCheckEvery(time.Duration(s.ping.Load())))
	defer check.Stop()
	for {
		interval := time.Duration(s.ping.Load())
		if !time.Now().Before(next) {
			ping := FeishuFrame{Service: s.serviceID, Method: 0, Headers: []FeishuHeader{{Key: "type", Value: "ping"}}}
			if err := s.write(ping); err != nil {
				return fmt.Errorf("%w：发送心跳: %v", ErrClosed, err)
			}
			next = time.Now().Add(interval)
		}
		if time.Since(s.ws.LastActivity()) > staleAfter(interval, s.b.Grace) {
			return fmt.Errorf("%w：超过 %s 没有收到飞书的数据", ErrStale, staleAfter(interval, s.b.Grace))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-check.C:
		}
	}
}

// feishuCheckEvery 是检查心跳与存活的频率：心跳间隔的 1/4，最长 5 秒。
func feishuCheckEvery(interval time.Duration) time.Duration {
	d := interval / 4
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	if d < time.Millisecond {
		d = time.Millisecond
	}
	return d
}

func (s *feishuSession) readLoop(h Handler) error {
	for {
		raw, binary, err := s.ws.ReadMessage()
		if err != nil {
			return fmt.Errorf("%w：%v", ErrClosed, err)
		}
		if !binary {
			continue
		}
		var f FeishuFrame
		if err := f.Unmarshal(raw); err != nil {
			continue
		}
		switch f.Method {
		case 0: // 控制帧
			if f.Header("type") == "pong" && len(f.Payload) > 0 && s.b.PingInterval == 0 {
				var cc struct {
					PingInterval int `json:"PingInterval"`
				}
				if json.Unmarshal(f.Payload, &cc) == nil && cc.PingInterval > 0 {
					s.ping.Store(int64(time.Duration(cc.PingInterval) * time.Second))
				}
			}
		case 1: // 数据帧
			s.handleData(f, h)
		}
	}
}

func (s *feishuSession) handleData(f FeishuFrame, h Handler) {
	start := time.Now()
	payload := f.Payload
	if sum, _ := strconv.Atoi(f.Header("sum")); sum > 1 {
		seq, _ := strconv.Atoi(f.Header("seq"))
		if payload = s.combine(f.Header("message_id"), sum, seq, payload); payload == nil {
			return
		}
	}
	typ := f.Header("type")
	// 收到即应答（3 秒内不应答会重推），回答在后台进行。
	ack := f
	ack.Headers = append(append([]FeishuHeader(nil), f.Headers...), FeishuHeader{Key: "biz_rt", Value: strconv.FormatInt(time.Since(start).Milliseconds(), 10)})
	ack.Payload = []byte(`{"code":200,"headers":null,"data":null}`)
	_ = s.write(ack)
	if typ != "event" || h == nil {
		return
	}
	if m, ok := parseFeishuEvent(payload, s.botOpenID); ok {
		h(m, &feishuReplier{b: s.b, messageID: m.ID})
	}
}

// combine 拼接拆包的事件；未收齐时返回 nil。
func (s *feishuSession) combine(id string, sum, seq int, part []byte) []byte {
	if seq < 0 || seq >= sum || sum > 1024 {
		return nil
	}
	s.fmu.Lock()
	defer s.fmu.Unlock()
	now := time.Now()
	for k, v := range s.frags {
		if now.Sub(v.at) > feishuFragmentExpiry {
			delete(s.frags, k)
		}
	}
	fr := s.frags[id]
	if fr == nil || len(fr.parts) != sum {
		fr = &feishuFrags{parts: make([][]byte, sum)}
		s.frags[id] = fr
	}
	fr.at = now
	fr.parts[seq] = append([]byte{}, part...)
	var out []byte
	for _, p := range fr.parts {
		if p == nil {
			return nil
		}
		out = append(out, p...)
	}
	delete(s.frags, id)
	return out
}

// multiSpace 合并去掉 @ 后留下的连续空格。
var multiSpace = regexp.MustCompile(`[ \t]{2,}`)

func parseFeishuEvent(payload []byte, botOpenID string) (Message, bool) {
	var ev struct {
		Header struct {
			EventType string `json:"event_type"`
		} `json:"header"`
		Event struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
			} `json:"sender"`
			Message struct {
				MessageID   string `json:"message_id"`
				ChatID      string `json:"chat_id"`
				ChatType    string `json:"chat_type"`
				MessageType string `json:"message_type"`
				Content     string `json:"content"`
				Mentions    []struct {
					Key string `json:"key"`
					ID  struct {
						OpenID string `json:"open_id"`
					} `json:"id"`
					Name string `json:"name"`
				} `json:"mentions"`
			} `json:"message"`
		} `json:"event"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil || ev.Header.EventType != feishuEventMessage || ev.Event.Message.MessageID == "" {
		return Message{}, false
	}
	msg := ev.Event.Message
	m := Message{ID: msg.MessageID, SenderID: ev.Event.Sender.SenderID.OpenID, Kind: msg.MessageType, ChatID: ev.Event.Sender.SenderID.OpenID}
	if msg.ChatType != "p2p" {
		m.IsGroup, m.ChatID = true, msg.ChatID
	}
	repl := map[string]string{}
	for _, mt := range msg.Mentions {
		isBot := botOpenID != "" && mt.ID.OpenID == botOpenID
		if isBot || botOpenID == "" { // 取不到机器人 open_id 时，群里有 @ 就算 @ 了机器人
			m.Mentioned = true
		}
		if isBot {
			repl[mt.Key] = ""
		} else {
			repl[mt.Key] = "@" + mt.Name
		}
	}
	if !m.IsGroup {
		m.Mentioned = false
	}
	m.Text = strings.TrimSpace(multiSpace.ReplaceAllString(replaceMentions(feishuText(msg.MessageType, msg.Content), repl), " "))
	return m, true
}

// feishuText 取文本消息与富文本（post）消息中的文字。
func feishuText(typ, content string) string {
	switch typ {
	case "text":
		var c struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(content), &c)
		return c.Text
	case "post":
		var c struct {
			Title   string `json:"title"`
			Content [][]struct {
				Tag    string `json:"tag"`
				Text   string `json:"text"`
				UserID string `json:"user_id"`
			} `json:"content"`
		}
		_ = json.Unmarshal([]byte(content), &c)
		var lines []string
		if c.Title != "" {
			lines = append(lines, c.Title)
		}
		for _, para := range c.Content {
			var sb strings.Builder
			for _, el := range para {
				switch el.Tag {
				case "text", "a", "code_block":
					sb.WriteString(el.Text)
				case "at":
					sb.WriteString(el.UserID)
				}
			}
			lines = append(lines, sb.String())
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

// replaceMentions 把 @_user_N 占位符换成名字（机器人自己的去掉）；长的键先换，避免 @_user_1 误伤 @_user_10。
func replaceMentions(s string, repl map[string]string) string {
	keys := make([]string, 0, len(repl))
	for k := range repl {
		keys = append(keys, k)
	}
	for i := range keys {
		for j := i + 1; j < len(keys); j++ {
			if len(keys[j]) > len(keys[i]) {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	for _, k := range keys {
		s = strings.ReplaceAll(s, k, repl[k])
	}
	return s
}

type feishuReplier struct {
	b         *Feishu
	messageID string
}

func (r *feishuReplier) MaxBytes() int { return FeishuMaxBytes }

// Send 用卡片 JSON 2.0 的 markdown 组件回复原消息。
func (r *feishuReplier) Send(ctx context.Context, text string) error {
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"wide_screen_mode": true},
		"body":   map[string]any{"elements": []any{map[string]any{"tag": "markdown", "content": text}}},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(card); err != nil {
		return err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	body := map[string]string{"msg_type": "interactive", "content": strings.TrimSpace(buf.String())}
	if err := r.b.api(ctx, http.MethodPost, "/open-apis/im/v1/messages/"+url.PathEscape(r.messageID)+"/reply", body, &out); err != nil {
		return fmt.Errorf("回复飞书消息: %w", err)
	}
	if out.Code != 0 {
		return fmt.Errorf("飞书拒绝回复（%d %s）", out.Code, out.Msg)
	}
	return nil
}
