package ilink

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 官方地址与协议常量（规格第 21.12.5 节）。
const (
	DefaultBaseURL = "https://ilinkai.weixin.qq.com"
	CDNBaseURL     = "https://novac2c.cdn.weixin.qq.com/c2c"
	// PluginVersion 是本客户端兼容的官方插件 @tencent-weixin/openclaw-weixin 版本（channel_version 的前缀）。
	PluginVersion = "2.4.10"
	// BotType 是个人 ClawBot 的 bot_type。
	BotType = "3"

	// DefaultLongPollTimeout 是长轮询（扫码状态、收消息）的客户端等待时间，与官方实现一致。
	DefaultLongPollTimeout = 38 * time.Second
	apiTimeout             = 15 * time.Second
	maxResponseBytes       = 8 << 20
)

// 扫码状态。
const (
	QRWait             = "wait"
	QRScanned          = "scaned"
	QRConfirmed        = "confirmed"
	QRExpired          = "expired"
	QRScannedRedirect  = "scaned_but_redirect"
	QRNeedVerifyCode   = "need_verifycode"
	QRVerifyBlocked    = "verify_code_blocked"
	QRBoundElsewhere   = "binded_redirect"
	MessageTypeUser    = 1
	MessageTypeBot     = 2
	MessageStateFinish = 2

	ItemText  = 1
	ItemImage = 2
	ItemVoice = 3
	ItemFile  = 4
	ItemVideo = 5
)

// ErrSessionExpired 表示 bot 会话已过期（ret / errcode = -14）。
var ErrSessionExpired = errors.New("微信会话已过期")

// APIError 是 iLink 返回的错误（HTTP 非 2xx 或 ret / errcode 非 0）；消息不含令牌。
type APIError struct {
	API        string
	HTTPStatus int
	Ret        int
	ErrCode    int
	Msg        string
}

func (e *APIError) Error() string {
	if e.HTTPStatus != 0 {
		return fmt.Sprintf("微信接口 %s 返回 HTTP %d", e.API, e.HTTPStatus)
	}
	return fmt.Sprintf("微信接口 %s 返回错误 ret=%d errcode=%d：%s", e.API, e.Ret, e.ErrCode, e.Msg)
}

func (e *APIError) Is(target error) bool {
	return target == ErrSessionExpired && (e.Ret == -14 || e.ErrCode == -14)
}

// Doer 是出站 HTTP 客户端（*outbound.Client 满足）。
type Doer interface {
	DoWith(ctx context.Context, req *http.Request, ro outbound.RequestOptions) (*http.Response, error)
}

// Client 是 iLink Bot API 客户端；并发安全。
type Client struct {
	doer           Doer
	channelVersion string
	botAgent       string
	clientVersion  string
	longPoll       time.Duration
}

// New 创建客户端；platformVersion 是平台版本，用于 channel_version 后缀与 bot_agent。
func New(d Doer, platformVersion string) *Client {
	v := strings.TrimSpace(platformVersion)
	if v == "" {
		v = "dev"
	}
	return &Client{
		doer:           d,
		channelVersion: PluginVersion + "/" + brand.ID + "-" + v,
		botAgent:       brand.ILinkBotAgent + "/" + v,
		clientVersion:  encodeClientVersion(PluginVersion),
		longPoll:       DefaultLongPollTimeout,
	}
}

// SetLongPollTimeout 修改长轮询等待时间（测试用）。
func (c *Client) SetLongPollTimeout(d time.Duration) {
	if d > 0 {
		c.longPoll = d
	}
}

// encodeClientVersion 把 major.minor.patch 编码为 0x00MMNNPP 的十进制串。
func encodeClientVersion(v string) string {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"), ".", 4)
	n := [3]uint64{}
	for i := 0; i < 3 && i < len(parts); i++ {
		x, err := strconv.ParseUint(parts[i], 10, 8)
		if err != nil {
			return "0"
		}
		n[i] = x
	}
	return strconv.FormatUint(n[0]<<16|n[1]<<8|n[2], 10)
}

func randomUIN() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(binary.BigEndian.Uint32(b[:])), 10)))
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "zeokeel-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "-" + hex.EncodeToString(b[:])
}

