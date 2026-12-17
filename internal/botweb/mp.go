package botweb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
)

// 服务号回复的长度：微信文本消息正文上限未逐条核实，按每条 600 字（中文约 1800 字节，低于常见的 2048 字节）分条，
// 一次回答最多 5 条（客服消息在用户发消息后 48 小时内可下发，条数有上限）。
const (
	mpPartRunes = 600
	mpMaxParts  = 5
)

// 服务号用户看到的提示。
const (
	mpPlaceholder = "正在查询，请稍候…"
	mpTextOnly    = "目前只能回答文字问题，请把问题用文字发给我。"
	mpTruncated   = "\n（内容较长，后面的部分没有发出，可以换个更具体的问法。）"
)

// 写到渠道状态、给管理员看的原因。
const (
	mpReasonNoToken    = "还没有填写令牌（Token），无法校验微信服务器的请求。"
	mpReasonBadSig     = "收到的请求签名不对：这里填写的令牌（Token）与公众平台「服务器配置」里的不一致。"
	mpReasonNoAESKey   = "公众平台选择了安全模式（或兼容模式），但这里没有填写消息加解密密钥（EncodingAESKey）。"
	mpReasonBadAESKey  = "收到的消息解不开：这里填写的消息加解密密钥（EncodingAESKey）与公众平台不一致。"
	mpReasonAppID      = "收到的消息不是发给渠道设置里填写的服务号（AppID 不一致）。"
	mpReasonNoApp      = "还没有在机器人的服务号渠道里填写微信服务号的 AppID 和 AppSecret，答案发不出去。"
	mpReasonNetwork    = "平台服务器连不上微信接口（api.weixin.qq.com），请确认服务器可以访问外网。"
	mpStatusConnected  = "connected"
	mpStatusError      = "error"
	mpStatusRewrite    = 10 * time.Minute // 状态没变时最多每 10 分钟回写一次
	mpSeenTTL          = 30 * time.Minute
	mpSeenMax          = 10000
	mpBodyMax          = 1 << 20
	mpCustomerDeadline = 30 * time.Second
)

// mpState 记录服务号的消息去重与各渠道最近回写的状态。
type mpState struct {
	mu     sync.Mutex
	now    func() time.Time
	seen   map[string]time.Time
	status map[uuid.UUID]*mpChanStatus
}

type mpChanStatus struct {
	status, reason string
	at             time.Time
	sendErr        bool // 客服消息发送出错：直到发送成功前，收到消息也不改回"已连通"
}

func newMPState(now func() time.Time) *mpState {
	return &mpState{now: now, seen: map[string]time.Time{}, status: map[uuid.UUID]*mpChanStatus{}}
}

// firstSeen 记录一条消息；已经见过返回 false（微信 5 秒内没收到应答会重试，共 3 次）。
func (s *mpState) firstSeen(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if t, ok := s.seen[key]; ok && now.Sub(t) < mpSeenTTL {
		return false
	}
	if len(s.seen) >= mpSeenMax {
		for k, t := range s.seen {
			if now.Sub(t) >= mpSeenTTL {
				delete(s.seen, k)
			}
		}
		if len(s.seen) >= mpSeenMax {
			s.seen = map[string]time.Time{}
		}
	}
	s.seen[key] = now
	return true
}

// set 决定是否回写状态：kind 为 inbound（收到合法请求）、config（配置问题）、sendErr、sendOK。
func (s *mpState) set(ch uuid.UUID, kind, reason string) (status, why string, write bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status[ch]
	if st == nil {
		st = &mpChanStatus{}
		s.status[ch] = st
	}
	switch kind {
	case "inbound":
		if st.sendErr {
			return "", "", false
		}
		status = mpStatusConnected
	case "sendOK":
		st.sendErr = false
		status = mpStatusConnected
	case "sendErr":
		st.sendErr = true
		status, why = mpStatusError, reason
	default:
		status, why = mpStatusError, reason
	}
	now := s.now()
	if st.status == status && st.reason == why && now.Sub(st.at) < mpStatusRewrite {
		return "", "", false
	}
	st.status, st.reason, st.at = status, why, now
	return status, why, true
}

func (h *Handler) mpReport(t MPTarget, kind, reason string) {
	status, why, write := h.mp.set(t.ChannelID, kind, reason)
	if !write {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.o.BaseContext), 5*time.Second)
	defer cancel()
	if err := h.o.Bots.SetStatus(ctx, t.ChannelID, status, why); err != nil {
		h.o.Logger.Warn("回写服务号渠道状态失败", "channel", t.ChannelID, "err", err)
	}
	if status == mpStatusError {
		h.o.Logger.Warn("微信服务号渠道出错", "bot", t.BotID, "reason", why)
	}
}

