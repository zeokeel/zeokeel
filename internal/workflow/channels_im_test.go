package workflow

import (
	"encoding/json"
	"os"
	"testing"
)

// 通知链接 → 站点地址：与前端 notificationPath 共用 test/fixtures/notification_links.json（ADR-084 第 4 条）。
func TestNotificationURLSharedCases(t *testing.T) {
	b, err := os.ReadFile("../../test/fixtures/notification_links.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Link json.RawMessage `json:"link"`
			Path *string         `json:"path"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 {
		t.Fatal("没有用例")
	}
	for _, c := range f.Cases {
		got := NotificationURL("https://paas.example.com/", c.Link)
		want := "https://paas.example.com/me/notifications"
		if c.Path != nil {
			want = "https://paas.example.com" + *c.Path
		}
		if got != want {
			t.Errorf("%s: 得到 %q，期望 %q", c.Link, got, want)
		}
	}
}

func TestIMKindsFilter(t *testing.T) {
	tg := IMTarget{Kinds: []string{NotifyApproval}}
	if !tg.wants(NotifyApproval) || tg.wants(NotifySystem) {
		t.Fatal("按类别过滤")
	}
}
