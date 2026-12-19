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
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 钉钉 Stream（规格第 23.6.3.1 节；协议对照 open-dingtalk/dingtalk-stream-sdk-go client/、payload/、chatbot/）。
const (
	DingTalkAPIBaseURL = "https://api.dingtalk.com"
	// DingTalkMaxBytes 是单条回复的分条上限：官方上限未核实，保守取 6000 字节（ADR-400）。
	DingTalkMaxBytes = 6000

	dingTopicBot        = "/v1.0/im/bot/messages/get"
	dingTypeSystem      = "SYSTEM"
	dingTypeCallback    = "CALLBACK"
	dingContentTypeJSON = "application/json"
	dingTitleRunes      = 20
)

// DingTalk 是钉钉企业内部应用机器人的 Stream 客户端（Client ID / Client Secret），用 sessionWebhook 回复 Markdown。
type DingTalk struct {
	WS   Dialer
	HTTP HTTPDoer
	// APIBaseURL 为空时为 DingTalkAPIBaseURL。
	APIBaseURL             string
	ClientID, ClientSecret string
	// KeepAlive 是发送 WebSocket ping 的间隔，默认 60 秒；超过 2 倍间隔 + Grace 没收到任何数据即断开重连。
	KeepAlive time.Duration
	Grace     time.Duration
	// Version 写入 ua（zeokeel-botchannel/<版本>）。
	Version string
	Now     func() time.Time

	// CardTemplateID 非空时用 AI 卡片流式回复（dingtalk_card.go）；Tokens 取调用卡片接口的 accessToken。
	CardTemplateID string
	// RobotCode 是投放卡片用的机器人编码；为空时取消息里的 robotCode，再没有时用 ClientID。
	RobotCode string
	Tokens    DingTokener
}

type dingFrame struct {
	SpecVersion string            `json:"specVersion"`
	Type        string            `json:"type"`
	Headers     map[string]string `json:"headers"`
	Data        string            `json:"data"`
}

type dingAck struct {
	Code    int               `json:"code"`
	Headers map[string]string `json:"headers"`
	Message string            `json:"message"`
	Data    string            `json:"data"`
}

type dingSession struct {
	b   *DingTalk
	ws  *outbound.WebSocket
	wmu sync.Mutex
}

