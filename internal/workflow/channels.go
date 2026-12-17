package workflow

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// KindNotifyChannel 向一个通知渠道推送一条通知。
const KindNotifyChannel = "notify.channel"

// NotifyChannel 是一个通知渠道（企业微信、钉钉、飞书机器人 Webhook，第 1 章 "通知渠道"，配置在 platform.setting）。
type NotifyChannel struct {
	Name   string   // 渠道名，平台内唯一
	Type   string   // wecom | dingtalk | feishu
	URL    string   // 机器人 Webhook 地址
	Secret string   // 加签密钥（钉钉、飞书可选；企业微信不使用）；已解密
	Kinds  []string // 推送的通知类别（approval、mention、automation、system）；为空表示全部
}

// ChannelSource 提供当前启用的通知渠道（platform 实现、cmd/zeokeel 注入）。
type ChannelSource interface {
	NotifyChannels(ctx context.Context) ([]NotifyChannel, error)
}

type channelPayload struct {
	Channel string `json:"channel"`
	Title   string `json:"title"`
	Body    string `json:"body,omitempty"`
}

// keyPrefix 加渠道名为任务的 unique_key（同一通知重放不重复推送）。
func enqueueChannelPushes(ctx context.Context, tx pgx.Tx, keyPrefix string, n Notification, channels []NotifyChannel) error {
	for _, c := range channels {
		if len(c.Kinds) > 0 && !slices.Contains(c.Kinds, n.Kind) {
			continue
		}
		b, _ := json.Marshal(channelPayload{Channel: c.Name, Title: n.Title, Body: n.Body})
		if _, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindNotifyChannel, AppKey: n.App, Payload: b,
			UniqueKey: keyPrefix + ":channel:" + c.Name}); err != nil {
			return fmt.Errorf("入队渠道推送: %w", err)
		}
	}
	return nil
}

// channelRequest 按渠道类型构造机器人消息（文本消息；钉钉、飞书配置了密钥时加签）。
func channelRequest(ctx context.Context, c NotifyChannel, text string, now int64) (*http.Request, error) {
	u, err := url.Parse(c.URL)
	if err != nil {
		return nil, fmt.Errorf("渠道 %s 的地址无效: %w", c.Name, err)
	}
	var body any
	switch c.Type {
	case "wecom":
		body = map[string]any{"msgtype": "text", "text": map[string]any{"content": text}}
	case "dingtalk":
		body = map[string]any{"msgtype": "text", "text": map[string]any{"content": text}}
		if c.Secret != "" {
			ts := strconv.FormatInt(now*1000, 10)
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", hmacB64([]byte(c.Secret), ts+"\n"+c.Secret))
			u.RawQuery = q.Encode()
		}
	case "feishu":
		m := map[string]any{"msg_type": "text", "content": map[string]any{"text": text}}
		if c.Secret != "" {
			ts := strconv.FormatInt(now, 10)
			m["timestamp"], m["sign"] = ts, hmacB64([]byte(ts+"\n"+c.Secret), "")
		}
		body = m
	default:
		return nil, queue.Permanent(fmt.Errorf("不支持的通知渠道类型 %s", c.Type))
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func hmacB64(key []byte, msg string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// handleChannelPush 推送到一个渠道；HTTP 非 2xx 或机器人返回非 0 错误码时按任务重试。
func (e *Engine) handleChannelPush(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p channelPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	if e.d.Channels == nil || e.d.HTTP == nil {
		return queue.Outcome{}, nil
	}
	chs, err := e.d.Channels.NotifyChannels(ctx)
	if err != nil {
		return queue.Outcome{}, err
	}
	i := slices.IndexFunc(chs, func(c NotifyChannel) bool { return c.Name == p.Channel })
	if i < 0 {
		return queue.Outcome{}, nil // 渠道已删除或停用
	}
	text := p.Title
	if p.Body != "" {
		text += "\n" + p.Body
	}
	req, err := channelRequest(ctx, chs[i], text, e.d.Now().Unix())
	if err != nil {
		return queue.Outcome{}, err
	}
	resp, err := e.d.HTTP.DoWith(ctx, req, outboundDefaults)
	if err != nil {
		return queue.Outcome{}, fmt.Errorf("推送渠道 %s: %w", p.Channel, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return queue.Outcome{}, fmt.Errorf("渠道 %s 返回 HTTP %d: %s", p.Channel, resp.StatusCode, truncateRunes(string(raw), 500))
	}
	var r struct {
		ErrCode *int `json:"errcode"` // 企业微信、钉钉
		Code    *int `json:"code"`    // 飞书
	}
	_ = json.Unmarshal(raw, &r)
	if (r.ErrCode != nil && *r.ErrCode != 0) || (r.Code != nil && *r.Code != 0) {
		return queue.Outcome{}, fmt.Errorf("渠道 %s 返回错误: %s", p.Channel, truncateRunes(string(raw), 500))
	}
	return queue.Outcome{}, nil
}
