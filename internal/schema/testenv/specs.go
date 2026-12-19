package testenv

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
)

// JobRef 是 job 类能力的输出 {jobId, status}。
type JobRef struct {
	JobID  uuid.UUID `json:"jobId"`
	Status string    `json:"status"`
}

const (
	jobOut   = `{"type":"object","properties":{"jobId":{"type":"string","format":"uuid"},"status":{"type":"string","enum":["queued"]}},"required":["jobId","status"]}`
	emptyIn  = `{"type":"object","properties":{},"additionalProperties":false}`
	jobIn    = `{"type":"object","properties":{"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}},"additionalProperties":false}`
	getOut   = `{"type":"object","properties":{"status":{"type":"string","enum":["none","provisioning","ready","syncing","blocked","failed","deleting"]},"versionNo":{"type":"integer"},"contentHash":{"type":"string"},"draftHash":{"type":"string"},"inSync":{"type":"boolean"},"lastSyncAt":{"type":"string","format":"date-time"},"lastError":{"type":"string"},"blockedBy":{"type":"array","items":{"type":"object","properties":{"object":{"type":"string"},"field":{"type":"string"},"reason":{"type":"string"}},"required":["reason"]}},"members":{"type":"integer"},"usage":{"type":"object","properties":{"mutations7d":{"type":"integer"}}},"records":{"type":"object","additionalProperties":{"type":"integer"}},"interceptedEffects":{"type":"integer"},"loadError":{"type":"string"},"capabilityErrors":{"type":"array","items":{"type":"object","properties":{"capability":{"type":"string"},"reason":{"type":"string"}},"required":["capability","reason"]}}},"required":["status","inSync","members","usage","records","interceptedEffects"]}`
	resetIn  = `{"type":"object","properties":{"seed":{"type":"boolean","default":false},"keepMembers":{"type":"boolean","default":true},"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}},"additionalProperties":false}`
	effectIn = `{"type":"object","properties":{"kind":{"type":"string","enum":["webhook","http","mcp","email","channel","cross_app_call","platform_call"]},"limit":{"type":"integer","minimum":1,"maximum":200,"default":50},"cursor":{"type":"string","maxLength":500}},"additionalProperties":false}`
	effOut   = `{"type":"object","properties":{"items":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"at":{"type":"string","format":"date-time"},"kind":{"type":"string"},"source":{"type":"string"},"target":{"type":"string"},"summary":{"type":"object"},"recordIds":{"type":"array","items":{"type":"string","format":"uuid"}},"flowInstanceId":{"type":"string","format":"uuid"}}}},"hasMore":{"type":"boolean"},"nextCursor":{"type":"string"}},"required":["items","hasMore"]}`
)

