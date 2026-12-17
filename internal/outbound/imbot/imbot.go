// Package imbot 实现企业 IM 机器人的长连接协议客户端（规格第 23.6.3.1 节，ADR-397）：
// 企业微信智能机器人（WeCom）、飞书长连接（Feishu）、钉钉 Stream（DingTalk）。
// 只负责协议：建连、认证、心跳、收消息并映射为 Message、按协议回复；不含业务（去重、过滤、分条、问答）。
package imbot

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// 连接断开的原因（Run 返回的错误用 errors.Is 判断）。
var (
	// ErrAuth 表示凭据不对（认证被拒绝）；重试前应先让管理员修改凭据。
	ErrAuth = errors.New("凭据不对")
	// ErrKicked 表示同一机器人在别处建立了新连接，本连接被对方关闭（企业微信）。
	ErrKicked = errors.New("在别处建立了连接")
	// ErrStale 表示超过心跳时限没有收到对方的任何数据。
	ErrStale = errors.New("长时间没有收到对方的数据")
	// ErrClosed 表示对方关闭了连接或要求重连。
	ErrClosed = errors.New("对方关闭了连接")
)

// Message 是规范化后的入站消息。
type Message struct {
	ID        string // 渠道的消息 ID（去重用）
	ChatID    string // 群聊为群 ID，单聊为对方 ID
	SenderID  string // 发送人 ID（各家口径不同，仅供记录）
	IsGroup   bool
	Mentioned bool   // 群聊里是否 @ 了机器人（单聊恒为 false）
	Text      string // 文字内容（已去掉开头的 @ 提及）；非文字消息为空
	Kind      string // text / image / file / … 原始消息类型
}

// Replier 回复一条入站消息。
type Replier interface {
	// MaxBytes 是单条回复的上限（UTF-8 字节）；调用方负责按它分条。
	MaxBytes() int
	// Send 发送一条完整回复（不超过 MaxBytes）。
	Send(ctx context.Context, text string) error
}

// Stream 是一条流式回复：Update / Finish 每次传全量内容（不超过 MaxBytes）。
type Stream interface {
	Update(ctx context.Context, full string) error
	Finish(ctx context.Context, full string) error
}

// Streamer 是 Replier 的可选能力：支持原生流式回复的渠道实现它。
type Streamer interface {
	OpenStream(ctx context.Context) (Stream, error)
}

// Handler 处理一条入站消息。由读循环同步调用，必须尽快返回（耗时工作交给后台）。
type Handler func(m Message, r Replier)

// Bot 是一条机器人长连接。
type Bot interface {
	// Run 建立连接并阻塞，直到 ctx 取消（返回 nil）或连接断开（返回原因）。认证成功后调用 onReady。
	Run(ctx context.Context, onReady func(), h Handler) error
}

// Dialer 建立 WebSocket 连接（*outbound.Client 满足）。
type Dialer interface {
	DialWebSocket(ctx context.Context, rawURL string, header http.Header) (*outbound.WebSocket, error)
}

// HTTPDoer 发送 HTTP 请求（*outbound.Client 满足）。
type HTTPDoer interface {
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

var leadingMention = regexp.MustCompile(`^(?:\s*@\S+(?:\s+|$))+`)

// StripLeadingMentions 去掉开头的 @ 提及（"@小助手 请假流程" → "请假流程"）。
func StripLeadingMentions(s string) string {
	return strings.TrimSpace(leadingMention.ReplaceAllString(s, ""))
}

// staleAfter 是心跳时限：超过 2 个心跳间隔 + grace（默认 5 秒）没有收到数据即判定断线。
func staleAfter(interval, grace time.Duration) time.Duration {
	return 2*interval + orDur(grace, 5*time.Second)
}

func orDur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
