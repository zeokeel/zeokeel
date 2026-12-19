package botweb

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/run"
)

//go:embed assets/index.html assets/embed.css assets/embed.js assets/embed-core.js
var assets embed.FS

// staticFiles 是可以下载的静态文件及其类型。
// bounded: 只读常量表，初始化后不再写入。
var staticFiles = map[string]string{
	"embed.css":     "text/css; charset=utf-8",
	"embed.js":      "text/javascript; charset=utf-8",
	"embed-core.js": "text/javascript; charset=utf-8",
}

// embedCSP 允许任何网站用 iframe 嵌入；脚本、样式、接口都只来自平台自身，不允许内联脚本。
const embedCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"frame-ancestors *; base-uri 'none'; form-action 'none'"

// 访客看到的提示（不出现技术词）。
const (
	msgInvalid     = "这个对话链接已失效，请向提供链接的网站或同事获取新的链接。"
	msgBadRequest  = "页面状态异常，请刷新页面后再试。"
	msgEmpty       = "请输入问题。"
	msgTooLong     = "问题太长了，请控制在 2000 字以内。"
	msgBusy        = "现在提问的人有点多，请稍后再问。"
	msgFailed      = "抱歉，暂时没能回答，请稍后再试。"
	questionMaxLen = 2000
)

func msgOff(name string) string {
	if name == "" {
		return "这个对话窗口暂时停用了，请稍后再来。"
	}
	return "「" + name + "」暂时停用了，请稍后再来，或通过其他方式联系我们。"
}

func msgTooFrequent(wait time.Duration) string {
	return fmt.Sprintf("提问太频繁了，请等 %d 秒再问。", int(math.Ceil(wait.Seconds())))
}

var visitorRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpx.WriteJSON(w, code, v, httpx.JSONOptions{Charset: true, CacheControl: "no-store"})
}

func errJSON(w http.ResponseWriter, code int, reason, msg string) {
	writeJSON(w, code, map[string]any{"reason": reason, "message": msg})
}

func (h *Handler) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	ct, ok := staticFiles[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := assets.ReadFile("assets/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Security-Policy", embedCSP)
	_, _ = w.Write(b)
}

// page 返回嵌入页（同一个静态页面，脚本按地址里的访问密钥加载机器人信息）。
func (h *Handler) page(w http.ResponseWriter, r *http.Request) {
	b, err := assets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "页面不可用", http.StatusInternalServerError)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-cache")
	hd.Set("Content-Security-Policy", embedCSP)
	hd.Del("X-Frame-Options")
	hd.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(b)
}

// target 读取访问密钥对应的网页渠道；无效时已写出 404。
func (h *Handler) target(w http.ResponseWriter, r *http.Request) (WebTarget, bool) {
	t, err := h.o.Bots.WebByKey(r.Context(), r.PathValue("key"))
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"available": false, "reason": "invalid", "message": msgInvalid})
		return t, false
	}
	if err != nil {
		h.o.Logger.Warn("读取网页嵌入失败", "err", err)
		errJSON(w, http.StatusServiceUnavailable, "error", msgFailed)
		return t, false
	}
	return t, true
}

func (h *Handler) info(w http.ResponseWriter, r *http.Request) {
	t, ok := h.target(w, r)
	if !ok {
		return
	}
	out := map[string]any{"available": t.available(), "name": t.Name, "avatar": t.Avatar, "intro": t.Intro, "greeting": t.Greeting}
	if !t.available() {
		out["reason"], out["message"] = "off", msgOff(t.Name)
	}
	writeJSON(w, http.StatusOK, out)
}

type chatInput struct {
	Visitor string `json:"visitor"`
	Text    string `json:"text"`
}

func decodeBody(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(v)
}

func (h *Handler) chat(w http.ResponseWriter, r *http.Request) {
	var in chatInput
	if err := decodeBody(r, &in); err != nil || !visitorRe.MatchString(in.Visitor) {
		errJSON(w, http.StatusBadRequest, "bad_request", msgBadRequest)
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		errJSON(w, http.StatusBadRequest, "empty", msgEmpty)
		return
	}
	if utf8.RuneCountInString(in.Text) > questionMaxLen {
		errJSON(w, http.StatusBadRequest, "too_long", msgTooLong)
		return
	}
	t, ok := h.target(w, r)
	if !ok {
		return
	}
	if !t.available() {
		errJSON(w, http.StatusConflict, "off", msgOff(t.Name))
		return
	}
	if ok, wait := h.visitors.allow(t.ChannelID.String() + "|" + in.Visitor); !ok {
		h.tooFrequent(w, wait)
		return
	}
	// 访客 IP 与 auth/httpapi/oauth 使用同一套 trusted_proxies 规则；无法识别来源时不参与 IP 限流（仍受访客限流约束）。
	if a := httpx.ClientIP(r, h.o.TrustedProxies); a.IsValid() {
		if ok, wait := h.ips.allow(a.String()); !ok {
			h.tooFrequent(w, wait)
			return
		}
	}
	key := t.ChannelID.String()
	if !h.flight.acquire(key) {
		errJSON(w, http.StatusTooManyRequests, "busy", msgBusy)
		return
	}
	defer h.flight.release(key)

	ctx, cancel := context.WithTimeout(r.Context(), h.o.AnswerTimeout)
	defer cancel()
	sw := newSSEWriter(w)
	sw.start(ctx)
	defer sw.stop()
	sink := &webSink{sw: sw, internal: t.Internal, base: strings.TrimRight(h.o.PublicURL, "/")}
	err := h.o.Bots.Answer(ctx, Question{BotID: t.BotID, Channel: "web", PeerKey: "web:" + in.Visitor, Text: in.Text}, sink)
	if sink.done {
		return
	}
	msg := msgFailed
	if errors.Is(err, ErrUnavailable) {
		msg = msgOff(t.Name)
	}
	if err != nil {
		h.o.Logger.Warn("网页嵌入回答失败", "bot", t.BotID, "err", err)
	}
	sw.event("error", map[string]any{"message": msg})
}

