package assistant

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 上下文长度（ADR-465）：未设置时 128000；超出 8000–2000000 时截断到范围内。
func TestSettingsContextTokens(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, c := range []struct {
		in   *int
		want int
	}{{nil, DefaultContextWindow}, {n(32000), 32000}, {n(100), MinContextWindow}, {n(5_000_000), MaxContextWindow}} {
		if got := (Settings{ContextWindow: c.in}).ContextTokens(); got != c.want {
			t.Errorf("ContextTokens(%v) = %d，期望 %d", c.in, got, c.want)
		}
	}
}

// 各家接口的"上下文超长"错误识别为 context_overflow（不可重试，平台据此先压缩再重试）；其他 400 不受影响。
func TestContextOverflowRejected(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"This model's maximum context length is 32768 tokens. However, your messages resulted in 40000 tokens.","code":"context_length_exceeded"}}`,
		`{"error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
		`{"error":{"message":"Range of input length should be [1, 30720]"}}`,
		`{"error":{"message":"Input is too long for requested model."}}`,
		`{"error":{"message":"输入长度超过模型最大上下文长度"}}`,
	} {
		e := contextOverflowRejected(http.StatusBadRequest, []byte(body))
		if e == nil {
			t.Errorf("应识别为上下文超长：%s", body)
			continue
		}
		if !IsContextOverflow(e) || e.Retryable {
			t.Errorf("应标记 context_overflow 且不可重试：%+v", e)
		}
	}
	if contextOverflowRejected(http.StatusBadRequest, []byte(`{"error":{"message":"invalid api key"}}`)) != nil {
		t.Error("其他 400 不应识别为上下文超长")
	}
	if contextOverflowRejected(http.StatusInternalServerError, []byte(`{"error":{"message":"maximum context length"}}`)) != nil {
		t.Error("非 400/413 不应识别")
	}
	if IsContextOverflow(errors.New("x")) || IsContextOverflow(contract.Errorf(contract.CodeUnavailable, "y")) {
		t.Error("普通错误不是上下文超长")
	}
}

// 模型说明自带句号时，提示里不出现 "。。" / ".。" 这样的双标点。
func TestContextOverflowMessageNoDoublePunct(t *testing.T) {
	e := contextOverflowRejected(http.StatusBadRequest, []byte(`{"error":{"message":"prompt is too long: 9000 tokens."}}`))
	if e == nil {
		t.Fatal("应识别为上下文超长")
	}
	for _, bad := range []string{".。", "。。", "!。", "！。"} {
		if strings.Contains(e.Message, bad) {
			t.Fatalf("提示含双标点 %q: %s", bad, e.Message)
		}
	}
}
