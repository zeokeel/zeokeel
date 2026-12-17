package orgsync_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

type memSchedule struct {
	targets  []orgsync.Target
	last     map[string]time.Time
	enqueued []uuid.UUID
	err      error
}

func (m *memSchedule) Targets(context.Context) ([]orgsync.Target, error) { return m.targets, m.err }
func (m *memSchedule) LastFire(_ context.Context, key string) (time.Time, bool, error) {
	t, ok := m.last[key]
	return t, ok, nil
}
func (m *memSchedule) SetLastFire(_ context.Context, key string, t time.Time) error {
	m.last[key] = t
	return nil
}
func (m *memSchedule) EnqueueSync(_ context.Context, id uuid.UUID) error {
	m.enqueued = append(m.enqueued, id)
	return nil
}

func TestScheduleKey(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	k1 := orgsync.ScheduleKey(idp, "0 2 * * *", sh)
	if k1[:len("idp:"+idp.String()+":")] != "idp:"+idp.String()+":" || len(k1) != len("idp:"+idp.String()+":")+8 {
		t.Fatal(k1)
	}
	if orgsync.ScheduleKey(idp, "0 3 * * *", sh) == k1 || orgsync.ScheduleKey(idp, "0 2 * * *", time.UTC) == k1 {
		t.Fatal("cron 或时区变化时键改变")
	}
}

func TestSchedulerTick(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	other := uuid.New()
	st := &memSchedule{last: map[string]time.Time{}, targets: []orgsync.Target{
		{IdPID: idp, Sync: platform.OrgSyncConfig{Provider: "wecom", Enabled: true}}, // 默认 0 2 * * *
		{IdPID: other, Sync: platform.OrgSyncConfig{Provider: "dingtalk", Enabled: true, Schedule: "*/30 * * * *"}},
	}}
	now := time.Date(2026, 12, 10, 17, 50, 0, 0, time.UTC) // 上海 01:50
	s := &orgsync.Scheduler{Store: st, Loc: sh, Now: func() time.Time { return now }}
	ctx := context.Background()
	n, err := s.Tick(ctx)
	if err != nil || n != 0 || len(st.last) != 2 {
		t.Fatalf("新键：记录当前时间、本次不触发：n=%d err=%v last=%v", n, err, st.last)
	}
	now = now.Add(5 * time.Minute) // 01:55
	if n, _ := s.Tick(ctx); n != 0 {
		t.Fatal("未到期")
	}
	now = time.Date(2026, 12, 10, 18, 0, 30, 0, time.UTC) // 02:00:30
	n, err = s.Tick(ctx)
	if err != nil || n != 2 || len(st.enqueued) != 2 {
		t.Fatalf("到期触发：n=%d %v", n, st.enqueued)
	}
	if n, _ := s.Tick(ctx); n != 0 {
		t.Fatal("同一计划时间不重复触发")
	}
	// 停机三小时：只补最近一次。
	now = now.Add(3 * time.Hour)
	st.enqueued = nil
	if n, _ := s.Tick(ctx); n != 1 || st.enqueued[0] != other {
		t.Fatalf("只补最近一次：%d %v", n, st.enqueued)
	}
}

func TestSchedulerSkipsInvalidAndDisabled(t *testing.T) {
	st := &memSchedule{last: map[string]time.Time{}, targets: []orgsync.Target{
		{IdPID: idp, Sync: platform.OrgSyncConfig{Enabled: false}},
		{IdPID: uuid.New(), Sync: platform.OrgSyncConfig{Enabled: true, Schedule: "bad cron"}},
	}}
	s := &orgsync.Scheduler{Store: st}
	if n, err := s.Tick(context.Background()); err != nil || n != 0 || len(st.last) != 0 {
		t.Fatalf("n=%d err=%v last=%v", n, err, st.last)
	}
	st.err = errors.New("boom")
	if _, err := s.Tick(context.Background()); err == nil {
		t.Fatal("读取目标失败应返回错误")
	}
}
