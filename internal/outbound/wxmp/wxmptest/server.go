// Package wxmptest 是微信公众平台接口的本地 mock 服务器（stable_token、客服消息），以及构造回调请求的辅助函数，
// 按官方文档的协议实现，供测试使用（规格第 23.6.3.2 节）。不连接真实的微信服务器。
package wxmptest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
)

// Sent 是一条收到的客服消息。
type Sent struct {
	ToUser  string
	Content string
}

// Server 模拟公众平台接口。
type Server struct {
	*httptest.Server
	appID, secret string

	mu         sync.Mutex
	gen        int
	valid      map[string]bool
	sent       []Sent
	tokenCalls int
	lastForce  bool
	failSend   int
	failToken  int
}

// New 启动 mock 服务器；appID / secret 是正确的凭据。
func New(t testing.TB, appID, secret string) *Server {
	s := &Server{appID: appID, secret: secret, valid: map[string]bool{}}
	// 不用 ServeMux 注册路由（routecheck 只允许第 10.12 节的平台路由，mock 按路径分发）
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/cgi-bin/stable_token":
			s.stableToken(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/cgi-bin/message/custom/send":
			s.customSend(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, code int) {
	writeJSON(w, map[string]any{"errcode": code, "errmsg": "mock error " + strconv.Itoa(code)})
}

func (s *Server) stableToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GrantType    string `json:"grant_type"`
		AppID        string `json:"appid"`
		Secret       string `json:"secret"`
		ForceRefresh bool   `json:"force_refresh"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenCalls++
	s.lastForce = in.ForceRefresh
	if s.failToken != 0 {
		errJSON(w, s.failToken)
		return
	}
	if in.GrantType != "client_credential" || in.AppID != s.appID {
		errJSON(w, 40013)
		return
	}
	if in.Secret != s.secret {
		errJSON(w, 40125)
		return
	}
	s.gen++
	tok := fmt.Sprintf("TOKEN_%d", s.gen)
	s.valid[tok] = true
	writeJSON(w, map[string]any{"access_token": tok, "expires_in": 7200})
}

func (s *Server) customSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ToUser  string `json:"touser"`
		MsgType string `json:"msgtype"`
		Text    struct {
			Content string `json:"content"`
		} `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.valid[r.URL.Query().Get("access_token")] {
		errJSON(w, 40001)
		return
	}
	if s.failSend != 0 {
		errJSON(w, s.failSend)
		return
	}
	if in.MsgType != "text" || in.ToUser == "" {
		errJSON(w, 40008)
		return
	}
	s.sent = append(s.sent, Sent{ToUser: in.ToUser, Content: in.Text.Content})
	writeJSON(w, map[string]any{"errcode": 0, "errmsg": "ok"})
}

// Sent 返回收到的客服消息。
func (s *Server) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sent(nil), s.sent...)
}

// TokenCalls 是换取令牌的次数；LastForceRefresh 是最近一次是否强制刷新。
func (s *Server) TokenCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenCalls
}

// LastForceRefresh 见 TokenCalls。
func (s *Server) LastForceRefresh() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastForce
}

// ExpireTokens 让已发出的令牌全部失效。
func (s *Server) ExpireTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.valid = map[string]bool{}
}

// FailSend 让之后的客服消息返回错误码（0 恢复）；FailToken 同理作用于换取令牌。
func (s *Server) FailSend(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failSend = code
}

// FailToken 见 FailSend。
func (s *Server) FailToken(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failToken = code
}

// Callback 构造微信服务器推给回调地址的请求（明文或安全模式）。
type Callback struct {
	Token  string
	AESKey string // 非空为安全模式
	AppID  string
	Now    time.Time
}

// Verify 返回服务器配置校验（GET）的查询串。
func (c Callback) Verify(echo string) url.Values {
	ts, nonce := wxmp.Timestamp(c.now()), "nonce"+strconv.FormatInt(c.now().UnixNano()%100000, 10)
	return url.Values{"signature": {wxmp.Signature(c.Token, ts, nonce)}, "timestamp": {ts}, "nonce": {nonce}, "echostr": {echo}}
}

