package assistant

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type recordingBilling struct {
	reserves   []BillingCall
	settled    []settledUsage
	released   int
	reserveErr error
	settleErr  error
}

func (b *recordingBilling) Reserve(_ context.Context, in BillingCall) (any, error) {
	b.reserves = append(b.reserves, in)
	if b.reserveErr != nil {
		return nil, b.reserveErr
	}
	return "lease", nil
}

// settledUsage 是一次结算收到的用量（In/Out 保留旧断言写法）。
type settledUsage struct {
	In, Out   int64
	Usage     Usage
	Estimated bool
}

func (b *recordingBilling) Settle(_ context.Context, _ any, u Usage, estimated bool) error {
	b.settled = append(b.settled, settledUsage{In: u.InputTokens, Out: u.OutputTokens, Usage: u, Estimated: estimated})
	return b.settleErr
}
func (b *recordingBilling) Release(context.Context, any) error {
	b.released++
	return nil
}

// 20.5.5：助手模型调用计费（build/data）——调用前预扣（模型/用户/应用/会话/purpose/prompt 估算）、响应后按实际 usage 结算；
// 预扣失败失败关闭（不调用模型）；模型错误/取消释放预扣。
func TestChatBilling(t *testing.T) {
	t.Run("build 预扣并按实际结算", func(t *testing.T) {
		h := newHarness(t, textReply("好的"))
		fb := &recordingBilling{}
		h.svc.opts.Billing = fb
		out, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.NoError(t, err)
		require.NotNil(t, out)
		require.Len(t, fb.reserves, 1)
		call := fb.reserves[0]
		assert.Equal(t, "build", call.Purpose)
		assert.Equal(t, "crm", call.App)
		assert.Equal(t, h.user.UserID, call.UserID)
		assert.NotEqual(t, [16]byte{}, call.ConversationID)
		assert.Equal(t, DefaultAnthropicModel, call.Model)
		assert.Positive(t, call.PromptTokens)
		assert.Positive(t, call.MaxTokens)
		require.Len(t, fb.settled, 1)
		assert.Equal(t, int64(100), fb.settled[0].In) // fake 模型 usage input=100
		assert.Positive(t, fb.settled[0].Out)
		assert.Zero(t, fb.released)
	})
	t.Run("缓存读写 token 一并结算（ADR-281）", func(t *testing.T) {
		h := newHarness(t, func(int) []string {
			return []string{
				anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":300,"cache_creation_input_tokens":40}}}`),
				anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"好"}}`),
				anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
				anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`),
				anthropicEvent("message_stop", `{"type":"message_stop"}`),
			}
		})
		fb := &recordingBilling{}
		h.svc.opts.Billing = fb
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.NoError(t, err)
		require.Len(t, fb.settled, 1)
		assert.Equal(t, Usage{InputTokens: 10, OutputTokens: 3, CacheReadTokens: 300, CacheWriteTokens: 40}, fb.settled[0].Usage)
		assert.False(t, fb.settled[0].Estimated)
	})
	t.Run("预扣失败不调用模型", func(t *testing.T) {
		h := newHarness(t, textReply("不应调用"))
		fb := &recordingBilling{reserveErr: contract.Errorf(contract.CodeBudgetExceeded, "预算不足，已拒绝本次调用")}
		h.svc.opts.Billing = fb
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.Error(t, err)
		ce := contract.AsError(err)
		require.NotNil(t, ce)
		assert.Equal(t, contract.CodeBudgetExceeded, ce.Code)
		require.Len(t, fb.reserves, 1)
		assert.Empty(t, fb.settled, "预扣失败不得结算")
		assert.Zero(t, fb.released)
	})
	t.Run("data 模式 purpose=data", func(t *testing.T) {
		h := newHarness(t, textReply("有 3 个客户"))
		fb := &recordingBilling{}
		h.svc.opts.Billing = fb
		_, err := h.chat(t, ChatInput{Mode: ModeData, Message: "有多少客户"})
		require.NoError(t, err)
		require.Len(t, fb.reserves, 1)
		assert.Equal(t, "data", fb.reserves[0].Purpose)
		require.Len(t, fb.settled, 1)
	})
	t.Run("计费结算失败仍累加每日 token 用量", func(t *testing.T) {
		h := newHarness(t, textReply("好的"))
		fb := &recordingBilling{settleErr: contract.Errorf(contract.CodeUnavailable, "billing db down")}
		usage := &recordingUsage{}
		h.svc.opts.Billing = fb
		h.svc.opts.Usage = usage
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.Error(t, err)
		require.Len(t, fb.reserves, 1)
		require.Len(t, fb.settled, 1)
		assert.Greater(t, usage.added, int64(0), "计费结算失败时每日 token 用量仍应按实际累加")
		assert.Zero(t, fb.released)
	})
	t.Run("Billing==nil 不计费（兼容）", func(t *testing.T) {
		h := newHarness(t, textReply("好的"))
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.NoError(t, err)
	})
}

