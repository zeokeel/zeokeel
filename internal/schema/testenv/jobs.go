package testenv

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 测试环境任务（第 6.20.2 节）。任务行 app_key = 应用 key，env = prod（正式版侧的生命周期任务）。
const (
	KindProvision = "testenv.provision" // unique_key = testenv.provision:<应用 ID>
	KindSync      = schema.TestEnvSyncJobKind
	KindReset     = "testenv.reset" // unique_key = testenv.reset:<key>
	KindClear     = "testenv.clear" // unique_key = testenv.clear:<key>
	// QueueMaintenance 是创建、重置、清空的队列；同步在 default 队列（schema.TestEnvSyncJobQueue）。
	QueueMaintenance = "maintenance"
)

// Payload 是 testenv.* 任务的 payload。
type Payload = schema.TestEnvJobPayload

// ParsePayload 解码并校验任务参数。
func ParsePayload(b []byte) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("解码测试环境任务参数: %w", err)
	}
	if err := store.ValidateAppKey(p.App); err != nil {
		return p, err
	}
	return p, nil
}

func enqueue(ctx context.Context, q store.DBTX, queue, kind, uniqueKey string, p Payload) (uuid.UUID, error) {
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
VALUES ($1, $2, $3, $4, $5, now(), 'queued', $6, $7, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO UPDATE SET unique_key = EXCLUDED.unique_key
RETURNING id`, uuid.Must(uuid.NewV7()), queue, kind, p.App, b, uniqueKey, by).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队 %s: %w", kind, err)
	}
	return id, store.Notify(ctx, q, store.ChannelJobs, queue)
}

// EnqueueProvision 在调用方事务（zeokeel_platform_rw）中入队 testenv.provision，并把 test_env_status 置为 provisioning
// （只从 none / failed 转换）。重复调用返回已排队或运行中的同一任务。
func EnqueueProvision(ctx context.Context, q store.DBTX, appID uuid.UUID, key string, createdBy uuid.UUID) (uuid.UUID, error) {
	id, err := enqueue(ctx, q, QueueMaintenance, KindProvision, KindProvision+":"+appID.String(), Payload{App: key, CreatedBy: createdBy})
	if err != nil {
		return uuid.Nil, err
	}
	tag, err := q.Exec(ctx, `UPDATE platform.app SET test_env_status = 'provisioning' WHERE key = $1 AND test_env_status IN ('none', 'failed')`, key)
	if err != nil {
		return uuid.Nil, fmt.Errorf("更新测试环境状态: %w", err)
	}
	if tag.RowsAffected() > 0 {
		if err := store.NotifyEvent(ctx, q, store.Event{Type: store.EventAppStatus, App: key, Env: "test", Status: StatusProvisioning}); err != nil {
			return uuid.Nil, err
		}
	}
	return id, nil
}

// EnqueueReset 入队 testenv.reset。
func EnqueueReset(ctx context.Context, q store.DBTX, key string, createdBy uuid.UUID, o ResetOptions) (uuid.UUID, error) {
	return enqueue(ctx, q, QueueMaintenance, KindReset, KindReset+":"+key, Payload{App: key, CreatedBy: createdBy, Seed: o.Seed, KeepMembers: o.KeepMembers})
}

// EnqueueClear 入队 testenv.clear。
func EnqueueClear(ctx context.Context, q store.DBTX, key string, createdBy uuid.UUID) (uuid.UUID, error) {
	return enqueue(ctx, q, QueueMaintenance, KindClear, KindClear+":"+key, Payload{App: key, CreatedBy: createdBy})
}

// Start 实现 schema.Deps.StartTestEnv：在 app.provision 启用应用之后入队 testenv.provision（可重复调用）。
func (m *Manager) Start(ctx context.Context, key string, createdBy uuid.UUID) error {
	a, err := m.app(ctx, key)
	if err != nil {
		return err
	}
	if a.TestStatus != StatusNone && a.TestStatus != StatusFailed && a.TestStatus != StatusProvisioning {
		return nil // 已创建
	}
	return m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := EnqueueProvision(ctx, tx, a.ID, key, createdBy)
		return err
	})
}

// 任务处理器：返回写入 platform.job.result 的结果；错误时任务按第 11.1 节重试。cmd/zeokeel 包装为 queue.Handler。

// HandleProvision 处理 testenv.provision。
func (m *Manager) HandleProvision(ctx context.Context, payload []byte) (json.RawMessage, error) {
	p, err := ParsePayload(payload)
	if err != nil {
		return nil, err
	}
	return marshal(m.Provision(ctx, p.App, p.CreatedBy))
}

// HandleSync 处理 testenv.sync。
func (m *Manager) HandleSync(ctx context.Context, payload []byte) (json.RawMessage, error) {
	p, err := ParsePayload(payload)
	if err != nil {
		return nil, err
	}
	return marshal(m.Sync(ctx, p.App, p.CreatedBy))
}

// HandleReset 处理 testenv.reset。
func (m *Manager) HandleReset(ctx context.Context, payload []byte) (json.RawMessage, error) {
	p, err := ParsePayload(payload)
	if err != nil {
		return nil, err
	}
	return marshal(m.Reset(ctx, p.App, p.CreatedBy, ResetOptions{Seed: p.Seed, KeepMembers: p.KeepMembers}))
}

// HandleClear 处理 testenv.clear。
func (m *Manager) HandleClear(ctx context.Context, payload []byte) (json.RawMessage, error) {
	p, err := ParsePayload(payload)
	if err != nil {
		return nil, err
	}
	return marshal(m.Clear(ctx, p.App, p.CreatedBy))
}

func marshal[T any](v T, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
