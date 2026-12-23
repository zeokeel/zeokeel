package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

// 消息角色。
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// 内容块类型。
const (
	BlockText       = "text"
	BlockToolUse    = "tool_use"
	BlockToolResult = "tool_result"
	// BlockOpaque 是提供方特有、必须原样传回的块（例如 Anthropic 的 thinking / redacted_thinking）；其他提供方忽略。
	BlockOpaque = "opaque"
	// BlockImage 是用户消息里的图片（员工附件，ADR-432）：字节在 Images 中、不进会话存储；没有字节时不发送。
	BlockImage = "image"
)

// Block 是与提供方无关的消息内容块（也是会话存储格式）。
type Block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`   // tool_use
	Name  string          `json:"name,omitempty"` // tool_use：工具名
	Input json.RawMessage `json:"input,omitempty"`
	// InvalidInput 与 InputError：模型给出的工具参数不是合法 JSON 对象时（第 14.3.2 节），Input 为 {}，
	// InvalidInput 保存原始文本（过长时截断），InputError 为解析错误说明；该调用不执行。
	InvalidInput string          `json:"invalidInput,omitempty"`
	InputError   string          `json:"inputError,omitempty"`
	ToolUseID    string          `json:"toolUseId,omitempty"` // tool_result
	Content      string          `json:"content,omitempty"`   // tool_result：JSON 文本
	IsError      bool            `json:"isError,omitempty"`
	Provider     string          `json:"provider,omitempty"` // opaque
	Raw          json.RawMessage `json:"raw,omitempty"`      // opaque
	// Citations 是文本块的引用（Anthropic 响应格式原样，例如模型自带搜索的 web_search_result_location，ADR-481）；
	// 回传给 Anthropic 时随文本块发送，其他协议忽略。
	Citations json.RawMessage `json:"citations,omitempty"`
	// Note 标记平台追加给模型的说明（例如输出截断后的续写要求，第 14.3.2 节）：不是用户输入，
	// 不作为界面上的用户消息，也不作为历史的起点。
	Note bool `json:"note,omitempty"`
	// Images 是随工具结果（Agent read_file 读图，ADR-311）或图片块（员工附件，ADR-432）交给模型的图片；不进会话存储。
	Images []Image `json:"-"`
}

// Image 是一张图片（原始字节与 MIME 类型）。
type Image struct {
	MediaType string
	Data      []byte
}

// TextBlock 构造文本块。
func TextBlock(s string) Block { return Block{Type: BlockText, Text: s} }

// Message 是一条对话消息。
type Message struct {
	Role    string  `json:"role"`
	Content []Block `json:"content"`
}

// Request 是一次模型调用。
type Request struct {
	Model     string
	System    string
	Messages  []Message
	Tools     []ToolDef
	MaxTokens int
	// WebSearch 非空时请求带模型自带的联网搜索（服务端工具，ADR-477）；只有 Anthropic 协议支持，其他协议忽略。
	WebSearch *WebSearchTool
}

// WebSearchTool 是模型自带联网搜索的参数：MaxUses 为单次请求内最多搜索次数（≤ 0 时不限制）。
type WebSearchTool struct {
	MaxUses int
}

// StopReason 是模型停止的原因。
type StopReason string

// 停止原因（统一为 Anthropic 的取值）。
const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefusal   StopReason = "refusal"
	// StopPauseTurn：服务端工具（模型自带搜索）循环达到上限暂停，把本次回复原样追加为 assistant 消息再请求即可继续（ADR-477）。
	StopPauseTurn StopReason = "pause_turn"
)

// Usage 是 token 用量。
type Usage struct {
	// InputTokens 是未命中缓存的输入 token（与缓存读写互不重叠，ADR-281）。
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
	// CacheReadTokens 是命中提示缓存的输入 token；CacheWriteTokens 是写入提示缓存的输入 token（ADR-281）。
	CacheReadTokens  int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64 `json:"cacheWriteTokens,omitempty"`
	// WebSearchRequests 是本次调用中模型自带联网搜索的次数（usage.server_tool_use.web_search_requests，ADR-477），不计入 token。
	WebSearchRequests int64 `json:"webSearchRequests,omitempty"`
}

// Total 返回本次调用处理的全部 token（输入 + 输出 + 缓存读写）。
func (u Usage) Total() int64 {
	return u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// Response 是模型的完整回复。
type Response struct {
	Content    []Block
	StopReason StopReason
	Usage      Usage
}

// Provider 是模型接口：只用到 "消息 + 工具调用 + 流式输出"（第 14.2 节）。onText 收到文本增量（可为 nil）。
type Provider interface {
	Stream(ctx context.Context, req *Request, onText func(string)) (*Response, error)
}

// Doer 发送出站请求；*outbound.Client 实现（第 16.6 节：模型地址同样经过统一出站客户端）。
type Doer interface {
	DoWith(ctx context.Context, req *http.Request, ro outbound.RequestOptions) (*http.Response, error)
}

// NewProvider 按设置创建模型客户端（标准库 net/http 经 outbound，不引入厂商 SDK）。
func NewProvider(s Settings, d Doer) (Provider, error) {
	switch s.Provider {
	case ProviderAnthropic:
		return &anthropicProvider{s: s, d: d}, nil
	case ProviderOpenAICompatible:
		return &openAIProvider{s: s, d: d}, nil
	case ProviderOpenAIResponses:
		return &openAIResponsesProvider{s: s, d: d}, nil
	}
	return nil, notConfigured("assistant.provider 应为 " + providerChoices)
}

// ModelIdleTimeout 是读取模型流式回复时两次读之间的最长间隔。
const ModelIdleTimeout = 60 * time.Second

// streamOptions：模型回复是流式响应，总超时取出站客户端配置的流式上限（outbound.Options.MaxStreamTimeout），
// 并以空闲超时发现停滞的连接。
var streamOptions = outbound.RequestOptions{Stream: true, IdleTimeout: ModelIdleTimeout}

// postStream 发送 JSON 请求并在 2xx 时返回响应体；否则转换为 unavailable 错误。
func postStream(ctx context.Context, d Doer, url string, body any, header http.Header) (io.ReadCloser, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("编码模型请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, notConfigured("assistant.base_url 无效")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := d.DoWith(ctx, req, streamOptions)
	if err != nil {
		if e := totalTimeout(err); e != nil {
			return nil, e
		}
		if e := tooLarge(err); e != nil {
			return nil, e
		}
		e := contract.Wrap(contract.CodeUnavailable, err, "模型服务不可用："+err.Error())
		e.Retryable = true
		return nil, e
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		if e := maxTokensRejected(resp.StatusCode, raw, body); e != nil {
			return nil, e
		}
		if e := contextOverflowRejected(resp.StatusCode, raw); e != nil {
			return nil, e
		}
		return nil, httpError(resp.StatusCode, raw)
	}
	return resp.Body, nil
}

// httpError 从提供方错误体中取出说明（两种提供方的错误体都是 {"error":{"message":…}}）。
func httpError(status int, raw []byte) error {
	msg := providerMessage(raw)
	e := contract.Errorf(contract.CodeUnavailable, "模型服务返回 HTTP %d：%s", status, msg)
	e.Retryable = status == http.StatusTooManyRequests || status >= 500
	return e
}

// maxTokensRejected：模型服务以 400 拒绝请求、错误说明表明 max_tokens 超过模型允许的上限时，返回不可重试的明确提示
// （单次输出上限是平台设置 assistant.max_output_tokens，第 14.2 节）；其他情况返回 nil。
func maxTokensRejected(status int, raw []byte, body any) *contract.Error {
	if status != http.StatusBadRequest {
		return nil
	}
	msg := providerMessage(raw)
	low := strings.ToLower(msg)
	if !strings.Contains(low, "max_tokens") && !strings.Contains(low, "max_completion_tokens") &&
		!strings.Contains(low, "maximum allowed number of output tokens") && !strings.Contains(low, "max_output_tokens") {
		return nil
	}
	cur := "当前值"
	if m, ok := body.(map[string]any); ok {
		if n, ok := m["max_tokens"].(int); ok {
			cur = fmt.Sprintf("当前 %d", n)
		}
	}
	return contract.Errorf(contract.CodeUnavailable,
		"模型不接受当前的单次输出上限（%s tokens）：%s。请让管理员在 AI 模型页把\"单次输出上限\"调小到模型允许的范围内", cur, msg)
}

// providerMessage 从提供方错误体中取出说明（两种提供方的错误体都是 {"error":{"message":…}}），至多 500 字节。
func providerMessage(raw []byte) string {
	var eb struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &eb) == nil && eb.Error.Message != "" {
		msg = eb.Error.Message
	}
	if len(msg) > 500 {
		msg = truncateUTF8(msg, 500)
	}
	return msg
}

func streamError(msg string) error {
	e := contract.Errorf(contract.CodeUnavailable, "模型服务出错：%s", msg)
	e.Retryable = true
	return e
}

// totalTimeout：模型回复超过出站总超时（security.outbound_max_stream_timeout）时返回不可重试的错误——
// 总超时是确定性的，同样的请求重试仍会超时，应由管理员调大上限；不是总超时时返回 nil。
func totalTimeout(err error) *contract.Error {
	var te *outbound.TimeoutError
	if !errors.As(err, &te) {
		return nil
	}
	return contract.Wrap(contract.CodeUnavailable, err,
		fmt.Sprintf("模型回复超时（当前上限 %s），请管理员调大 security.outbound_max_stream_timeout", te.Limit))
}

// tooLarge：模型回复超过流式大小上限（单个事件 1 MB、总量 64 MB，第 16.6 节、ADR-031）时返回不可重试的错误——
// 同样的请求重试仍会超限；不是大小超限时返回 nil。
func tooLarge(err error) *contract.Error {
	if !errors.Is(err, outbound.ErrResponseTooLarge) {
		return nil
	}
	var te *outbound.ResponseTooLargeError
	switch {
	case errors.As(err, &te) && te.Stream && te.Total:
		return contract.Wrap(contract.CodeUnavailable, err, fmt.Sprintf(
			"模型回复总量超过 %d MB 上限，请缩小单次请求的范围（例如分步生成应用）", te.Limit>>20))
	case errors.As(err, &te) && te.Stream:
		return contract.Wrap(contract.CodeUnavailable, err, fmt.Sprintf(
			"模型回复的单个事件超过 %d MB 上限，模型服务返回的流式数据异常", te.Limit>>20))
	}
	return contract.Wrap(contract.CodeUnavailable, err, "模型回复超过大小上限："+err.Error())
}

// readFailed 包装读取流时的错误（超时、连接中断、超过大小上限）。
func readFailed(err error) error {
	if e := totalTimeout(err); e != nil {
		return e
	}
	if e := tooLarge(err); e != nil {
		return e
	}
	e := contract.Wrap(contract.CodeUnavailable, err, "读取模型回复失败："+err.Error())
	e.Retryable = true
	return e
}

// finishStream 处理 readSSE 的结果：收到结束标记（或 finished 为 true）返回 nil；流提前结束视为回复不完整；
// 解析出的提供方错误原样返回；读取错误包装为 unavailable。
func finishStream(err error, finished bool) error {
	if errors.Is(err, errStreamDone) || (err == nil && finished) {
		return nil
	}
	if err == nil {
		return streamError("回复不完整（连接提前结束）")
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return err
	}
	return readFailed(err)
}

// errStreamDone 表示收到流结束标记。
var errStreamDone = errors.New("流结束")

// emptyObject 返回可安全编码的参数：空串或非法 JSON（例如模型给出的非法工具参数，第 14.3.2 节）返回 {}。
func emptyObject(raw string) json.RawMessage {
	if strings.TrimSpace(raw) == "" || !json.Valid([]byte(raw)) {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(raw)
}
