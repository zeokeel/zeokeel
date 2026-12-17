package platform

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestNotificationPreferences(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("np"))
	p := principal(u)

	res := e.mustInvoke(t, p, "platform.notification.preferences.get", nil)
	got := map[string][]any{}
	for _, it := range res["items"].([]any) {
		m := it.(map[string]any)
		got[m["kind"].(string)] = m["channels"].([]any)
		if m["custom"] != false {
			t.Fatalf("未设置时 custom 应为 false: %v", m)
		}
	}
	if len(got) != 7 || len(got["agent_waiting"]) != 1 || got["agent_waiting"][0] != "im" || len(got["approval"]) != 1 || got["approval"][0] != "im" || len(got["automation"]) != 0 || got["sla"][0] != "im" || got["agent_task"] == nil {
		t.Fatalf("默认偏好: %v", got)
	}

	e.mustInvoke(t, p, "platform.notification.preferences.set", map[string]any{"items": []any{
		map[string]any{"kind": "approval", "channels": []string{"email", "im", "email"}},
		map[string]any{"kind": "mention", "channels": []string{}},
	}})
	res = e.mustInvoke(t, p, "platform.notification.preferences.get", nil)
	for _, it := range res["items"].([]any) {
		m := it.(map[string]any)
		switch m["kind"] {
		case "approval":
			if len(m["channels"].([]any)) != 2 || m["custom"] != true {
				t.Fatalf("approval: %v", m)
			}
		case "mention":
			if len(m["channels"].([]any)) != 0 || m["custom"] != true {
				t.Fatalf("mention: %v", m)
			}
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notify_pref WHERE user_id = $1`, u); n != 2 {
		t.Fatalf("偏好行数 = %d", n)
	}
	_, err := e.invoke(t, p, "platform.notification.preferences.set", map[string]any{"items": []any{
		map[string]any{"kind": "approval", "channels": []string{"sms"}},
	}})
	if err == nil {
		t.Fatal("未知渠道应被拒绝")
	}
}

func TestNotificationCountFilterMarkAll(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("nc"))
	p := principal(u)
	at := time.Now().Add(-time.Hour)
	seed := func(kind, app string, read bool) uuid.UUID {
		id := uuid.Must(uuid.NewV7())
		var readAt *time.Time
		if read {
			readAt = &at
		}
		e.exec(t, `INSERT INTO platform.notification (id, user_id, app_key, kind, title, read_at, created_at) VALUES ($1, $2, NULLIF($3, ''), $4, 'x', $5, $6)`,
			id, u, app, kind, readAt, at)
		at = at.Add(time.Minute)
		return id
	}
	seed("approval", "crm", false)
	seed("approval", "oa", false)
	seed("mention", "crm", false)
	seed("system", "", true)
	seed("sla", "crm", false)

	res := e.mustInvoke(t, p, "platform.notification.count", nil)
	by := res["byKind"].(map[string]any)
	if res["unread"] != float64(4) || by["approval"] != float64(2) || by["mention"] != float64(1) || by["sla"] != float64(1) || by["system"] != nil {
		t.Fatalf("count: %v", res)
	}
	if r := e.mustInvoke(t, p, "platform.notification.count", map[string]any{"kind": "approval"}); r["unread"] != float64(2) {
		t.Fatalf("按类别计数: %v", r)
	}
	if items := e.mustInvoke(t, p, "platform.notification.list", map[string]any{"kind": "approval", "app": "crm"})["items"].([]any); len(items) != 1 {
		t.Fatalf("按类别与应用筛选: %v", items)
	}
	if items := e.mustInvoke(t, p, "platform.notification.list", map[string]any{"unread": true})["items"].([]any); len(items) != 4 {
		t.Fatalf("unread 筛选: %v", items)
	}
	r := e.mustInvoke(t, p, "platform.notification.mark_all_read", map[string]any{"kind": "approval", "app": "oa"})
	if r["updated"] != float64(1) {
		t.Fatalf("mark_all_read(kind, app): %v", r)
	}
	r = e.mustInvoke(t, p, "platform.notification.mark_all_read", map[string]any{})
	if r["updated"] != float64(3) {
		t.Fatalf("mark_all_read: %v", r)
	}
	if res := e.mustInvoke(t, p, "platform.notification.count", nil); res["unread"] != float64(0) {
		t.Fatalf("全部已读后: %v", res)
	}
	_ = contract.CodeForbidden
}
