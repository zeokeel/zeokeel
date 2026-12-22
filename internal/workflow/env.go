package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 测试环境（v2，第 11.9 节）：引擎内部以应用引用（正式版 "<key>"、测试环境 "<key>@test"）标识应用——任务 payload、
// 快照、系统表名都由它推出；能力 ID、事件 source / subject、Principal.App 使用 key，Principal.Env 取环境。

// appKey 返回应用引用中的 key。
func appKey(ref string) string {
	k, _ := store.SplitAppRef(ref)
	return k
}

// appEnv 返回应用引用所指的环境。
func appEnv(ref string) contract.Env {
	_, e := store.SplitAppRef(ref)
	return e
}

// 被拦截的外部副作用的类型（app_<key>_test_sys.intercepted_effect.kind，第 6.20.4 节）。
const (
	EffectWebhook      = "webhook"
	EffectHTTP         = "http"
	EffectMCP          = "mcp"
	EffectEmail        = "email"
	EffectChannel      = "channel"
	EffectCrossAppCall = "cross_app_call"
	EffectPlatformCall = "platform_call"
)

// maxEffectSummary 是摘要的上限（8 KB）。
const maxEffectSummary = 8 << 10

// Effect 是一条被拦截的外部副作用。
type Effect struct {
	Kind, Source, Target string
	Summary              map[string]any // 已脱敏：不含请求体、密钥与查询串
	RecordIDs            []uuid.UUID
	FlowInstanceID       *uuid.UUID
}

// interceptedResult 是被拦截的调用返回给流程的模拟结果。
func interceptedResult() map[string]any { return map[string]any{"intercepted": true} }

// stripQuery 去掉 URL 的查询串与片段（拦截记录的 target，第 6.20.4 节）。
func stripQuery(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			return raw[:i]
		}
		return raw
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}

// intercept 在应用 app（测试环境引用）的系统表中记一行 intercepted_effect；tx 为空时开启新事务。
func (e *Engine) intercept(ctx context.Context, tx pgx.Tx, app string, ef Effect) error {
	sum, err := json.Marshal(ef.Summary)
	if err != nil || len(sum) > maxEffectSummary {
		sum = []byte(`{"truncated":true}`)
	}
	if ef.Summary == nil {
		sum = []byte(`{}`)
	}
	ins := func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, err := tx.Exec(ctx, sqlq("intercepted_effect_insert", n),
			uuid.Must(uuid.NewV7()), e.d.Now().UTC(), ef.Kind, ef.Source, ef.Target, sum, ef.RecordIDs, ef.FlowInstanceID)
		if err != nil {
			return fmt.Errorf("记录被拦截的外部副作用: %w", err)
		}
		return nil
	}
	if tx != nil {
		n, err := store.AppNamesFor(app)
		if err != nil {
			return err
		}
		return ins(ctx, tx, n)
	}
	return appTx(ctx, e.d.DB, app, false, ins)
}

// eventSummary 是 Webhook 拦截记录的摘要：事件类型、主题与 ID（不含事件数据）。
func eventSummary(ev *CloudEvent) map[string]any {
	if ev == nil {
		return map[string]any{}
	}
	return map[string]any{"eventType": ev.Type, "subject": ev.Subject, "eventId": ev.ID}
}

// eventRecordIDs 取记录事件的记录 ID（data.record.id）。
func eventRecordIDs(ev *CloudEvent) []uuid.UUID {
	if ev == nil {
		return nil
	}
	var d struct {
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if json.Unmarshal(ev.Data, &d) != nil {
		return nil
	}
	if id, err := uuid.Parse(d.Record.ID); err == nil {
		return []uuid.UUID{id}
	}
	return nil
}

// testEnvCall 处理测试环境中流程对能力的调用（第 6.20.4 节、第 11.9 节）：本应用能力在测试环境执行；其他应用的 query
// 读取对方正式版（返回 Env = prod 的调用者）；platform.notification.send 照常（站内通知带测试环境标记）；
// 其他应用或平台的非 query 能力不执行，记 intercepted_effect 并返回 intercepted = true。
// 判断依据只有调用者的环境与 CapabilityInfo 给出的目标能力 Kind（不新增注入边）。
// 拦截前按能力定义校验参数（ADR-505），参数错误照常作为调用错误返回。
func (e *Engine) testEnvCall(ctx context.Context, p *contract.Principal, capability string, raw json.RawMessage) (*contract.Principal, bool, error) {
	target, _, _ := strings.Cut(capability, ".")
	if target == p.App {
		return p, false, nil
	}
	if capability == notificationSendID {
		return p, false, nil
	}
	if e.d.Capabilities != nil {
		if kind, _, ok := e.d.Capabilities.CapabilityKind(capability); ok && kind == contract.KindQuery {
			if target == "platform" {
				return p, false, nil
			}
			cp := *p
			cp.Env = contract.EnvProd // 跨应用 query 读取对方正式版
			return &cp, false, nil
		}
	}
	if av, ok := e.d.Capabilities.(ArgsValidator); ok {
		if err := av.ValidateArgs(capability, raw); err != nil {
			return p, false, err
		}
	}
	kind := EffectCrossAppCall
	if target == "platform" {
		kind = EffectPlatformCall
	}
	err := e.intercept(ctx, nil, store.AppRef(p.App, p.Env), Effect{Kind: kind, Source: strings.TrimPrefix(p.ClientID, "workflow:"),
		Target: capability, Summary: map[string]any{"capability": capability}})
	return p, true, err
}

// notificationSendID 是测试环境中流程唯一可调用的平台 mutation（第 6.20.3 节）。
const notificationSendID = "platform.notification.send"

// TestTitlePrefix 是测试环境站内通知标题的前缀（第 6.20.4 节）。
const TestTitlePrefix = "【测试版】"

// TestTitle 返回带测试版前缀的标题（已带时原样返回）。
func TestTitle(title string) string {
	if strings.HasPrefix(title, TestTitlePrefix) {
		return title
	}
	return TestTitlePrefix + title
}

// withTestEnv 在通知链接中加 "env": "test"（前端据此指向 /t/<key>/…）；没有链接时原样返回。
func withTestEnv(link json.RawMessage) json.RawMessage {
	if len(link) == 0 || string(link) == "null" {
		return link
	}
	var m map[string]any
	if json.Unmarshal(link, &m) != nil || m == nil {
		return link
	}
	m["env"] = string(contract.EnvTest)
	b, err := json.Marshal(m)
	if err != nil {
		return link
	}
	return b
}

// interceptNotification 记录测试环境中未发送的邮件与渠道推送（只记收件人数与标题）。
func (e *Engine) interceptNotification(ctx context.Context, n Notification, recipients int, channels []NotifyChannel) error {
	if recipients > 0 {
		if err := e.intercept(ctx, nil, n.App, Effect{Kind: EffectEmail, Source: "notification", Target: fmt.Sprintf("%d 位收件人", recipients),
			Summary: map[string]any{"title": n.Title, "recipients": recipients}}); err != nil {
			return err
		}
	}
	for _, c := range channels {
		if len(c.Kinds) > 0 && !slices.Contains(c.Kinds, n.Kind) {
			continue
		}
		if err := e.intercept(ctx, nil, n.App, Effect{Kind: EffectChannel, Source: "notification", Target: c.Name,
			Summary: map[string]any{"title": n.Title, "channel": c.Type}}); err != nil {
			return err
		}
	}
	return nil
}
