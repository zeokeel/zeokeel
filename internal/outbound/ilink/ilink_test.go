package ilink_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// 以下令牌均为测试假值；服务端用 httptest 模拟 iLink Bot API（协议见规格第 21.12.5 节）。

func newClient(t *testing.T, h http.Handler) (*ilink.Client, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ob, err := outbound.New(outbound.Options{MaxStreamTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return ilink.New(ob, "1.2.3"), srv.URL
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func readBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	b, _ := io.ReadAll(r.Body)
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Errorf("请求体不是 JSON: %s", b)
	}
	return m
}

func checkAppHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("iLink-App-Id"); got != "bot" {
		t.Errorf("iLink-App-Id = %q", got)
	}
	// 兼容插件版本 2.4.10 → 0x0002040A
	if got := r.Header.Get("iLink-App-ClientVersion"); got != strconv.Itoa(0x0002040A) {
		t.Errorf("iLink-App-ClientVersion = %q", got)
	}
}

func checkBotHeaders(t *testing.T, r *http.Request, token string) {
	t.Helper()
	checkAppHeaders(t, r)
	if r.Method != http.MethodPost {
		t.Errorf("方法 = %s", r.Method)
	}
	if got := r.Header.Get("AuthorizationType"); got != "ilink_bot_token" {
		t.Errorf("AuthorizationType = %q", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	uin, err := base64.StdEncoding.DecodeString(r.Header.Get("X-WECHAT-UIN"))
	if err != nil {
		t.Errorf("X-WECHAT-UIN 不是 base64: %v", err)
	} else if _, err := strconv.ParseUint(string(uin), 10, 32); err != nil {
		t.Errorf("X-WECHAT-UIN 解码后不是 uint32 十进制: %q", uin)
	}
	want := ""
	if token != "" {
		want = "Bearer " + token
	}
	if got := r.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization = %q，期望 %q", got, want)
	}
}

func TestQRCodeLogin(t *testing.T) {
	var polls atomic.Int32
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			checkBotHeaders(t, r, "")
			if r.URL.Query().Get("bot_type") != "3" {
				t.Errorf("bot_type = %q", r.URL.Query().Get("bot_type"))
			}
			body := readBody(t, r)
			if l, ok := body["local_token_list"].([]any); !ok || len(l) != 0 {
				t.Errorf("local_token_list = %v", body["local_token_list"])
			}
			writeJSON(w, map[string]any{"qrcode": "qr-1", "qrcode_img_content": "https://liteapp.weixin.qq.com/q/abc"})
		case "/ilink/bot/get_qrcode_status":
			checkAppHeaders(t, r)
			if r.Method != http.MethodGet {
				t.Errorf("扫码状态应为 GET，实际 %s", r.Method)
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("扫码状态不应带 Authorization")
			}
			if r.URL.Query().Get("qrcode") != "qr-1" {
				t.Errorf("qrcode = %q", r.URL.Query().Get("qrcode"))
			}
			if polls.Add(1) == 1 {
				writeJSON(w, map[string]any{"status": "scaned"})
				return
			}
			writeJSON(w, map[string]any{"status": "confirmed", "bot_token": "tok-1", "ilink_bot_id": "bot@im.bot",
				"baseurl": "https://ilinkai.weixin.qq.com", "ilink_user_id": "owner@im.wechat"})
		default:
			http.NotFound(w, r)
		}
	}))
	ctx := context.Background()
	qr, err := c.GetBotQRCode(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if qr.Code != "qr-1" || qr.ImageContent != "https://liteapp.weixin.qq.com/q/abc" {
		t.Fatalf("二维码 = %+v", qr)
	}
	st, err := c.GetQRCodeStatus(ctx, base, "qr-1")
	if err != nil || st.Status != ilink.QRScanned {
		t.Fatalf("第一次状态 = %+v, %v", st, err)
	}
	st, err = c.GetQRCodeStatus(ctx, base, "qr-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != ilink.QRConfirmed || st.BotToken != "tok-1" || st.BotID != "bot@im.bot" ||
		st.BaseURL != "https://ilinkai.weixin.qq.com" || st.UserID != "owner@im.wechat" {
		t.Fatalf("确认状态 = %+v", st)
	}
}

// 扫码状态长轮询超时或网络错误按 wait 处理（与官方实现一致），由调用方继续轮询。
func TestQRCodeStatusTimeoutIsWait(t *testing.T) {
	release := make(chan struct{})
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer close(release)
	c.SetLongPollTimeout(200 * time.Millisecond)
	st, err := c.GetQRCodeStatus(context.Background(), base, "qr-1")
	if err != nil || st.Status != ilink.QRWait {
		t.Fatalf("超时应返回 wait: %+v, %v", st, err)
	}
}

func TestGetUpdates(t *testing.T) {
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/getupdates" {
			http.NotFound(w, r)
			return
		}
		checkBotHeaders(t, r, "tok-1")
		body := readBody(t, r)
		if body["get_updates_buf"] != "cursor-0" {
			t.Errorf("get_updates_buf = %v", body["get_updates_buf"])
		}
		bi, _ := body["base_info"].(map[string]any)
		if bi["channel_version"] != "2.4.10/zeokeel-1.2.3" || bi["bot_agent"] != "ZeoKeel/1.2.3" {
			t.Errorf("base_info = %v", bi)
		}
		writeJSON(w, map[string]any{"ret": 0, "get_updates_buf": "cursor-1", "longpolling_timeout_ms": 35000,
			"msgs": []any{
				map[string]any{"message_id": 101, "from_user_id": "owner@im.wechat", "to_user_id": "bot@im.bot",
					"message_type": 1, "message_state": 2, "context_token": "ctx-1", "create_time_ms": 1765000000000,
					"item_list": []any{
						map[string]any{"type": 1, "text_item": map[string]any{"text": "帮我查一下"}},
						map[string]any{"type": 3, "voice_item": map[string]any{"text": "本周的订单"}},
					}},
				map[string]any{"message_id": 102, "from_user_id": "owner@im.wechat", "message_type": 1,
					"item_list": []any{map[string]any{"type": 2, "image_item": map[string]any{"aeskey": "00"}}}},
			}})
	}))
	up, err := c.GetUpdates(context.Background(), base, "tok-1", "cursor-0")
	if err != nil {
		t.Fatal(err)
	}
	if up.Buf != "cursor-1" || len(up.Msgs) != 2 {
		t.Fatalf("更新 = %+v", up)
	}
	m := up.Msgs[0]
	if m.Key() != "101" || m.FromUserID != "owner@im.wechat" || m.ContextToken != "ctx-1" || m.MessageType != ilink.MessageTypeUser {
		t.Fatalf("消息 = %+v", m)
	}
	if got := m.Text(); got != "帮我查一下\n本周的订单" {
		t.Fatalf("文本 = %q", got)
	}
	if m.HasMedia() {
		t.Fatal("纯文本 / 语音转写不算媒体")
	}
	if up.Msgs[1].Text() != "" || !up.Msgs[1].HasMedia() {
		t.Fatalf("图片消息 = %+v", up.Msgs[1])
	}
}

