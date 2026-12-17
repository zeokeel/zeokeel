package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr/worktime"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

func TestCalendarCache(t *testing.T) {
	loads := 0
	var fail error
	c := &calendarCache{load: func(ctx context.Context) (map[string]*worktime.Calendar, error) {
		loads++
		if fail != nil {
			return nil, fail
		}
		return map[string]*worktime.Calendar{"default": worktime.Default(time.UTC)}, nil
	}}
	ctx := context.Background()
	if cal, err := c.Calendar(ctx, "default"); err != nil || cal.Name != "default" {
		t.Fatalf("%v %v", cal, err)
	}
	if _, err := c.Calendar(ctx, "nope"); err == nil {
		t.Fatal("不存在的日历应出错")
	}
	if !c.CalendarExists("default") || c.CalendarExists("nope") || loads != 1 {
		t.Fatalf("应缓存：%d", loads)
	}
	// 只有 calendar 缓存失效事件使缓存失效
	c.event(store.Event{Type: store.EventCacheInvalidate, Cache: "federation"})
	_, _ = c.Calendar(ctx, "default")
	if loads != 1 {
		t.Fatal("其他缓存事件不应失效")
	}
	c.event(store.Event{Type: store.EventCacheInvalidate, Cache: "calendar", Key: "default"})
	_, _ = c.Calendar(ctx, "default")
	if loads != 2 {
		t.Fatal("calendar 事件后应重新读取")
	}
	// 读取失败：返回错误；校验时视为存在（不因数据库暂时不可用拒绝发布）
	c.invalidate()
	fail = errors.New("boom")
	if _, err := c.Calendar(ctx, "default"); err == nil {
		t.Fatal("应返回错误")
	}
	if !c.CalendarExists("whatever") {
		t.Fatal("读取失败时不拒绝")
	}
}

// 服务时限批量重算前刷新日历缓存（workflow.CalendarRefresher）：重新读取，读取失败时报错。
func TestCalendarCacheRefresh(t *testing.T) {
	loads := 0
	c := &calendarCache{load: func(ctx context.Context) (map[string]*worktime.Calendar, error) {
		loads++
		return map[string]*worktime.Calendar{"default": worktime.Default(time.UTC)}, nil
	}}
	var _ workflow.CalendarRefresher = c
	ctx := context.Background()
	_, _ = c.Calendar(ctx, "default")
	if err := c.Refresh(ctx); err != nil || loads != 2 {
		t.Fatalf("刷新应重新读取：%d %v", loads, err)
	}
	_, _ = c.Calendar(ctx, "default")
	if loads != 2 {
		t.Fatalf("刷新后应使用新缓存：%d", loads)
	}
}
