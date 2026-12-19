package assistant

import (
	"errors"
	"net/http"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 模型上下文长度（ADR-465）：每个模型单独设置（默认模型为 assistant.context_window，其他模型为 ai_model.context_window），
// 未设置时 128000。平台据此决定何时清理旧工具结果、摘要压缩或截断历史。
const (
	DefaultContextWindow = 128000
	MinContextWindow     = 8000
	MaxContextWindow     = 2000000
)

// ContextTokens 返回生效的上下文长度。
func (s Settings) ContextTokens() int {
	n := DefaultContextWindow
	if s.ContextWindow != nil {
		n = *s.ContextWindow
	}
	return min(max(n, MinContextWindow), MaxContextWindow)
}

// contextOverflowHints 是各家模型接口"输入超过上下文长度"错误说明里的片段（小写）。
var contextOverflowHints = []string{
	"context_length_exceeded", "maximum context length", "context length", "context window",
	"prompt is too long", "input is too long", "too many tokens", "range of input length", "input length",
	"reduce the length", "上下文长度", "上下文超", "输入长度", "超过最大长度", "超出最大长度",
}

// contextOverflowRejected：模型服务以 400 / 413 拒绝、说明表明输入超过上下文长度时，返回带 contextOverflow 标记的不可重试错误；
// 其他情况返回 nil。平台收到后先压缩上下文再重试，不按普通错误直接失败。
func contextOverflowRejected(status int, raw []byte) *contract.Error {
	if status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge {
		return nil
	}
	msg := providerMessage(raw)
	low := strings.ToLower(msg + " " + string(raw))
	hit := false
	for _, h := range contextOverflowHints {
		if strings.Contains(low, h) {
			hit = true
			break
		}
	}
	if !hit {
		return nil
	}
	// 模型说明末尾常带句号，去掉后再接中文句号，避免 ".。"
	msg = strings.TrimRight(strings.TrimSpace(msg), ".。!！")
	e := contract.Errorf(contract.CodeUnavailable,
		"对话内容超过了模型能处理的长度：%s。如果模型实际支持的长度更短，请让管理员在 AI 模型页把\"上下文长度\"调小", msg)
	e.Details = map[string]any{contract.DetailContextOverflow: true}
	return e
}

// IsContextOverflow 报告 err 是否为模型服务返回的上下文超长错误。
func IsContextOverflow(err error) bool {
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Details == nil {
		return false
	}
	v, _ := ce.Details[contract.DetailContextOverflow].(bool)
	return v
}