func TestGetUpdatesSessionExpired(t *testing.T) {
	for _, body := range []map[string]any{{"ret": -14, "errmsg": "session timeout"}, {"ret": 0, "errcode": -14}} {
		c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, body) }))
		_, err := c.GetUpdates(context.Background(), base, "tok-1", "")
		if !errors.Is(err, ilink.ErrSessionExpired) {
			t.Fatalf("%v: 应为会话过期，实际 %v", body, err)
		}
	}
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ret": -1, "errmsg": "busy"})
	}))
	_, err := c.GetUpdates(context.Background(), base, "tok-1", "")
	var ae *ilink.APIError
	if !errors.As(err, &ae) || ae.Ret != -1 || errors.Is(err, ilink.ErrSessionExpired) {
		t.Fatalf("其他错误应为 APIError: %v", err)
	}
	if strings.Contains(err.Error(), "tok-1") {
		t.Fatal("错误消息不得包含令牌")
	}
}

// 长轮询超时是正常情况：返回空更新并保留原游标。
func TestGetUpdatesLongPollTimeout(t *testing.T) {
	release := make(chan struct{})
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer close(release)
	c.SetLongPollTimeout(200 * time.Millisecond)
	up, err := c.GetUpdates(context.Background(), base, "tok-1", "cursor-5")
	if err != nil || len(up.Msgs) != 0 || up.Buf != "cursor-5" {
		t.Fatalf("超时应返回空更新: %+v, %v", up, err)
	}
	// 调用方取消不是超时
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.GetUpdates(ctx, base, "tok-1", "cursor-5"); err == nil {
		t.Fatal("调用方取消应返回错误")
	}
}