func endpoint(baseURL, path string, q url.Values) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base + "/" + path)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("微信接口地址无效")
	}
	if q != nil {
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

func (c *Client) setAppHeaders(req *http.Request) {
	req.Header.Set("iLink-App-Id", "bot")
	req.Header.Set("iLink-App-ClientVersion", c.clientVersion)
}

// post 发送一次已登录（或取二维码）的 POST；token 为空时不带 Authorization。
func (c *Client) post(ctx context.Context, api, baseURL, path string, q url.Values, token string, body map[string]any, ro outbound.RequestOptions, out any) error {
	u, err := endpoint(baseURL, path, q)
	if err != nil {
		return err
	}
	if body == nil {
		body = map[string]any{}
	}
	if token != "" {
		body["base_info"] = map[string]any{"channel_version": c.channelVersion, "bot_agent": c.botAgent}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("编码微信接口 %s 请求: %w", api, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("构造微信接口 %s 请求: %w", api, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("X-WECHAT-UIN", randomUIN())
	c.setAppHeaders(req)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.do(api, req, ro, out)
}

func (c *Client) do(api string, req *http.Request, ro outbound.RequestOptions, out any) error {
	if ro.MaxResponseBytes == 0 {
		ro.MaxResponseBytes = maxResponseBytes
	}
	resp, err := c.doer.DoWith(req.Context(), req, ro)
	if err != nil {
		return fmt.Errorf("调用微信接口 %s: %w", api, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("读取微信接口 %s 响应: %w", api, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{API: api, HTTPStatus: resp.StatusCode}
	}
	var head struct {
		Ret     int    `json:"ret"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &head); err != nil {
			return fmt.Errorf("解析微信接口 %s 响应: %w", api, err)
		}
	}
	if head.Ret != 0 || head.ErrCode != 0 {
		return &APIError{API: api, Ret: head.Ret, ErrCode: head.ErrCode, Msg: head.ErrMsg}
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析微信接口 %s 响应: %w", api, err)
		}
	}
	return nil
}

// isPollTimeout 报告长轮询是否只是到点（客户端等待时间到、而调用方没有取消）。
func isPollTimeout(parent context.Context, err error) bool {
	if err == nil || parent.Err() != nil {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, outbound.ErrTimeout) || errors.Is(err, outbound.ErrIdleTimeout)
}

// QRCode 是绑定二维码：Code 用于轮询状态，ImageContent 渲染为二维码给员工扫。
type QRCode struct {
	Code         string
	ImageContent string
}

// GetBotQRCode 申请绑定二维码（POST get_bot_qrcode?bot_type=3）。
func (c *Client) GetBotQRCode(ctx context.Context, baseURL string) (QRCode, error) {
	var out struct {
		QRCode  string `json:"qrcode"`
		Content string `json:"qrcode_img_content"`
	}
	err := c.post(ctx, "get_bot_qrcode", baseURL, "ilink/bot/get_bot_qrcode", url.Values{"bot_type": {BotType}}, "",
		map[string]any{"local_token_list": []string{}}, outbound.RequestOptions{Timeout: apiTimeout}, &out)
	if err != nil {
		return QRCode{}, err
	}
	if out.QRCode == "" || out.Content == "" {
		return QRCode{}, fmt.Errorf("微信接口 get_bot_qrcode 未返回二维码")
	}
	return QRCode{Code: out.QRCode, ImageContent: out.Content}, nil
}

// QRStatus 是扫码状态；Confirmed 时带凭据。
type QRStatus struct {
	Status       string
	BotToken     string
	BotID        string
	BaseURL      string
	UserID       string
	RedirectHost string
}

// GetQRCodeStatus 长轮询扫码状态（GET get_qrcode_status，只带 App 头）；长轮询超时按 wait 返回，其他网络错误返回错误。
func (c *Client) GetQRCodeStatus(ctx context.Context, baseURL, qrcode string) (QRStatus, error) {
	u, err := endpoint(baseURL, "ilink/bot/get_qrcode_status", url.Values{"qrcode": {qrcode}})
	if err != nil {
		return QRStatus{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, c.longPoll)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, u, nil)
	if err != nil {
		return QRStatus{}, fmt.Errorf("构造微信扫码状态请求: %w", err)
	}
	c.setAppHeaders(req)
	var out struct {
		Status       string `json:"status"`
		BotToken     string `json:"bot_token"`
		BotID        string `json:"ilink_bot_id"`
		BaseURL      string `json:"baseurl"`
		UserID       string `json:"ilink_user_id"`
		RedirectHost string `json:"redirect_host"`
	}
	if err := c.do("get_qrcode_status", req, outbound.RequestOptions{Stream: true}, &out); err != nil {
		if ctx.Err() != nil {
			return QRStatus{}, ctx.Err()
		}
		var ae *APIError
		if errors.As(err, &ae) {
			return QRStatus{}, err
		}
		var ne net.Error
		if pctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return QRStatus{Status: QRWait}, nil // 长轮询超时：继续等（官方实现）
		}
		return QRStatus{}, err // 连接被拒绝等网络错误：返回给调用方退避（审计 6.3-5）
	}
	if out.Status == "" {
		out.Status = QRWait
	}
	return QRStatus{Status: out.Status, BotToken: out.BotToken, BotID: out.BotID, BaseURL: out.BaseURL,
		UserID: out.UserID, RedirectHost: out.RedirectHost}, nil
}

// Item 是消息中的一项。
type Item struct {
	Type     int `json:"type"`
	TextItem *struct {
		Text string `json:"text"`
	} `json:"text_item,omitempty"`
	VoiceItem *struct {
		Text string `json:"text"`
	} `json:"voice_item,omitempty"`
	ImageItem json.RawMessage `json:"image_item,omitempty"`
	FileItem  json.RawMessage `json:"file_item,omitempty"`
	VideoItem json.RawMessage `json:"video_item,omitempty"`
}

// Message 是 getupdates 返回的一条消息。
type Message struct {
	Seq          json.RawMessage `json:"seq,omitempty"`
	MessageID    json.RawMessage `json:"message_id,omitempty"`
	FromUserID   string          `json:"from_user_id"`
	ToUserID     string          `json:"to_user_id"`
	ClientID     string          `json:"client_id"`
	CreateTimeMs int64           `json:"create_time_ms"`
	MessageType  int             `json:"message_type"`
	MessageState int             `json:"message_state"`
	ItemList     []Item          `json:"item_list"`
	ContextToken string          `json:"context_token"`
}

func rawString(r json.RawMessage) string {
	s := strings.TrimSpace(string(r))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(r, &str) == nil {
		return str
	}
	return s
}

// Key 是去重键：message_id，缺省时依次用 client_id、seq。
func (m Message) Key() string {
	if k := rawString(m.MessageID); k != "" && k != "0" {
		return k
	}
	if m.ClientID != "" {
		return "c:" + m.ClientID
	}
	if k := rawString(m.Seq); k != "" {
		return "s:" + k
	}
	return ""
}

// Text 返回文本项与语音转写，按行拼接。
func (m Message) Text() string {
	var parts []string
	for _, it := range m.ItemList {
		switch {
		case it.Type == ItemText && it.TextItem != nil:
			if t := strings.TrimSpace(it.TextItem.Text); t != "" {
				parts = append(parts, t)
			}
		case it.Type == ItemVoice && it.VoiceItem != nil:
			if t := strings.TrimSpace(it.VoiceItem.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// HasMedia 报告是否含图片、文件、视频或没有转写的语音。
func (m Message) HasMedia() bool {
	for _, it := range m.ItemList {
		switch it.Type {
		case ItemImage, ItemFile, ItemVideo:
			return true
		case ItemVoice:
			if it.VoiceItem == nil || strings.TrimSpace(it.VoiceItem.Text) == "" {
				return true
			}
		}
	}
	return false
}

// Updates 是一次 getupdates 的结果；Buf 是下次请求要带的游标。
type Updates struct {
	Msgs []Message
	Buf  string
}

// GetUpdates 长轮询收消息；客户端等待到点返回空结果与原游标；会话过期返回 ErrSessionExpired。
func (c *Client) GetUpdates(ctx context.Context, baseURL, token, buf string) (Updates, error) {
	pctx, cancel := context.WithTimeout(ctx, c.longPoll)
	defer cancel()
	var out struct {
		Msgs []Message `json:"msgs"`
		Buf  string    `json:"get_updates_buf"`
	}
	err := c.post(pctx, "getupdates", baseURL, "ilink/bot/getupdates", nil, token,
		map[string]any{"get_updates_buf": buf}, outbound.RequestOptions{Stream: true}, &out)
	if err != nil {
		if isPollTimeout(ctx, err) {
			return Updates{Buf: buf}, nil
		}
		return Updates{}, err
	}
	if out.Buf == "" {
		out.Buf = buf
	}
	return Updates{Msgs: out.Msgs, Buf: out.Buf}, nil
}

// SendText 发送一条文本（必须带对方最近消息的 context_token）。
func (c *Client) SendText(ctx context.Context, baseURL, token, toUserID, contextToken, text string) error {
	clientID := ClientIDFrom(ctx)
	if clientID == "" {
		clientID = randomID()
	}
	msg := map[string]any{
		"from_user_id": "", "to_user_id": toUserID, "client_id": clientID,
		"message_type": MessageTypeBot, "message_state": MessageStateFinish,
		"item_list": []any{map[string]any{"type": ItemText, "text_item": map[string]any{"text": text}}},
	}
	if contextToken != "" {
		msg["context_token"] = contextToken
	}
	return c.post(ctx, "sendmessage", baseURL, "ilink/bot/sendmessage", nil, token,
		map[string]any{"msg": msg}, outbound.RequestOptions{Timeout: apiTimeout}, nil)
}

// DecryptMedia 解密 CDN 媒体（AES-128-ECB + PKCS#7）。keyB64 是 16 字节原文的 base64，或 32 位十六进制串的 base64。
func DecryptMedia(keyB64 string, data []byte) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(keyB64))
	if err != nil {
		return nil, fmt.Errorf("媒体密钥不是 base64")
	}
	key := raw
	if len(raw) == 32 {
		if key, err = hex.DecodeString(string(raw)); err != nil {
			return nil, fmt.Errorf("媒体密钥不是十六进制")
		}
	}
	if len(key) != 16 {
		return nil, fmt.Errorf("媒体密钥长度无效")
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("媒体密文长度无效")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("媒体密钥无效: %w", err)
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		b.Decrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, fmt.Errorf("媒体解密失败：填充无效")
	}
	return out[:len(out)-pad], nil
}

type clientIDKey struct{}

// WithClientID 指定下一次 SendText 使用的 client_id（出站记录 ID）：同一条消息重发时 client_id 不变，便于服务端去重。
func WithClientID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, clientIDKey{}, id)
}

// ClientIDFrom 返回 WithClientID 指定的 client_id（没有时为空）。
func ClientIDFrom(ctx context.Context) string {
	v, _ := ctx.Value(clientIDKey{}).(string)
	return v
}

// "对方正在输入"状态（sendtyping 的 status）。
const (
	TypingStart  = 1
	TypingCancel = 2

	configTimeout = 10 * time.Second
)

// GetConfig 读取该微信用户的配置，返回 typing_ticket（POST getconfig；官方插件 2.4.10，超时 10 秒）。
func (c *Client) GetConfig(ctx context.Context, baseURL, token, ilinkUserID, contextToken string) (string, error) {
	body := map[string]any{"ilink_user_id": ilinkUserID}
	if contextToken != "" {
		body["context_token"] = contextToken
	}
	var out struct {
		TypingTicket string `json:"typing_ticket"`
	}
	if err := c.post(ctx, "getconfig", baseURL, "ilink/bot/getconfig", nil, token, body, outbound.RequestOptions{Timeout: configTimeout}, &out); err != nil {
		return "", err
	}
	return out.TypingTicket, nil
}

// SendTyping 发送"正在输入"（TypingStart）或取消（TypingCancel）。只看 HTTP 状态码（与官方插件一致，忽略 ret）。
func (c *Client) SendTyping(ctx context.Context, baseURL, token, ilinkUserID, ticket string, status int) error {
	u, err := endpoint(baseURL, "ilink/bot/sendtyping", nil)
	if err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{"ilink_user_id": ilinkUserID, "typing_ticket": ticket, "status": status,
		"base_info": map[string]any{"channel_version": c.channelVersion, "bot_agent": c.botAgent}})
	if err != nil {
		return fmt.Errorf("编码微信接口 sendtyping 请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("构造微信接口 sendtyping 请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("X-WECHAT-UIN", randomUIN())
	req.Header.Set("Authorization", "Bearer "+token)
	c.setAppHeaders(req)
	resp, err := c.doer.DoWith(ctx, req, outbound.RequestOptions{Timeout: configTimeout, MaxResponseBytes: 64 << 10})
	if err != nil {
		return fmt.Errorf("调用微信接口 sendtyping: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{API: "sendtyping", HTTPStatus: resp.StatusCode}
	}
	return nil
}
