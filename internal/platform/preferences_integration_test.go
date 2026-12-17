package platform

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestUIPreferences(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("pref"))
	other := e.seedUser(t, uniq("pref"))
	p := principal(u)
	if g := e.mustInvoke(t, p, "platform.ui.preferences.get", nil); len(g["preferences"].(map[string]any)) != 0 {
		t.Fatalf("初始为空: %v", g)
	}
	e.mustInvoke(t, p, "platform.ui.preferences.set", map[string]any{"key": "theme", "value": "dark"})
	e.mustInvoke(t, p, "platform.ui.preferences.set", map[string]any{"key": "table.crm.opportunity.columns", "value": map[string]any{"amount": 120}})
	g := e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["preferences"].(map[string]any)
	if g["theme"] != "dark" || g["table.crm.opportunity.columns"] == nil {
		t.Fatalf("get: %v", g)
	}
	if o := e.mustInvoke(t, principal(other), "platform.ui.preferences.get", nil); len(o["preferences"].(map[string]any)) != 0 {
		t.Fatal("偏好只属于本人")
	}
	// value 为 null 删除该项
	e.mustInvoke(t, p, "platform.ui.preferences.set", map[string]any{"key": "theme", "value": nil})
	if g := e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["preferences"].(map[string]any); g["theme"] != nil {
		t.Fatalf("删除: %v", g)
	}
	_, err := e.invoke(t, p, "platform.ui.preferences.set", map[string]any{"key": "big", "value": strings.Repeat("x", 70000)})
	wantCode(t, err, contract.CodeValidationFailed)
	// 只在界面暴露
	mcp := *p
	mcp.Channel = contract.ChannelMCP
	_, err = e.invoke(t, &mcp, "platform.ui.preferences.get", nil)
	wantCode(t, err, contract.CodeNotFound)
	// 偏好不出现在平台设置中，也不能经 settings.update 写入
	s := e.mustInvoke(t, e.admin, "platform.settings.get", nil)["settings"].(map[string]any)
	for k := range s {
		if strings.HasPrefix(k, "ui.preferences") {
			t.Fatalf("设置中出现个人偏好: %s", k)
		}
	}
	_, err = e.invoke(t, e.admin, "platform.settings.update", map[string]any{"key": "ui.preferences.x", "value": 1})
	wantCode(t, err, contract.CodeValidationFailed)
}