func TestSendText(t *testing.T) {
	var got map[string]any
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/sendmessage" {
			http.NotFound(w, r)
			return
		}
		checkBotHeaders(t, r, "tok-1")
		got = readBody(t, r)
		writeJSON(w, map[string]any{"ret": 0, "message_id": "m-9"})
	}))
	if err := c.SendText(context.Background(), base, "tok-1", "owner@im.wechat", "ctx-1", "你好"); err != nil {
		t.Fatal(err)
	}
	msg, _ := got["msg"].(map[string]any)
	if msg["to_user_id"] != "owner@im.wechat" || msg["from_user_id"] != "" || msg["context_token"] != "ctx-1" ||
		msg["message_type"] != float64(2) || msg["message_state"] != float64(2) {
		t.Fatalf("msg = %v", msg)
	}
	if cid, _ := msg["client_id"].(string); !strings.HasPrefix(cid, "zeokeel-") {
		t.Fatalf("client_id = %v", msg["client_id"])
	}
	items, _ := msg["item_list"].([]any)
	if len(items) != 1 {
		t.Fatalf("item_list = %v", items)
	}
	it, _ := items[0].(map[string]any)
	ti, _ := it["text_item"].(map[string]any)
	if it["type"] != float64(1) || ti["text"] != "你好" {
		t.Fatalf("item = %v", it)
	}
	if _, ok := got["base_info"].(map[string]any); !ok {
		t.Fatal("缺少 base_info")
	}

	c2, base2 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ret": -2, "errmsg": "context invalid"})
	}))
	err := c2.SendText(context.Background(), base2, "tok-1", "owner@im.wechat", "ctx-1", "你好")
	var ae *ilink.APIError
	if !errors.As(err, &ae) || ae.Ret != -2 {
		t.Fatalf("ret≠0 应返回 APIError: %v", err)
	}
	c3, base3 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad", http.StatusBadGateway)
	}))
	if err := c3.SendText(context.Background(), base3, "tok-1", "u", "c", "x"); !errors.As(err, &ae) || ae.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("HTTP 非 2xx 应返回 APIError: %v", err)
	}
}

// 媒体解密：AES-128-ECB + PKCS#7；密钥可以是 16 字节原文的 base64，或 32 位十六进制串的 base64。
func TestDecryptMedia(t *testing.T) {
	key := []byte("0123456789abcdef")
	plain := []byte("hello wechat media")
	ct := encryptECB(t, key, plain)
	for name, k := range map[string]string{
		"raw": base64.StdEncoding.EncodeToString(key),
		"hex": base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(key))),
	} {
		got, err := ilink.DecryptMedia(k, ct)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := ilink.DecryptMedia("bad", ct); err == nil {
		t.Fatal("非法密钥应报错")
	}
	if _, err := ilink.DecryptMedia(base64.StdEncoding.EncodeToString(key), ct[:5]); err == nil {
		t.Fatal("密文长度非法应报错")
	}
}

