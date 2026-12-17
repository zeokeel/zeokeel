// Package botweb 是企业机器人的两个公网入口（规格第 23.6.3.2 节，ADR-409～412，第 1 层）：
//   - 网页嵌入：/bot/web/<访问密钥> 轻量聊天页（平台自带，可用 iframe 嵌入任何网站）与它的接口（信息、SSE 问答、赞踩）；
//     访客不登录、不识别身份，用浏览器本地的随机标识区分会话；每个访客、每个 IP 每分钟限次；
//   - 微信服务号：/bot/mp/<机器人 ID> 服务器配置回调（签名校验、明文 / 安全模式加解密），5 秒内被动回复，
//     来不及时先回"正在查询…"，答案生成后用客服消息发出（纯文本、分条）。
//
// 机器人数据与问答服务经 Bots 接口（由 cmd/zeokeel 包装 platform.Service 注入）；服务号协议在 internal/outbound/wxmp。
package botweb

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

// 后端返回的错误（适配器按此映射）。
var (
	// ErrNotFound 表示访问密钥无效（不存在或已重置）、机器人没有该渠道或回答不存在。
	ErrNotFound = errors.New("不存在")
	// ErrUnavailable 表示机器人已停用。
	ErrUnavailable = errors.New("机器人已停用")
	// ErrDuplicate 表示这条渠道消息已经回答过。
	ErrDuplicate = errors.New("这条消息已经回答过")
)

// WebTarget 是按访问密钥找到的网页渠道。
type WebTarget struct {
	ChannelID      uuid.UUID
	BotID          uuid.UUID
	Name           string
	Avatar         string
	Intro          string
	Greeting       string
	Internal       bool // 面向内部：引用给出站内链接（员工登录后可以打开）；面向外部只给标题
	BotEnabled     bool
	ChannelEnabled bool
}

func (t WebTarget) available() bool { return t.BotEnabled && t.ChannelEnabled }

// MPTarget 是机器人的服务号渠道（机密已解密）。
type MPTarget struct {
	ChannelID      uuid.UUID
	BotID          uuid.UUID
	Name           string
	Greeting       string
	Internal       bool
	Token          string
	AESKey         string // 空为明文模式
	AppID          string
	AppSecret      string
	BotEnabled     bool
	ChannelEnabled bool
}

// Question 是交给问答服务的一条提问。
type Question struct {
	BotID     uuid.UUID
	Channel   string // web / mp
	PeerKey   string
	IsGroup   bool
	Text      string
	MessageID string
}

// Citation 是回答引用的知识库页面；Link 为站内相对地址。
type Citation struct {
	KBName string
	Title  string
	Link   string
}

// Sink 接收回答：Delta 为增量文字；最后调用一次 Done（完整回答、引用与回答的消息 ID，ID 用于赞踩，可能为零值）。
type Sink interface {
	Delta(text string)
	Done(final string, citations []Citation, messageID uuid.UUID)
}

// Bots 是机器人后端（platform.Service 经 cmd/zeokeel 适配）。
type Bots interface {
	// WebByKey 按访问密钥找网页渠道；密钥无效返回 ErrNotFound；停用时照常返回。
	WebByKey(ctx context.Context, key string) (WebTarget, error)
	// MPChannel 读取机器人的服务号渠道；没有返回 ErrNotFound。
	MPChannel(ctx context.Context, botID uuid.UUID) (MPTarget, error)
	// Answer 回答一条提问；ErrUnavailable / ErrDuplicate / ErrNotFound 时没有调用 Done，其他错误时可能已经调用 Done 给出提示。
	Answer(ctx context.Context, q Question, sink Sink) error
	// Feedback 记录访客对回答的赞（1）、踩（-1）或取消（0）。
	Feedback(ctx context.Context, botID, messageID uuid.UUID, value int) error
	// SetStatus 回写渠道状态（connected / error）与原因。
	SetStatus(ctx context.Context, channelID uuid.UUID, status, reason string) error
}

