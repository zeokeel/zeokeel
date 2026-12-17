package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEncodeEvent(t *testing.T) {
	p, err := EncodeEvent(Event{Type: EventDSLPublished, App: "crm", Snapshot: 42})
	if err != nil {
		t.Fatal(err)
	}
	if p != `{"type":"dsl_published","app":"crm","snapshot":42}` {
		t.Fatalf("payload = %s", p)
	}
	p, _ = EncodeEvent(Event{Type: EventAuthRevoked, User: "u1"})
	if p != `{"type":"auth_revoked","user":"u1"}` {
		t.Fatalf("payload = %s", p)
	}
	p, _ = EncodeEvent(Event{Type: EventCacheInvalidate, Cache: "capability_catalog", Key: "k"})
	if p != `{"type":"cache_invalidate","cache":"capability_catalog","key":"k"}` {
		t.Fatalf("payload = %s", p)
	}
}

func TestEncodeEventRejectsUnknownType(t *testing.T) {
	if _, err := EncodeEvent(Event{Type: "foo"}); err == nil {
		t.Fatal("未登记的消息类型应拒绝（第 4.3 节是唯一定义）")
	}
}

func TestEncodeEventTruncatesOversize(t *testing.T) {
	big := strings.Repeat("x", 2000)
	p, err := EncodeEvent(Event{Type: EventCacheInvalidate, App: "crm", Cache: "c", Key: big})
	if err != nil {
		t.Fatal(err)
	}
	if len(p) > MaxNotifyPayload {
		t.Fatalf("payload 长度 %d 超过 1000", len(p))
	}
	var e Event
	_ = json.Unmarshal([]byte(p), &e)
	if e.Type != EventCacheInvalidate || e.App != "crm" || e.Key != "" {
		t.Fatalf("超长时只保留 type 与 app/user: %s", p)
	}
	p, _ = EncodeEvent(Event{Type: EventAuthRevoked, User: "u", Client: big})
	_ = json.Unmarshal([]byte(p), &e)
	if len(p) > MaxNotifyPayload || e.User != "u" {
		t.Fatalf("应保留 user: %s", p)
	}
}

func TestDecodeEvent(t *testing.T) {
	e, err := DecodeEvent(`{"type":"app_status","app":"crm","status":"deleting"}`)
	if err != nil || e.Type != EventAppStatus || e.Status != "deleting" {
		t.Fatalf("解码错误: %+v %v", e, err)
	}
	if _, err := DecodeEvent(`not json`); err == nil {
		t.Fatal("非 JSON 应报错")
	}
}

func TestChannels(t *testing.T) {
	if ChannelEvents != "zeokeel_events" || ChannelJobs != "zeokeel_jobs" || ChannelOutbox != "zeokeel_outbox" {
		t.Fatal("通道名与第 4.3 节不一致")
	}
	if err := checkPayload(ChannelJobs, strings.Repeat("q", 1001)); err == nil {
		t.Fatal("超过 1000 字节应拒绝")
	}
	if err := checkPayload("other", "x"); err == nil {
		t.Fatal("未登记通道应拒绝")
	}
}

// v2：事件带环境（第 3.9 节）；以应用引用 "<key>@test" 发送的事件编码为 app + env。
func TestEventEnv(t *testing.T) {
	p, err := EncodeEvent(Event{Type: EventSnapshotChanged, App: "crm@test", Snapshot: 3})
	if err != nil {
		t.Fatal(err)
	}
	if p != `{"type":"snapshot_changed","app":"crm","env":"test","snapshot":3}` {
		t.Fatalf("编码 = %s", p)
	}
	e, err := DecodeEvent(p)
	if err != nil {
		t.Fatal(err)
	}
	if e.App != "crm" || e.Env != "test" || e.Ref() != "crm@test" {
		t.Fatalf("解码 = %+v ref=%s", e, e.Ref())
	}
	p, _ = EncodeEvent(Event{Type: EventAppStatus, App: "crm", Status: "active"})
	if p != `{"type":"app_status","app":"crm","status":"active"}` {
		t.Fatalf("正式版事件不应带 env：%s", p)
	}
	if e, _ := DecodeEvent(p); e.Ref() != "crm" {
		t.Fatalf("正式版 ref = %s", e.Ref())
	}
	// 超长时保留 type、app 与 env
	long := Event{Type: EventRolesChanged, App: "crm@test", User: strings.Repeat("u", 1200)}
	p, _ = EncodeEvent(long)
	if p != `{"type":"roles_changed","app":"crm","env":"test"}` {
		t.Fatalf("超长截断 = %s", p)
	}
}
