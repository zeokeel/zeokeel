package data

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// errSLANoop 表示无需写入：回滚事务（不写审计），调用方视为成功。
var errSLANoop = errors.New("SLA 写回：无变化")

// actionSLA 是服务时限写回字段的历史 action（ADR-091）。
const actionSLA = "sla"

// SetSLAFields 以系统身份把服务时限的截止时间与状态写回记录（ADR-091，workflow → data 注入边 workflow.SLAFieldWriter）：
// 不检查字段可写性与审批锁，走公式、约束、历史（action sla）与 record.updated 事件；
// 同汇总字段，不递增 row_version、不更新 updated_at（ADR-101）：写回不让用户正在编辑的表单与流程中的 row_version 失效。
// 值与当前相同的字段不写；记录已删除时什么也不做。
func (s *Service) SetSLAFields(ctx context.Context, app *model.App, object string, id uuid.UUID, values map[string]any) error {
	o := app.Object(object)
	if o == nil {
		return fmt.Errorf("SLA 写回：对象 %s 不存在", object)
	}
	call := &contract.Call{CapabilityID: app.Key + "." + object + ".sla",
		Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system", Channel: contract.ChannelWorkflow},
		RequestID: "sla:" + id.String() + ":" + uuid.NewString()}
	sys := &sysRun{initiator: contract.SystemUserID, skipLock: true, audit: map[string]any{"source": "sla", "recordId": id.String()}}
	_, err := s.writeWith(ctx, app, o, call, sys, func(ctx context.Context, w *wctx) (any, error) {
		old, err := s.lockRecord(ctx, w, o, id)
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeRuleViolated {
			return nil, errSLANoop // 记录已删除
		}
		if err != nil {
			return nil, err
		}
		set := map[string]any{}
		for k, v := range values {
			if !slaSameValue(old[k], v) {
				set[k] = v
			}
		}
		if len(set) == 0 {
			return nil, errSLANoop
		}
		w.ids = []uuid.UUID{id}
		if _, err := s.systemPatchWith(ctx, w, o, old, nil, set, actionSLA, false); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "fields": keysOf(set)}, nil
	})
	if errors.Is(err, errSLANoop) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("SLA 写回 %s/%s: %w", object, id, err)
	}
	return nil
}

// slaSameValue 比较写回值与记录当前值：日期时间按时刻比较（记录取自 to_jsonb，带会话时区偏移），其余按值比较。
func slaSameValue(old, v any) bool {
	if a, ok := slaInstant(old); ok {
		if b, ok := slaInstant(v); ok {
			return a.Equal(b)
		}
	}
	return reflect.DeepEqual(old, v)
}

func slaInstant(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
