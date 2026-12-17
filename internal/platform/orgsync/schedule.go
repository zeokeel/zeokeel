package orgsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/adhocore/gronx"
	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// Target 是一个启用且配置了组织同步的 IdP。
type Target struct {
	IdPID uuid.UUID
	Sync  platform.OrgSyncConfig
}

// ScheduleStore 是定时入口的存储（cmd/zeokeel 用 platform.idp、platform.schedule_state 与任务入队适配）。
type ScheduleStore interface {
	// Targets 返回 enabled = true 且 sync 非空的 IdP。
	Targets(ctx context.Context) ([]Target, error)
	LastFire(ctx context.Context, key string) (time.Time, bool, error)
	SetLastFire(ctx context.Context, key string, t time.Time) error
	// EnqueueSync 入队 idp.sync 任务（unique_key = idp.sync:<IdP ID>，与 platform.idp.sync 相同；已有排队或执行中的不重复）。
	EnqueueSync(ctx context.Context, idpID uuid.UUID) error
}

// Scheduler 是组织同步的定时入口（第 9.4.3 节）：由平台内置定时任务 org_sync 每分钟调用 Tick。
type Scheduler struct {
	Store ScheduleStore
	Loc   *time.Location   // server.timezone；nil 时为 UTC
	Now   func() time.Time // 默认 time.Now
}

// ScheduleKey 返回 platform.schedule_state 中的键 idp:<IdP ID>:<hex(sha256(<cron> " " <时区>)) 前 8 位>。
func ScheduleKey(idpID uuid.UUID, cron string, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	sum := sha256.Sum256([]byte(cron + " " + loc.String()))
	return "idp:" + idpID.String() + ":" + hex.EncodeToString(sum[:])[:8]
}

// Tick 为到期的 IdP 入队同步任务，返回入队数。新键记录当前时间、本次不触发；停机期间错过的只补最近一次。
// schedule 无效的 IdP 跳过（保存时已校验）。
func (s *Scheduler) Tick(ctx context.Context) (int, error) {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	loc := s.Loc
	if loc == nil {
		loc = time.UTC
	}
	ts, err := s.Store.Targets(ctx)
	if err != nil {
		return 0, fmt.Errorf("读取组织同步配置: %w", err)
	}
	fired := 0
	for _, t := range ts {
		if !t.Sync.Enabled {
			continue
		}
		cron := t.Sync.Schedule
		if cron == "" {
			cron = platform.DefaultSyncSchedule
		}
		if !gronx.IsValid(cron) {
			continue
		}
		key := ScheduleKey(t.IdPID, cron, loc)
		last, ok, err := s.Store.LastFire(ctx, key)
		if err != nil {
			return fired, err
		}
		if !ok {
			if err := s.Store.SetLastFire(ctx, key, now); err != nil {
				return fired, err
			}
			continue
		}
		prev, err := gronx.PrevTickBefore(cron, now.In(loc), true)
		if err != nil || !prev.After(last) {
			continue
		}
		if err := s.Store.EnqueueSync(ctx, t.IdPID); err != nil {
			return fired, fmt.Errorf("入队同步任务: %w", err)
		}
		if err := s.Store.SetLastFire(ctx, key, prev.UTC()); err != nil {
			return fired, err
		}
		fired++
	}
	return fired, nil
}