// MPSender 发送服务号客服消息（*wxmp.Client 满足）。
type MPSender interface {
	SendText(ctx context.Context, appID, secret, openID, content string) error
}

// Options 是入口的依赖与参数（零值取默认）。
type Options struct {
	Bots   Bots
	Sender MPSender
	// PlainText 把 Markdown 转成纯文本并切成每条不超过 limit 字、最多 maxParts 条（platform.BotPlainTextParts）。
	PlainText func(md string, limit, maxParts int) ([]string, bool)
	// PublicURL 是平台对外地址，用来把引用的站内链接补全为可点击的地址；为空时保留相对地址。
	PublicURL string
	// TrustedProxies 是 server.trusted_proxies：来自这些地址的请求按 X-Forwarded-For 识别访客 IP。
	TrustedProxies []netip.Prefix
	// BaseContext 是后台回答（服务号）的生命周期；进程退出时取消。
	BaseContext context.Context
	Logger      *slog.Logger
	Now         func() time.Time
	// VisitorPerMinute / IPPerMinute 是网页访客每分钟的提问上限（默认 10 / 60）。
	VisitorPerMinute int
	IPPerMinute      int
	// MaxInFlight 是每个渠道同时回答的问题数（默认 16）。
	MaxInFlight int
	// MPFastWait 是服务号等待答案的时长，超过则先回"正在查询…"（默认 3.5 秒，微信要求 5 秒内应答）。
	MPFastWait time.Duration
	// AnswerTimeout 是单次回答的最长时间（默认 3 分钟）。
	AnswerTimeout time.Duration
}

func (o Options) withDefaults() Options {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.BaseContext == nil {
		o.BaseContext = context.Background()
	}
	if o.VisitorPerMinute <= 0 {
		o.VisitorPerMinute = 10
	}
	if o.IPPerMinute <= 0 {
		o.IPPerMinute = 60
	}
	if o.MaxInFlight <= 0 {
		o.MaxInFlight = 16
	}
	if o.MPFastWait <= 0 {
		o.MPFastWait = 3500 * time.Millisecond
	}
	if o.AnswerTimeout <= 0 {
		o.AnswerTimeout = 3 * time.Minute
	}
	return o
}

// Handler 处理 /bot/ 下的全部请求。
type Handler struct {
	o        Options
	mux      *http.ServeMux
	visitors *limiter
	ips      *limiter
	flight   *inflight
	mp       *mpState
}

// New 创建入口。
func New(o Options) *Handler {
	o = o.withDefaults()
	h := &Handler{o: o, mux: http.NewServeMux(),
		visitors: newLimiter(o.VisitorPerMinute, time.Minute, o.Now),
		ips:      newLimiter(o.IPPerMinute, time.Minute, o.Now),
		flight:   newInflight(o.MaxInFlight),
		mp:       newMPState(o.Now)}
	h.mux.HandleFunc("GET /bot/static/{file}", h.static)
	h.mux.HandleFunc("GET /bot/web/{key}", h.page)
	h.mux.HandleFunc("GET /bot/web/{key}/info", h.info)
	h.mux.HandleFunc("POST /bot/web/{key}/chat", h.chat)
	h.mux.HandleFunc("POST /bot/web/{key}/feedback", h.feedback)
	h.mux.HandleFunc("GET /bot/mp/{bot}", h.mpVerify)
	h.mux.HandleFunc("POST /bot/mp/{bot}", h.mpMessage)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// spawn 在后台运行（服务号的异步回答）。
func (h *Handler) spawn(name string, fn func(ctx context.Context)) {
	run.Go(h.o.BaseContext, name, func(ctx context.Context) error {
		fn(ctx)
		return nil
	}, func(name string, err error) {
		h.o.Logger.Error("机器人入口后台任务失败", "task", name, "err", err)
	})
}