// Specs 返回应用 key 的测试环境能力（第 6.20.9 节）：只在正式版注册，需要应用管理员与 app:<key>:admin scope。
func (m *Manager) Specs(key string) []contract.CapabilitySpec {
	auth := func(ctx context.Context, p *contract.Principal, args json.RawMessage) error {
		if m.d.Schema == nil {
			return contract.Errorf(contract.CodeForbidden, "需要应用管理员")
		}
		return m.d.Schema.AdminAuthorizer(key)(ctx, p, args)
	}
	var spec specFunc = func(id, title, desc string, kind contract.Kind, risk contract.Risk, in, out string, h func(ctx context.Context, c *contract.Call) (any, error)) contract.CapabilitySpec {
		s := contract.CapabilitySpec{
			ID: key + ".testenv." + id, Scope: contract.ScopeApp, App: key, Kind: kind, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: json.RawMessage(in), Output: json.RawMessage(out),
			Risk: risk, Confirm: contract.ConfirmNone, Scopes: []string{"app:" + key + ":admin"}, Authorize: auth,
			Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
			Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
				v, err := h(ctx, c)
				if err != nil {
					return nil, err
				}
				return &contract.Result{Value: v}, nil
			},
		}
		if kind == contract.KindQuery {
			s.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
		} else {
			s.Idempotent = true // 任务以 unique_key 去重：重复调用返回已排队或运行中的同一任务
		}
		s.Examples = []contract.Example{{Title: title, Input: json.RawMessage(`{}`)}}
		return s
	}
	actor := func(c *contract.Call) uuid.UUID {
		if c.Principal == nil {
			return uuid.Nil
		}
		return c.Principal.UserID
	}
	get := spec("get", "测试版状态", "返回测试环境的状态、运行的版本、是否已同步到当前草稿、成员数、试用情况、各对象记录数与被拦截的外部副作用数；测试版能力注册有问题时另有 loadError 与 capabilityErrors（被丢弃的能力及原因）。",
		contract.KindQuery, contract.RiskLow, emptyIn, getOut, func(ctx context.Context, c *contract.Call) (any, error) {
			return m.Get(ctx, key)
		})
	sync := spec("sync", "同步测试版", "把当前草稿同步到测试环境（后台任务）；测试环境尚未创建时先创建。",
		contract.KindJob, contract.RiskLow, jobIn, jobOut, func(ctx context.Context, c *contract.Call) (any, error) {
			return m.enqueueSync(ctx, key, actor(c))
		})
	reset := spec("reset", "重置测试版", "删除并重新创建测试环境、同步当前草稿（测试数据全部丢弃）；keepMembers 默认保留成员，seed 为 true 时之后生成示例数据。用于同步受阻或失败时恢复。",
		contract.KindJob, contract.RiskMedium, resetIn, jobOut, func(ctx context.Context, c *contract.Call) (any, error) {
			o := ResetOptions{KeepMembers: true}
			if len(c.Args) > 0 {
				if err := json.Unmarshal(c.Args, &o); err != nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效: %v", err)
				}
			}
			return m.enqueueExisting(ctx, key, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
				return EnqueueReset(ctx, tx, key, actor(c), o)
			})
		})
	clear := spec("clear", "清空测试数据", "清空测试环境的全部业务数据、附件与流程、审批等运行数据，保留结构与成员（后台任务）。只影响测试版。",
		contract.KindJob, contract.RiskMedium, jobIn, jobOut, func(ctx context.Context, c *contract.Call) (any, error) {
			return m.enqueueExisting(ctx, key, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
				return EnqueueClear(ctx, tx, key, actor(c))
			})
		})
	effects := spec("effects", "被拦截的外部副作用", "列出测试环境中被拦截、未真正执行的 Webhook、外部调用、邮件与通知等，按时间降序。",
		contract.KindQuery, contract.RiskLow, effectIn, effOut, func(ctx context.Context, c *contract.Call) (any, error) {
			var q EffectsQuery
			if len(c.Args) > 0 {
				if err := json.Unmarshal(c.Args, &q); err != nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效: %v", err)
				}
			}
			return m.Effects(ctx, key, q)
		})
	return []contract.CapabilitySpec{get, sync, reset, clear, m.seedSpec(key, spec, actor), effects}
}

// specFunc 构造一个测试环境能力（Specs 内部使用）。
type specFunc func(id, title, desc string, kind contract.Kind, risk contract.Risk, in, out string,
	h func(ctx context.Context, c *contract.Call) (any, error)) contract.CapabilitySpec

// enqueueSync：测试环境不存在（none / failed 且未建成）时入队创建，否则立即入队同步。
func (m *Manager) enqueueSync(ctx context.Context, key string, actor uuid.UUID) (JobRef, error) {
	a, err := m.app(ctx, key)
	if err != nil {
		return JobRef{}, err
	}
	ok, err := m.exists(ctx, key)
	if err != nil {
		return JobRef{}, err
	}
	var id uuid.UUID
	err = m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if !ok || a.TestStatus == StatusNone {
			id, err = EnqueueProvision(ctx, tx, a.ID, key, actor)
			return err
		}
		id, err = enqueue(ctx, tx, schema.TestEnvSyncJobQueue, KindSync, KindSync+":"+key, Payload{App: key, CreatedBy: actor})
		return err
	})
	return JobRef{JobID: id, Status: "queued"}, err
}

func (m *Manager) enqueueExisting(ctx context.Context, key string, fn func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error)) (JobRef, error) {
	ok, err := m.exists(ctx, key)
	if err != nil {
		return JobRef{}, err
	}
	if !ok {
		return JobRef{}, errNotCreated()
	}
	var id uuid.UUID
	err = m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		id, err = fn(ctx, tx)
		return err
	})
	return JobRef{JobID: id, Status: "queued"}, err
}