func encryptECB(t *testing.T, key, plain []byte) []byte {
	t.Helper()
	b, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		b.Encrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return out
}

// 扫码状态长轮询：连接被拒绝等网络错误要返回错误（调用方退避），只有长轮询超时才视为"继续等待"（审计 6.3-5）。
func TestGetQRCodeStatusNetworkError(t *testing.T) {
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	dead := srv.URL
	srv.Close()
	_ = base
	if _, err := c.GetQRCodeStatus(context.Background(), dead, "qr"); err == nil {
		t.Fatal("连接被拒绝应返回错误")
	}
	// 长轮询超时：继续等待。
	c2, base2 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	c2.SetLongPollTimeout(200 * time.Millisecond)
	st, err := c2.GetQRCodeStatus(context.Background(), base2, "qr")
	if err != nil || st.Status != ilink.QRWait {
		t.Fatalf("超时应继续等待: %+v %v", st, err)
	}
	// ClientID 透传
	var got map[string]any
	c3, base3 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeJSON(w, map[string]any{"ret": 0})
	}))
	if err := c3.SendText(ilink.WithClientID(context.Background(), "out-1"), base3, "t", "u", "c", "x"); err != nil {
		t.Fatal(err)
	}
	if msg, _ := got["msg"].(map[string]any); msg == nil || msg["client_id"] != "out-1" {
		t.Fatalf("client_id 未透传: %v", got)
	}
}

// getconfig / sendtyping（"对方正在输入"，官方插件 2.4.10 src/api/api.ts）。
func TestTypingAPI(t *testing.T) {
	var cfgBody, typBody map[string]any
	typingRet := 0
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkBotHeaders(t, r, "tok-1")
		switch r.URL.Path {
		case "/ilink/bot/getconfig":
			cfgBody = readBody(t, r)
			writeJSON(w, map[string]any{"ret": 0, "typing_ticket": "dGlja2V0"})
		case "/ilink/bot/sendtyping":
			typBody = readBody(t, r)
			writeJSON(w, map[string]any{"ret": typingRet})
		default:
			http.NotFound(w, r)
		}
	}))
	ticket, err := c.GetConfig(context.Background(), base, "tok-1", "owner@im.wechat", "ctx-1")
	if err != nil || ticket != "dGlja2V0" {
		t.Fatalf("GetConfig = %q %v", ticket, err)
	}
	if cfgBody["ilink_user_id"] != "owner@im.wechat" || cfgBody["context_token"] != "ctx-1" || cfgBody["base_info"] == nil {
		t.Fatalf("getconfig 请求 = %v", cfgBody)
	}
	if err := c.SendTyping(context.Background(), base, "tok-1", "owner@im.wechat", "dGlja2V0", ilink.TypingStart); err != nil {
		t.Fatal(err)
	}
	if typBody["ilink_user_id"] != "owner@im.wechat" || typBody["typing_ticket"] != "dGlja2V0" || typBody["status"] != float64(1) || typBody["base_info"] == nil {
		t.Fatalf("sendtyping 请求 = %v", typBody)
	}
	// sendtyping 只看 HTTP 状态码
	typingRet = -1
	if err := c.SendTyping(context.Background(), base, "tok-1", "owner@im.wechat", "dGlja2V0", ilink.TypingCancel); err != nil {
		t.Fatalf("sendtyping 只看 HTTP 状态: %v", err)
	}
	if typBody["status"] != float64(2) {
		t.Fatalf("取消 status = %v", typBody["status"])
	}
	c2, base2 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad", http.StatusBadGateway)
	}))
	if err := c2.SendTyping(context.Background(), base2, "tok-1", "u", "t", ilink.TypingStart); err == nil {
		t.Fatal("HTTP 非 2xx 应返回错误")
	}
}
