package platform

import "testing"

// platform.app.list / get 的 mcpStage（ADR-105）：正式版 Application.spec.mcp.stage，未设置时为 readonly；
// 快照未加载时不返回。控制台 "连接 AI 助手" 据此隐藏 off 的应用、标注只读 / 写入需确认 / 可写入。
func TestAppListMCPStage(t *testing.T) {
	info := &fakeAppInfo{stage: map[string]string{}}
	e := newTestEnv(t, func(d *Deps) { d.Apps = info })
	off := e.newAppWithSysTables(t)
	dflt := e.newAppWithSysTables(t)
	unloaded := e.newAppWithSysTables(t)
	info.stage[off] = "off"
	info.stage[dflt] = ""
	stages := map[string]any{}
	for _, it := range e.mustInvoke(t, e.admin, "platform.app.list", nil)["items"].([]any) {
		m := it.(map[string]any)
		stages[m["key"].(string)] = m["mcpStage"]
	}
	if stages[off] != "off" || stages[dflt] != "readonly" || stages[unloaded] != nil {
		t.Fatalf("mcpStage = %v", stages)
	}
	if g := e.mustInvoke(t, e.admin, "platform.app.get", map[string]any{"key": off}); g["mcpStage"] != "off" {
		t.Fatalf("get mcpStage = %v", g["mcpStage"])
	}
}