func (c Callback) now() time.Time {
	if c.Now.IsZero() {
		return time.Now()
	}
	return c.Now
}

// Text 返回一条用户文本消息的 XML（明文）。
func Text(toUser, fromUser, content, msgID string) []byte {
	return []byte(fmt.Sprintf(`<xml><ToUserName><![CDATA[%s]]></ToUserName><FromUserName><![CDATA[%s]]></FromUserName>`+
		`<CreateTime>%d</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[%s]]></Content><MsgId>%s</MsgId></xml>`,
		toUser, fromUser, time.Now().Unix(), content, msgID))
}

// Event 返回一条事件消息的 XML（明文）。
func Event(toUser, fromUser, event string) []byte {
	return []byte(fmt.Sprintf(`<xml><ToUserName><![CDATA[%s]]></ToUserName><FromUserName><![CDATA[%s]]></FromUserName>`+
		`<CreateTime>%d</CreateTime><MsgType><![CDATA[event]]></MsgType><Event><![CDATA[%s]]></Event></xml>`, toUser, fromUser, time.Now().Unix(), event))
}

// Media 返回一条非文字消息（image / video …）的 XML（明文）。
func Media(toUser, fromUser, kind, msgID string) []byte {
	return []byte(fmt.Sprintf(`<xml><ToUserName><![CDATA[%s]]></ToUserName><FromUserName><![CDATA[%s]]></FromUserName>`+
		`<CreateTime>%d</CreateTime><MsgType><![CDATA[%s]]></MsgType><MediaId>m</MediaId><MsgId>%s</MsgId></xml>`, toUser, fromUser, time.Now().Unix(), kind, msgID))
}

// Push 把消息 XML 包装成回调请求的查询串与请求体（安全模式时加密并带 msg_signature）。
func (c Callback) Push(openID string, plain []byte) (url.Values, []byte, error) {
	ts := wxmp.Timestamp(c.now())
	nonce := "n" + strconv.FormatInt(c.now().UnixNano()%1000000, 10)
	q := url.Values{"signature": {wxmp.Signature(c.Token, ts, nonce)}, "timestamp": {ts}, "nonce": {nonce}, "openid": {openID}}
	if c.AESKey == "" {
		return q, plain, nil
	}
	cr, err := wxmp.NewCrypter(c.AESKey, c.AppID)
	if err != nil {
		return nil, nil, err
	}
	enc, err := cr.Encrypt(string(plain))
	if err != nil {
		return nil, nil, err
	}
	q.Set("encrypt_type", "aes")
	q.Set("msg_signature", wxmp.MsgSignature(c.Token, ts, nonce, enc))
	body := fmt.Sprintf(`<xml><ToUserName><![CDATA[gh_test]]></ToUserName><Encrypt><![CDATA[%s]]></Encrypt></xml>`, enc)
	return q, []byte(body), nil
}

// OpenReply 解开回调的被动回复：安全模式先核对签名并解密，返回明文 XML 解析的消息；空回复或 "success" 返回 ok=false。
func (c Callback) OpenReply(body []byte) (wxmp.Message, bool, error) {
	if len(body) == 0 || string(body) == "success" {
		return wxmp.Message{}, false, nil
	}
	plain := body
	if c.AESKey != "" {
		var env struct {
			Encrypt, MsgSignature, TimeStamp, Nonce string
		}
		if err := xmlUnmarshal(body, &env); err != nil {
			return wxmp.Message{}, false, err
		}
		if !wxmp.VerifyMsgSignature(c.Token, env.TimeStamp, env.Nonce, env.Encrypt, env.MsgSignature) {
			return wxmp.Message{}, false, fmt.Errorf("被动回复的签名不对")
		}
		cr, err := wxmp.NewCrypter(c.AESKey, c.AppID)
		if err != nil {
			return wxmp.Message{}, false, err
		}
		s, err := cr.Decrypt(env.Encrypt)
		if err != nil {
			return wxmp.Message{}, false, err
		}
		plain = []byte(s)
	}
	m, err := wxmp.ParseMessage(plain)
	return m, err == nil, err
}
