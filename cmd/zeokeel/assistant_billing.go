package main

import (
	"context"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// assistantBillingAdapter 实现 assistant.Billing：构建助手/数据问答的模型调用接入 platform 计费
// （预扣→按实际 usage 结算→失败释放；20.5.5）。svc 延迟取值，兼容 setup 顺序（平台服务在 assistant 之后或之前就绪）。
type assistantBillingAdapter struct {
	svc func() *platform.Service
}

var _ assistant.Billing = (*assistantBillingAdapter)(nil)

func (a *assistantBillingAdapter) service() *platform.Service {
	if a == nil || a.svc == nil {
		return nil
	}
	return a.svc()
}

func (a *assistantBillingAdapter) Reserve(ctx context.Context, in assistant.BillingCall) (any, error) {
	svc := a.service()
	if svc == nil {
		// 失败关闭：平台服务未就绪时不能“调用模型但不计费”。
		return nil, contract.Errorf(contract.CodeUnavailable, "计费服务未就绪，已拒绝本次模型调用")
	}
	conv := in.ConversationID
	res, err := svc.BillingReserveCall(ctx, platform.BillingCallInput{
		UserID: in.UserID, App: in.App, ConversationID: &conv, Purpose: in.Purpose, ModelID: in.Model,
		PromptTokens: in.PromptTokens, MaxTokens: in.MaxTokens,
		RequestID: fmt.Sprintf("assistant:%s:%s:%d", in.App, conv.String(), time.Now().UnixNano()),
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (a *assistantBillingAdapter) Settle(ctx context.Context, lease any, u assistant.Usage, estimated bool) error {
	svc := a.service()
	res, ok := lease.(*platform.BillingReservation)
	if svc == nil {
		return contract.Errorf(contract.CodeUnavailable, "计费服务未就绪，无法结算模型费用")
	}
	if !ok || res == nil {
		return contract.Errorf(contract.CodeInternal, "计费预扣凭据无效，无法结算模型费用")
	}
	return svc.BillingSettleUsage(ctx, res, platform.BillingUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens, Estimated: estimated})
}

func (a *assistantBillingAdapter) Release(ctx context.Context, lease any) error {
	svc := a.service()
	res, ok := lease.(*platform.BillingReservation)
	if svc == nil {
		return contract.Errorf(contract.CodeUnavailable, "计费服务未就绪，无法释放预扣")
	}
	if !ok || res == nil {
		return contract.Errorf(contract.CodeInternal, "计费预扣凭据无效，无法释放")
	}
	return svc.BillingReleaseCall(ctx, res)
}