func (h *Handler) tooFrequent(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	errJSON(w, http.StatusTooManyRequests, "rate_limited", msgTooFrequent(wait))
}

func (h *Handler) feedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Visitor   string    `json:"visitor"`
		MessageID uuid.UUID `json:"messageId"`
		Value     int       `json:"value"`
	}
	if err := decodeBody(r, &in); err != nil || !visitorRe.MatchString(in.Visitor) || in.Value < -1 || in.Value > 1 {
		errJSON(w, http.StatusBadRequest, "bad_request", msgBadRequest)
		return
	}
	t, ok := h.target(w, r)
	if !ok {
		return
	}
	if ok, wait := h.visitors.allow("fb|" + t.ChannelID.String() + "|" + in.Visitor); !ok {
		h.tooFrequent(w, wait)
		return
	}
	err := h.o.Bots.Feedback(r.Context(), t.BotID, in.MessageID, in.Value)
	if errors.Is(err, ErrNotFound) {
		errJSON(w, http.StatusNotFound, "not_found", "这条回答已不存在。")
		return
	}
	if err != nil {
		h.o.Logger.Warn("网页嵌入评价失败", "bot", t.BotID, "err", err)
		errJSON(w, http.StatusServiceUnavailable, "error", "评价没有保存成功，请稍后再试。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- SSE ----

type sseWriter struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	rc     *http.ResponseController
	cancel context.CancelFunc
	closed bool
	// writeTimeout 是单次写出的写超时，默认 sseWriteTimeout（测试可改小）。
	writeTimeout time.Duration
}

// sseWriteTimeout 是单次写出（事件或心跳）的写超时：访客不读数据时写出按时失败并关闭流，不会挂住回答（ADR-474）。
const sseWriteTimeout = 30 * time.Second

var errSSEClosed = errors.New("流式响应已结束")

func newSSEWriter(w http.ResponseWriter) *sseWriter {
	return &sseWriter{w: w, rc: http.NewResponseController(w), writeTimeout: sseWriteTimeout}
}

// sseHeartbeat 是保持连接的注释行间隔（防止代理在模型思考时断开）。
const sseHeartbeat = 15 * time.Second

func (s *sseWriter) start(ctx context.Context) {
	hd := s.w.Header()
	hd.Set("Content-Type", "text/event-stream; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
	s.mu.Lock()
	s.extendDeadlineLocked()
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.closed = true
	}
	s.mu.Unlock()
	hb, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	run.Go(hb, "botweb-sse-heartbeat", func(ctx context.Context) error {
		t := time.NewTicker(sseHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				s.mu.Lock()
				if !s.closed {
					s.extendDeadlineLocked()
					_, err := io.WriteString(s.w, ": ping\n\n")
					if err == nil {
						err = s.rc.Flush()
					}
					if err != nil {
						s.closed = true // 访客已断开或写超时：之后不再写
					}
				}
				s.mu.Unlock()
			}
		}
	}, run.LogError)
}

func (s *sseWriter) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Lock() // 等心跳写完，之后不再写
	s.closed = true
	s.mu.Unlock()
}

func (s *sseWriter) event(name string, v any) error {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errSSEClosed
	}
	s.extendDeadlineLocked()
	_, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, b)
	if err == nil {
		if err = s.rc.Flush(); errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	if err != nil {
		s.closed = true // 访客已断开或写超时：关闭流，之后的写出立即返回
		return fmt.Errorf("写出流式事件: %w", err)
	}
	return nil
}

// extendDeadlineLocked 在每次写出前把写截止时间设为 now + writeTimeout；请求结束后 net/http 会清除。调用方须持有 s.mu。
func (s *sseWriter) extendDeadlineLocked() {
	if s.writeTimeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	}
}

// webSink 把回答写成 SSE：delta {text}，最后 done {messageId, text, citations}。
type webSink struct {
	sw       *sseWriter
	internal bool
	base     string
	done     bool
}

func (k *webSink) Delta(text string) {
	if text != "" {
		k.sw.event("delta", map[string]string{"text": text})
	}
}

func (k *webSink) Done(final string, cites []Citation, id uuid.UUID) {
	k.done = true
	out := map[string]any{"text": final, "citations": webCitations(cites, k.internal, k.base)}
	if id != uuid.Nil {
		out["messageId"] = id
	}
	k.sw.event("done", out)
}

// webCitations 整理引用：面向内部的机器人给可点击的链接（员工登录后能打开），面向外部只给标题。
func webCitations(cites []Citation, internal bool, base string) []map[string]any {
	out := make([]map[string]any, 0, len(cites))
	for _, c := range cites {
		m := map[string]any{"title": c.Title, "kbName": c.KBName}
		if internal {
			if u := absLink(c.Link, base); u != "" {
				m["url"] = u
			}
		}
		out = append(out, m)
	}
	return out
}

func absLink(link, base string) string {
	link = strings.TrimSpace(link)
	switch {
	case strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://"):
		return link
	case strings.HasPrefix(link, "/") && !strings.HasPrefix(link, "//"):
		return base + link
	}
	return ""
}
