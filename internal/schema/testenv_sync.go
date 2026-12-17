package schema

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 测试环境同步任务（第 6.20.2 节）。处理器在 internal/schema/testenv；入队在这里，供 draft.save / draft.revert 与
// dsl.publish 在自己的事务中调用（schema 不 import testenv）。
const (
	TestEnvSyncJobKind  = "testenv.sync"
	TestEnvSyncJobQueue = "default"
	// DefaultTestEnvSyncDelay 是保存草稿后同步的去抖延迟：连续保存合并为一次同步。
	DefaultTestEnvSyncDelay = 2 * time.Second
)

// TestEnvJobPayload 是 testenv.* 任务的 payload。
type TestEnvJobPayload struct {
	App         string    `json:"app"`
	CreatedBy   uuid.UUID `json:"createdBy,omitempty"`
	Seed        bool      `json:"seed,omitempty"`
	KeepMembers bool      `json:"keepMembers,omitempty"`
}

// EnqueueTestEnvSync 在调用方事务中入队 testenv.sync（unique_key = testenv.sync:<key>，run_at = now() + delay；
// 已有 queued / running 的同步任务时被去重，即连续保存合并为一次同步）。q 可以是 zeokeel_app_<key>_rw 或
// zeokeel_platform_rw 的事务。testenv.* 任务本身是正式版侧的生命周期任务，env = prod。返回是否新入队。
func EnqueueTestEnvSync(ctx context.Context, q store.DBTX, key string, delay time.Duration, createdBy uuid.UUID) (bool, error) {
	if err := store.ValidateAppKey(key); err != nil {
		return false, err
	}
	p, err := json.Marshal(TestEnvJobPayload{App: key, CreatedBy: createdBy})
	if err != nil {
		return false, err
	}
	var by *uuid.UUID
	if createdBy != uuid.Nil {
		by = &createdBy
	}
	tag, err := q.Exec(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, run_at, status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, now() + $6::interval, 'queued', $7, $8, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued', 'running') DO NOTHING`,
		uuid.Must(uuid.NewV7()), TestEnvSyncJobQueue, TestEnvSyncJobKind, key, p, fmt.Sprintf("%d milliseconds", delay.Milliseconds()),
		TestEnvSyncJobKind+":"+key, by)
	if err != nil {
		return false, fmt.Errorf("入队测试环境同步: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	return true, store.Notify(ctx, q, store.ChannelJobs, TestEnvSyncJobQueue)
}

// enqueueTestSyncIfExists 在草稿保存成功（valid）的事务中为已创建测试环境的应用入队同步（去抖）。
// n 是正式版的名称；测试环境不存在（未创建或已删除）时什么也不做。返回是否有排队中的同步（新入队或已合并）。
func (s *Service) enqueueTestSyncIfExists(ctx context.Context, tx pgx.Tx, n store.AppNames, actor uuid.UUID) (bool, error) {
	if n.Env.IsTest() {
		return false, nil
	}
	tn, err := store.AppNamesForEnv(n.Key, "test")
	if err != nil {
		return false, err
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT to_regnamespace($1) IS NOT NULL`, tn.SysSchema).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查测试环境: %w", err)
	}
	if !ok {
		return false, nil
	}
	delay := s.d.TestEnvSyncDelay
	if delay == 0 {
		delay = DefaultTestEnvSyncDelay
	}
	if _, err := EnqueueTestEnvSync(ctx, tx, n.Key, delay, actor); err != nil {
		return false, err
	}
	return true, nil
}

// AdminAuthorizer 返回要求应用管理员的 Authorize（与 dsl.*、migration.* 相同，第 8.11 节），供 testenv 能力使用。
func (s *Service) AdminAuthorizer(key string) func(ctx context.Context, p *contract.Principal, args json.RawMessage) error {
	return s.authorize(key)
}
