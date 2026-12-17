package testenv

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 示例数据（第 6.20.5 节）：<app>.testenv.seed 只入队任务 testenv.seed；任务处理器（规则生成器 internal/data/sample
// 经写入管道写入测试环境）由 cmd/zeokeel 注册，本包不 import data（第 3.3 节）。
const (
	// KindSeed 是示例数据任务；unique_key = testenv.seed:<key>，队列 default，env = prod（与其他 testenv.* 任务相同）。
	KindSeed = "testenv.seed"
	// MaxSeedPerObject 是 perObject 的上限。
	MaxSeedPerObject = 200
)

// SeedPayload 是 testenv.seed 任务的 payload（能力输入 {objects?, perObject?, runAutomations?} 加应用与调用者）。
type SeedPayload struct {
	App            string    `json:"app"`
	CreatedBy      uuid.UUID `json:"createdBy,omitempty"`
	Objects        []string  `json:"objects,omitempty"`
	PerObject      int       `json:"perObject,omitempty"`
	RunAutomations bool      `json:"runAutomations,omitempty"`
}

const seedIn = `{"type":"object","properties":{` +
	`"objects":{"type":"array","items":{"type":"string","pattern":"^[a-z][a-z0-9_]*$"},"uniqueItems":true,"maxItems":200,"description":"只为这些对象生成（缺省为全部对象）"},` +
	`"perObject":{"type":"integer","minimum":1,"maximum":200,"default":20,"description":"每个对象生成的记录数"},` +
	`"runAutomations":{"type":"boolean","default":false,"description":"为 true 时写入照常触发自动化流程与审批"},` +
	`"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}},"additionalProperties":false}`

// ParseSeedPayload 解码并校验 testenv.seed 任务参数。
func ParseSeedPayload(b []byte) (SeedPayload, error) {
	var p SeedPayload
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("解码示例数据任务参数: %w", err)
	}
	if err := store.ValidateAppKey(p.App); err != nil {
		return p, err
	}
	return p, nil
}

// EnqueueSeed 入队 testenv.seed（测试环境须已创建，否则 conflict）；排队或运行中时返回同一任务。
// 用作 Deps.Seed（reset {seed: true}，第 6.20.2 节）时 p 只需零值：使用默认参数。
func (m *Manager) EnqueueSeed(ctx context.Context, key string, actor uuid.UUID, p SeedPayload) (JobRef, error) {
	p.App, p.CreatedBy = key, actor
	if p.PerObject < 0 || p.PerObject > MaxSeedPerObject {
		return JobRef{}, contract.Errorf(contract.CodeInvalidInput, "perObject 应在 1–%d 之间", MaxSeedPerObject)
	}
	return m.enqueueExisting(ctx, key, func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		return enqueueSeed(ctx, tx, p)
	})
}

func enqueueSeed(ctx context.Context, q store.DBTX, p SeedPayload) (uuid.UUID, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return uuid.Nil, err
	}
	var by *uuid.UUID
	if p.CreatedBy != uuid.Nil {
		by = &p.CreatedBy
	}
	var id uuid.UUID
	err = q.QueryRow(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, 'default', $2, $3, $4, now(), 'queued', $5, $6, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO UPDATE SET unique_key = EXCLUDED.unique_key
RETURNING id`, uuid.Must(uuid.NewV7()), KindSeed, p.App, b, KindSeed+":"+p.App, by).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队 %s: %w", KindSeed, err)
	}
	return id, store.Notify(ctx, q, store.ChannelJobs, "default")
}

// seedSpec 返回 <app>.testenv.seed（第 6.20.9 节：job，low，不确认）。
func (m *Manager) seedSpec(key string, spec specFunc, actor func(*contract.Call) uuid.UUID) contract.CapabilitySpec {
	return spec("seed", "生成示例数据", "按对象结构在测试环境中生成示例数据（后台任务；应用来自模板时优先写入模板自带的示例数据）。"+
		"只写入测试版；默认每个对象 20 条，不触发自动化流程与审批。结果统计每个对象新建与跳过的条数。",
		contract.KindJob, contract.RiskLow, seedIn, jobOut, func(ctx context.Context, c *contract.Call) (any, error) {
			var p SeedPayload
			if len(c.Args) > 0 {
				var in struct {
					Objects        []string `json:"objects"`
					PerObject      *int     `json:"perObject"`
					RunAutomations bool     `json:"runAutomations"`
				}
				if err := json.Unmarshal(c.Args, &in); err != nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效: %v", err)
				}
				if in.PerObject != nil && (*in.PerObject < 1 || *in.PerObject > MaxSeedPerObject) {
					return nil, contract.Errorf(contract.CodeInvalidInput, "perObject 应在 1–%d 之间", MaxSeedPerObject)
				}
				p.Objects, p.RunAutomations = in.Objects, in.RunAutomations
				if in.PerObject != nil {
					p.PerObject = *in.PerObject
				}
			}
			return m.EnqueueSeed(ctx, key, actor(c), p)
		})
}
