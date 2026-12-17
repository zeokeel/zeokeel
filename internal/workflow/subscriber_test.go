package workflow

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// 第 11.3 节：模块登记的事件订阅者（如 search.index）与流程、Webhook 一同入队；zeokeelnoautomation 不影响它们。
func TestAddSubscriber(t *testing.T) {
	e := &Engine{prefix: "com.example.paas"}
	e.AddSubscriber(EventSubscriber{Name: "search.index", Queue: "default", Kind: "search.index",
		Match:   func(ev *CloudEvent) bool { return ev.Type == "com.example.paas.record.created" },
		Payload: func(app string, ev *CloudEvent) any { return map[string]string{"app": app, "subject": ev.Subject} }})
	id := uuid.New()
	ev := &CloudEvent{Type: "com.example.paas.record.created", Subject: "crm/customer",
		Extensions: map[string]any{"zeokeelnoautomation": true}}
	subs := e.subscribers("crm", id, ev, nil, true)
	if len(subs) != 1 {
		t.Fatalf("订阅者: %+v", subs)
	}
	j := subs[0].Job
	if subs[0].Name != "search.index" || j.Kind != "search.index" || j.Queue != "default" || j.AppKey != "crm" ||
		j.UniqueKey != id.String()+":search.index" {
		t.Fatalf("任务: %+v", j)
	}
	var p map[string]string
	if err := json.Unmarshal(j.Payload, &p); err != nil || p["app"] != "crm" || p["subject"] != "crm/customer" {
		t.Fatalf("载荷: %s", j.Payload)
	}
	if subs := e.subscribers("crm", id, &CloudEvent{Type: "com.example.paas.approval.requested"}, nil, false); len(subs) != 0 {
		t.Fatalf("不匹配的事件: %+v", subs)
	}
}