type recordingUsage struct {
	added int64
	err   error
}

func (u *recordingUsage) TokensUsed(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (u *recordingUsage) AddTokens(_ context.Context, _ time.Time, n int64) error {
	u.added += n
	return u.err
}

type recordingAtomicUsage struct {
	reserved   []int64
	settled    []struct{ Reserved, Actual int64 }
	addCalls   int
	reserveErr error
}

func (u *recordingAtomicUsage) TokensUsed(context.Context, time.Time) (int64, error) { return 0, nil }
func (u *recordingAtomicUsage) AddTokens(context.Context, time.Time, int64) error {
	u.addCalls++
	return nil
}
func (u *recordingAtomicUsage) ReserveTokens(_ context.Context, _ time.Time, limit, n int64) error {
	if u.reserveErr != nil {
		return u.reserveErr
	}
	u.reserved = append(u.reserved, n)
	return nil
}
func (u *recordingAtomicUsage) SettleTokens(_ context.Context, _ time.Time, reserved, actual int64) error {
	u.settled = append(u.settled, struct{ Reserved, Actual int64 }{reserved, actual})
	return nil
}

// 助手每日 token 配额原子化（与 Agent H3 对齐）：调用前预占、响应后按实际结算；预扣失败/预占超限不调用模型。
func TestChatAtomicQuota(t *testing.T) {
	t.Run("原子预占并按实际结算", func(t *testing.T) {
		h := newHarness(t, textReply("好的"))
		au := &recordingAtomicUsage{}
		h.svc.opts.Usage = au
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.NoError(t, err)
		require.Len(t, au.reserved, 1)
		assert.Positive(t, au.reserved[0])
		require.Len(t, au.settled, 1)
		assert.Equal(t, au.reserved[0], au.settled[0].Reserved)
		assert.Greater(t, au.settled[0].Actual, int64(100))
		assert.Zero(t, au.addCalls, "原子实现不应再走非原子 AddTokens")
	})
	t.Run("计费结算失败仍按实际结算每日配额", func(t *testing.T) {
		h := newHarness(t, textReply("好的"))
		au := &recordingAtomicUsage{}
		h.svc.opts.Usage = au
		h.svc.opts.Billing = &recordingBilling{settleErr: contract.Errorf(contract.CodeUnavailable, "billing db down")}
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.Error(t, err)
		require.Len(t, au.reserved, 1)
		require.Len(t, au.settled, 1)
		assert.Greater(t, au.settled[0].Actual, int64(100), "计费结算失败时每日配额仍需按实际结算")
		assert.Zero(t, au.addCalls)
	})
	t.Run("预占超限不调用模型", func(t *testing.T) {
		h := newHarness(t, textReply("不应调用"))
		au := &recordingAtomicUsage{reserveErr: contract.Errorf(contract.CodeBudgetExceeded, "超限")}
		fb := &recordingBilling{}
		h.svc.opts.Usage = au
		h.svc.opts.Billing = fb
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.Error(t, err)
		ce := contract.AsError(err)
		require.NotNil(t, ce)
		assert.Equal(t, contract.CodeRateLimited, ce.Code)
		assert.Empty(t, fb.reserves, "配额预占失败不得再预扣计费/调用模型")
		assert.Empty(t, au.settled)
	})
	t.Run("在途预占占满时提示稍后重试而不是明天再试", func(t *testing.T) {
		h := newHarness(t, textReply("不应调用"))
		busy := contract.Errorf(contract.CodeRateLimited, "在途占满")
		busy.Retryable, busy.RetryAfterMs = true, 15_000
		au := &recordingAtomicUsage{reserveErr: busy}
		h.svc.opts.Usage = au
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		ce := contract.AsError(err)
		require.NotNil(t, ce)
		assert.Equal(t, contract.CodeRateLimited, ce.Code)
		assert.True(t, ce.Retryable)
		assert.LessOrEqual(t, ce.RetryAfterMs, int64(60_000), "不得把在途占满说成今日用完（RetryAfter 指向次日）")
	})
	t.Run("提供方未返回 usage 时按字节估算并标记", func(t *testing.T) {
		h := newHarness(t, textReplyNoUsage("好的"))
		fb := &recordingBilling{}
		h.svc.opts.Billing = fb
		_, err := h.chat(t, ChatInput{Message: "看看客户对象"})
		require.NoError(t, err)
		require.Len(t, fb.settled, 1)
		assert.True(t, fb.settled[0].Estimated)
		assert.Positive(t, fb.settled[0].In)
		assert.Positive(t, fb.settled[0].Out)
	})
}

// textReplyNoUsage 是不带 usage 的文本回复（模拟不支持 usage 的 OpenAI 兼容网关）。
func textReplyNoUsage(text string) modelTurn {
	return func(int) []string {
		return []string{
			anthropicEvent("message_start", `{"type":"message_start","message":{}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text)),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		}
	}
}
