package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// calendarCache 是平台工作日历的进程内缓存（ADR-090）：实现 expr.Calendars（CEL 工作日函数、SLA 计时）
// 与 dsl.CalendarLookup（DSL 校验）。日历变更时 platform 发出 cache_invalidate（cache = calendar），重连后全部失效。
type calendarCache struct {
	load func(ctx context.Context) (map[string]*worktime.Calendar, error)

	mu     sync.Mutex
	cals   map[string]*worktime.Calendar
	loaded bool
}

func newCalendarCache(p *platform.Service, serverTZ string) *calendarCache {
	loc, err := time.LoadLocation(serverTZ)
	if err != nil {
		loc = time.UTC
	}
	return &calendarCache{load: func(ctx context.Context) (map[string]*worktime.Calendar, error) { return p.LoadCalendars(ctx, loc) }}
}

func (c *calendarCache) all(ctx context.Context) (map[string]*worktime.Calendar, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return c.cals, nil
	}
	m, err := c.load(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取工作日历: %w", err)
	}
	c.cals, c.loaded = m, true
	return m, nil
}

// Calendar 实现 expr.Calendars。
func (c *calendarCache) Calendar(ctx context.Context, name string) (*worktime.Calendar, error) {
	m, err := c.all(ctx)
	if err != nil {
		return nil, err
	}
	cal, ok := m[name]
	if !ok {
		return nil, fmt.Errorf("工作日历 %s 不存在", name)
	}
	return cal, nil
}

// CalendarExists 实现 dsl.CalendarLookup；读取失败时视为存在（不因数据库暂时不可用拒绝发布）。
func (c *calendarCache) CalendarExists(name string) bool {
	m, err := c.all(context.Background())
	if err != nil {
		return true
	}
	_, ok := m[name]
	return ok
}

// Refresh 实现 workflow.CalendarRefresher：丢弃缓存并立即重新读取（服务时限批量重算前，失效通知可能尚未到达本实例）。
func (c *calendarCache) Refresh(ctx context.Context) error {
	c.invalidate()
	_, err := c.all(ctx)
	return err
}

func (c *calendarCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cals, c.loaded = nil, false
}

// event 处理 zeokeel_events：日历缓存失效。
func (c *calendarCache) event(ev store.Event) {
	if c != nil && ev.Type == store.EventCacheInvalidate && ev.Cache == platform.CacheCalendar {
		c.invalidate()
	}
}

// slaFieldWriter 实现 workflow.SLAFieldWriter：按应用引用取当前数据模型后交给 data（注入边 workflow → data）。
type slaFieldWriter struct{ w *wiring }

func (s slaFieldWriter) SetSLAFields(ctx context.Context, app string, env contract.Env, object string, id uuid.UUID, values map[string]any) error {
	if s.w.data == nil {
		return contract.Errorf(contract.CodeUnavailable, "数据服务尚未就绪")
	}
	m, err := s.w.dataModel(ctx, store.AppRef(app, env))
	if err != nil {
		return err
	}
	return s.w.data.SetSLAFields(ctx, m, object, id, values)
}