func (b *DingTalk) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Run 实现 Bot。
func (b *DingTalk) Run(ctx context.Context, onReady func(), h Handler) error {
	endpoint, err := b.open(ctx)
	if err != nil {
		return err
	}
	ws, err := b.WS.DialWebSocket(ctx, endpoint, nil)
	if err != nil {
		return fmt.Errorf("连接钉钉: %w", err)
	}
	defer ws.Close()
	s := &dingSession{b: b, ws: ws}
	if onReady != nil {
		onReady()
	}
	g, gctx := run.WithContext(ctx)
	stop := context.AfterFunc(gctx, func() { _ = ws.Close() })
	defer stop()
	g.Go("dingtalk-read", func(context.Context) error { return s.readLoop(h) })
	g.Go("dingtalk-keepalive", s.keepAlive)
	err = g.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// open 调用 connections/open 换取 endpoint 与 ticket，返回带 ticket 的连接地址。
func (b *DingTalk) open(ctx context.Context) (string, error) {
	base := strings.TrimRight(b.APIBaseURL, "/")
	if base == "" {
		base = DingTalkAPIBaseURL
	}
	ver := b.Version
	if ver == "" {
		ver = "dev"
	}
	body, _ := json.Marshal(map[string]any{
		"clientId": b.ClientID, "clientSecret": b.ClientSecret,
		"subscriptions": []map[string]string{
			{"type": dingTypeSystem, "topic": "ping"},
			{"type": dingTypeSystem, "topic": "disconnect"},
			{"type": dingTypeCallback, "topic": dingTopicBot},
		},
		"ua": "zeokeel-botchannel/" + ver, "localIp": "",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1.0/gateway/connections/open", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := b.HTTP.Do(ctx, req)
	if err != nil {
		return "", fmt.Errorf("获取钉钉 Stream 接入点: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("获取钉钉 Stream 接入点: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return "", fmt.Errorf("%w：钉钉拒绝建立 Stream 连接（HTTP %d %s %s）", ErrAuth, resp.StatusCode, e.Code, e.Message)
		}
		return "", fmt.Errorf("获取钉钉 Stream 接入点：HTTP %d %s", resp.StatusCode, e.Message)
	}
	var ep struct {
		Endpoint string `json:"endpoint"`
		Ticket   string `json:"ticket"`
	}
	if err := json.Unmarshal(raw, &ep); err != nil || ep.Endpoint == "" || ep.Ticket == "" {
		return "", errors.New("获取钉钉 Stream 接入点：响应缺少 endpoint 或 ticket")
	}
	u, err := url.Parse(ep.Endpoint)
	if err != nil {
		return "", fmt.Errorf("钉钉下发的接入点无效: %w", err)
	}
	q := u.Query()
	q.Set("ticket", ep.Ticket)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *dingSession) keepAlive(ctx context.Context) error {
	interval := orDur(s.b.KeepAlive, 60*time.Second)
	t := time.NewTicker(feishuCheckEvery(interval))
	defer t.Stop()
	next := time.Now().Add(interval)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if !time.Now().Before(next) {
			if err := s.ws.Ping(); err != nil {
				return fmt.Errorf("%w：发送心跳: %v", ErrClosed, err)
			}
			next = time.Now().Add(interval)
		}
		if time.Since(s.ws.LastActivity()) > staleAfter(interval, s.b.Grace) {
			return fmt.Errorf("%w：超过 %s 没有收到钉钉的数据", ErrStale, staleAfter(interval, s.b.Grace))
		}
	}
}

func (s *dingSession) ack(f dingFrame, data string) error {
	b, _ := json.Marshal(dingAck{Code: 200, Headers: map[string]string{"contentType": dingContentTypeJSON, "messageId": f.Headers["messageId"]},
		Message: "ok", Data: data})
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.ws.WriteText(b)
}

func (s *dingSession) readLoop(h Handler) error {
	for {
		raw, _, err := s.ws.ReadMessage()
		if err != nil {
			return fmt.Errorf("%w：%v", ErrClosed, err)
		}
		var f dingFrame
		if json.Unmarshal(raw, &f) != nil || f.Headers == nil {
			continue
		}
		topic := f.Headers["topic"]
		switch {
		case f.Type == dingTypeSystem && topic == "ping":
			_ = s.ack(f, f.Data) // 原样带回 data（SDK OnPing）
		case f.Type == dingTypeSystem && topic == "disconnect":
			_ = s.ack(f, "")
			return fmt.Errorf("%w：钉钉要求重新连接", ErrClosed)
		case f.Type == dingTypeCallback && topic == dingTopicBot:
			_ = s.ack(f, "") // 收到即应答，回答在后台进行
			if m, webhook, exp, ok := parseDingMessage(f.Data); ok && h != nil {
				rep := &dingReplier{b: s.b, webhook: webhook, expires: exp}
				if s.b.CardTemplateID != "" {
					h(m, &dingCardReplier{dingReplier: rep, to: parseDingCardTarget(f.Data)})
				} else {
					h(m, rep)
				}
			}
		default:
			_ = s.ack(f, "")
		}
	}
}

func parseDingMessage(data string) (Message, string, time.Time, bool) {
	var d struct {
		MsgID            string `json:"msgId"`
		ConversationID   string `json:"conversationId"`
		ConversationType string `json:"conversationType"`
		IsInAtList       bool   `json:"isInAtList"`
		SenderID         string `json:"senderId"`
		SenderStaffID    string `json:"senderStaffId"`
		SessionWebhook   string `json:"sessionWebhook"`
		WebhookExpired   int64  `json:"sessionWebhookExpiredTime"`
		MsgType          string `json:"msgtype"`
		Text             struct {
			Content string `json:"content"`
		} `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal([]byte(data), &d); err != nil || d.MsgID == "" {
		return Message{}, "", time.Time{}, false
	}
	sender := d.SenderStaffID
	if sender == "" {
		sender = d.SenderID
	}
	m := Message{ID: d.MsgID, SenderID: sender, ChatID: sender, Kind: d.MsgType}
	if d.ConversationType == "2" {
		m.IsGroup, m.Mentioned, m.ChatID = true, d.IsInAtList, d.ConversationID
	}
	switch d.MsgType {
	case "text":
		m.Text = d.Text.Content
	case "richText":
		var c struct {
			RichText []struct {
				Text string `json:"text"`
			} `json:"richText"`
		}
		_ = json.Unmarshal(d.Content, &c)
		var parts []string
		for _, p := range c.RichText {
			if strings.TrimSpace(p.Text) != "" {
				parts = append(parts, strings.TrimSpace(p.Text))
			}
		}
		m.Text = strings.Join(parts, "\n")
	case "audio":
		var c struct {
			Recognition string `json:"recognition"`
		}
		_ = json.Unmarshal(d.Content, &c)
		m.Text = c.Recognition
	}
	m.Text = strings.TrimSpace(m.Text)
	var exp time.Time
	if d.WebhookExpired > 0 {
		exp = time.UnixMilli(d.WebhookExpired)
	}
	return m, d.SessionWebhook, exp, true
}

// parseDingCardTarget 取投放 AI 卡片需要的字段（单聊只认 senderStaffId）。
func parseDingCardTarget(data string) dingCardTarget {
	var d struct {
		ConversationID   string `json:"conversationId"`
		ConversationType string `json:"conversationType"`
		SenderStaffID    string `json:"senderStaffId"`
		RobotCode        string `json:"robotCode"`
	}
	_ = json.Unmarshal([]byte(data), &d)
	return dingCardTarget{group: d.ConversationType == "2", conversationID: d.ConversationID, staffID: d.SenderStaffID, robotCode: d.RobotCode}
}

type dingReplier struct {
	b       *DingTalk
	webhook string
	expires time.Time
}

func (r *dingReplier) MaxBytes() int { return DingTalkMaxBytes }

// Send 用 sessionWebhook 发一条 Markdown。
func (r *dingReplier) Send(ctx context.Context, text string) error {
	if r.webhook == "" {
		return errors.New("钉钉消息没有可用的回复地址")
	}
	if !r.expires.IsZero() && r.b.now().After(r.expires) {
		return errors.New("钉钉会话的回复地址已过期")
	}
	body, _ := json.Marshal(map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": DingTalkTitle(text), "text": text}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.webhook, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("回复钉钉消息: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.b.HTTP.Do(ctx, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // 回复地址里带会话凭据，不写进错误
			err = ue.Err
		}
		return fmt.Errorf("回复钉钉消息: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("回复钉钉消息：HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if json.Unmarshal(raw, &out) == nil && out.ErrCode != 0 {
		return fmt.Errorf("钉钉拒绝回复（%d %s）", out.ErrCode, out.ErrMsg)
	}
	return nil
}

var (
	mdLink   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdSymbol = regexp.MustCompile("[#*_`>~|]")
)

// DingTalkTitle 取 Markdown 的首个非空行作为消息标题（会话列表里显示），去掉 Markdown 记号，最多 20 字。
func DingTalkTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = mdLink.ReplaceAllString(line, "$1")
		line = strings.TrimLeft(strings.TrimSpace(mdSymbol.ReplaceAllString(line, "")), "-+ ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > dingTitleRunes {
			line = string([]rune(line)[:dingTitleRunes])
		}
		return line
	}
	return "回复"
}