func (h *Handler) mpTarget(w http.ResponseWriter, r *http.Request) (MPTarget, bool) {
	id, err := uuid.Parse(r.PathValue("bot"))
	if err != nil {
		http.NotFound(w, r)
		return MPTarget{}, false
	}
	t, err := h.o.Bots.MPChannel(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return t, false
	}
	if err != nil {
		h.o.Logger.Warn("读取服务号渠道失败", "bot", id, "err", err)
		http.Error(w, "服务暂时不可用", http.StatusServiceUnavailable)
		return t, false
	}
	return t, true
}

// mpCheckSignature 校验 URL 签名；不通过时已写出 403。
func (h *Handler) mpCheckSignature(w http.ResponseWriter, t MPTarget, p wxmp.Params) bool {
	if t.Token == "" {
		h.mpReport(t, "config", mpReasonNoToken)
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	if !wxmp.VerifySignature(t.Token, p.Timestamp, p.Nonce, p.Signature) {
		if p.Signature != "" && p.Timestamp != "" && p.Nonce != "" { // 带齐参数的请求才可能来自微信，记下原因
			h.mpReport(t, "config", mpReasonBadSig)
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// mpVerify 是服务器配置校验：签名正确时原样返回 echostr。
func (h *Handler) mpVerify(w http.ResponseWriter, r *http.Request) {
	t, ok := h.mpTarget(w, r)
	if !ok {
		return
	}
	p := wxmp.ParamsFrom(r.URL.Query())
	if !h.mpCheckSignature(w, t, p) {
		return
	}
	h.mpReport(t, "inbound", "")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, p.EchoStr)
}

func success(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "success")
}

func randNonce() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// mpMessage 处理用户消息：5 秒内必须应答。
func (h *Handler) mpMessage(w http.ResponseWriter, r *http.Request) {
	t, ok := h.mpTarget(w, r)
	if !ok {
		return
	}
	p := wxmp.ParamsFrom(r.URL.Query())
	if !h.mpCheckSignature(w, t, p) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mpBodyMax))
	if err != nil {
		success(w)
		return
	}
	var crypter *wxmp.Crypter
	plain := body
	if p.Encrypted() {
		if t.AESKey == "" {
			h.mpReport(t, "config", mpReasonNoAESKey)
			success(w)
			return
		}
		enc, err := wxmp.ParseEncrypt(body)
		if err != nil {
			success(w)
			return
		}
		if !wxmp.VerifyMsgSignature(t.Token, p.Timestamp, p.Nonce, enc, p.MsgSignature) {
			h.mpReport(t, "config", mpReasonBadSig)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if crypter, err = wxmp.NewCrypter(t.AESKey, t.AppID); err != nil {
			h.mpReport(t, "config", mpReasonBadAESKey)
			success(w)
			return
		}
		s, err := crypter.Decrypt(enc)
		if err != nil {
			reason := mpReasonBadAESKey
			if errors.Is(err, wxmp.ErrAppIDMismatch) {
				reason = mpReasonAppID
			}
			h.mpReport(t, "config", reason)
			success(w)
			return
		}
		plain = []byte(s)
	}
	msg, err := wxmp.ParseMessage(plain)
	if err != nil || msg.FromUser == "" {
		success(w)
		return
	}
	h.mpReport(t, "inbound", "")
	reply := func(text string) {
		x := wxmp.TextReply(msg.FromUser, msg.ToUser, text, h.o.Now())
		if crypter != nil {
			enc, err := wxmp.EncryptReply(crypter, t.Token, x, wxmp.Timestamp(h.o.Now()), randNonce())
			if err != nil {
				success(w)
				return
			}
			x = enc
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write(x)
	}
	if !t.ChannelEnabled {
		success(w) // 渠道停用：服务号可能另有用途，不打扰
		return
	}
	var q string
	switch msg.Type {
	case "event":
		if msg.Event == "subscribe" && strings.TrimSpace(t.Greeting) != "" && t.BotEnabled {
			reply(t.Greeting)
			return
		}
		success(w)
		return
	case "text":
		q = strings.TrimSpace(msg.Content)
	case "voice":
		if q = strings.TrimSpace(msg.Recognition); q == "" {
			reply(mpTextOnly)
			return
		}
	default:
		reply(mpTextOnly)
		return
	}
	if !t.BotEnabled {
		reply(msgOff(t.Name))
		return
	}
	if q == "" {
		success(w)
		return
	}
	if msg.MsgID != "" && !h.mp.firstSeen(t.BotID.String()+"|"+msg.MsgID) {
		success(w) // 微信的重试：第一次的请求正在处理
		return
	}
	key := "mp|" + t.ChannelID.String()
	if !h.flight.acquire(key) {
		reply(msgBusy)
		return
	}
	pend := &mpPending{ready: make(chan struct{})}
	h.spawn("botweb-mp-answer", func(ctx context.Context) {
		defer h.flight.release(key)
		h.mpAnswer(ctx, t, msg, q, pend)
	})
	timer := time.NewTimer(h.o.MPFastWait)
	defer timer.Stop()
	select {
	case <-pend.ready:
	case <-timer.C:
	case <-r.Context().Done():
	}
	parts, ready := pend.claim()
	switch {
	case !ready:
		reply(mpPlaceholder) // 来不及：先回"正在查询"，答案生成后用客服消息发出
	case len(parts) == 0:
		success(w)
	default:
		reply(parts[0])
		if len(parts) > 1 {
			rest := parts[1:]
			h.spawn("botweb-mp-send", func(ctx context.Context) { h.mpSend(ctx, t, msg.FromUser, rest) })
		}
	}
}

// mpPending 协调"5 秒内被动回复"与后台回答：答案先好就由被动回复带回，否则由后台用客服消息发出。
type mpPending struct {
	mu       sync.Mutex
	ready    chan struct{}
	done     bool
	parts    []string
	deferred bool
}

// complete 由后台调用；返回 true 表示被动回复已经错过，需要用客服消息发出。
func (p *mpPending) complete(parts []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deferred {
		return true
	}
	p.done, p.parts = true, parts
	close(p.ready)
	return false
}

// claim 由回调处理调用：答案已好时取走；否则标记为由后台发出。
func (p *mpPending) claim() ([]string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return p.parts, true
	}
	p.deferred = true
	return nil, false
}

// collectSink 收集完整回答（服务号不支持流式）。
type collectSink struct {
	done  bool
	final string
	cites []Citation
}

func (k *collectSink) Delta(string) {}
func (k *collectSink) Done(final string, cites []Citation, _ uuid.UUID) {
	k.done, k.final, k.cites = true, final, cites
}

func (h *Handler) mpAnswer(ctx context.Context, t MPTarget, msg wxmp.Message, q string, pend *mpPending) {
	actx, cancel := context.WithTimeout(ctx, h.o.AnswerTimeout)
	defer cancel()
	sink := &collectSink{}
	err := h.o.Bots.Answer(actx, Question{BotID: t.BotID, Channel: "mp", PeerKey: "user:" + msg.FromUser, Text: q, MessageID: msg.MsgID}, sink)
	if errors.Is(err, ErrDuplicate) {
		pend.complete(nil)
		return
	}
	if err != nil {
		h.o.Logger.Warn("服务号回答失败", "bot", t.BotID, "err", err)
	}
	text := msgFailed
	switch {
	case sink.done:
		text = mpCompose(sink.final, sink.cites, t.Internal, strings.TrimRight(h.o.PublicURL, "/"))
	case errors.Is(err, ErrUnavailable):
		text = msgOff(t.Name)
	}
	parts := h.mpParts(text)
	if pend.complete(parts) {
		h.mpSend(ctx, t, msg.FromUser, parts)
	}
}

// mpParts 把回答转成纯文本并分条（最多 5 条，超出时在末尾说明）。
func (h *Handler) mpParts(md string) []string {
	if h.o.PlainText == nil {
		return []string{md}
	}
	parts, more := h.o.PlainText(md, mpPartRunes, mpMaxParts)
	if more && len(parts) > 0 {
		parts[len(parts)-1] += mpTruncated
	}
	return parts
}

// mpCompose 在回答后附上引用：面向内部的机器人附链接（员工登录后能打开），面向外部只列标题。
func mpCompose(answer string, cites []Citation, internal bool, base string) string {
	answer = strings.TrimSpace(answer)
	if len(cites) == 0 {
		return answer
	}
	lines := []string{answer, "", "参考："}
	for i, c := range cites {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = "知识库页面"
		}
		if c.KBName != "" {
			title += "（" + c.KBName + "）"
		}
		line := fmt.Sprintf("%d. %s", i+1, title)
		if u := absLink(c.Link, base); internal && u != "" && strings.HasPrefix(u, "http") {
			line += " " + u
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// mpSend 用客服消息逐条发出；配置类问题记到渠道状态，超出 48 小时窗口只记日志。
func (h *Handler) mpSend(ctx context.Context, t MPTarget, openID string, parts []string) {
	if h.o.Sender == nil || t.AppID == "" || t.AppSecret == "" {
		h.mpReport(t, "sendErr", mpReasonNoApp)
		return
	}
	sctx, cancel := context.WithTimeout(ctx, mpCustomerDeadline)
	defer cancel()
	for _, part := range parts {
		err := h.o.Sender.SendText(sctx, t.AppID, t.AppSecret, openID, part)
		if err == nil {
			continue
		}
		var ae *wxmp.APIError
		switch {
		case errors.As(err, &ae) && ae.CredentialProblem():
			h.mpReport(t, "sendErr", ae.Reason())
		case errors.As(err, &ae):
			h.o.Logger.Warn("服务号客服消息没有发出", "bot", t.BotID, "reason", ae.Reason(), "code", ae.Code)
		default:
			h.mpReport(t, "sendErr", mpReasonNetwork)
			h.o.Logger.Warn("服务号客服消息没有发出", "bot", t.BotID, "err", err)
		}
		return
	}
	h.mpReport(t, "sendOK", "")
}
