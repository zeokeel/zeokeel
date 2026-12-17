package main

import (
	"context"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// billingLocation 返回计费使用的平台时区（server.timezone；无效时 UTC，配置校验会先拦截）。
func billingLocation(tz string) *time.Location {
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	return time.UTC
}

// billingCheck：计费前置是否就绪（第 20.5 节、ADR-196）。开启拦截（billing.enforce）时缺组织预算/当前模型价目为错误
// （模型调用会被拒绝）；只计量模式下只给提示。
func billingCheck(ctx context.Context, db store.Beginner, tz string) store.Check {
	c := store.Check{ID: "billing", Name: "用量与计费前置", Status: store.StatusOK}
	svc, err := platform.New(platform.Deps{DB: db, Location: billingLocation(tz)})
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	r, err := svc.BillingReadiness(ctx)
	if err != nil {
		c.Status, c.Message = store.StatusError, err.Error()
		return c
	}
	if r.Enforced {
		if len(r.Problems) > 0 {
			c.Status, c.Message, c.Details = store.StatusError, "已开启计费拦截，但前置未就绪", r.Problems
			return c
		}
		c.Message = fmt.Sprintf("已开启计费拦截；当期 %s，%d 个模型有生效价目", r.Period[:7], r.PricedModels)
		return c
	}
	c.Status, c.Message, c.Details = store.StatusInfo, "只计量不拦截（billing.enforce 未开启）", r.Notes
	return c
}
