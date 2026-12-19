package browser

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// auth_ok 带助理名（标签组标题、页内横幅用，品牌单一来源）与平台支持的特性（ADR-475）。
func TestAuthOKCarriesAssistantNameAndFeatures(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info := env.startSession("")
	ext := env.dial(info.SessionID)
	ok := ext.auth(info.Token)
	if ok["assistantName"] != brand.AssistantName {
		t.Fatalf("auth_ok.assistantName = %v，应为 %q", ok["assistantName"], brand.AssistantName)
	}
	feats, _ := ok["features"].([]any)
	has := false
	for _, f := range feats {
		has = has || f == FeatureUserStop
	}
	if !has {
		t.Fatalf("auth_ok.features 应含 %q: %v", FeatureUserStop, ok["features"])
	}
}

// 员工叫停（第 21.10.5 节，ADR-475）：插件发 user_stop 后，正在用浏览器的任务之后的浏览器动作一律 user_stopped，
// 不再下发到插件；其他任务（例如员工新发的对话）不受影响；活动时间线记录叫停。
func TestUserStopBlocksStoppedTask(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	ctx := context.Background()
	base := PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-a", TabID: testTabID, ExpectedOrigin: testOrigin,
		Action: "wait", Args: json.RawMessage(`{"for":"text","text":"完成"}`)}
	running := startPageAction(t, env.bridge, base)
	m := ext.expectType("pageAction", 2*time.Second)
	ext.send(map[string]any{"type": "user_stop", "reason": "banner", "tabId": testTabID, "at": time.Now().UnixMilli()})
	ext.send(map[string]any{"type": "error", "requestId": m["requestId"], "code": CodeUserStopped, "message": "员工点了「停止」", "tabId": testTabID})
	if _, err := running.wait(t); !IsCode(err, CodeUserStopped) {
		t.Fatalf("进行中的动作应以 user_stopped 结束: %v", err)
	}
	waitFor(t, 2*time.Second, "记录叫停", func() bool {
		env.bridge.mu.Lock()
		defer env.bridge.mu.Unlock()
		_, ok := env.bridge.sessions[info.SessionID].stopped["task-a"]
		return ok
	})
	if _, err := env.bridge.PageAction(ctx, base); !IsCode(err, CodeUserStopped) {
		t.Fatalf("被叫停的任务再次操作应 user_stopped: %v", err)
	}
	if _, err := env.bridge.OpenTab(ctx, OpenTabRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-a", URL: testPageURL}); !IsCode(err, CodeUserStopped) {
		t.Fatalf("被叫停的任务打开网页应 user_stopped: %v", err)
	}
	if _, err := env.bridge.Evaluate(ctx, EvaluateRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-a", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: "return 1"}); !IsCode(err, CodeUserStopped) {
		t.Fatalf("被叫停的任务执行脚本应 user_stopped: %v", err)
	}
	other := base
	other.TaskID = "task-b"
	next := startPageAction(t, env.bridge, other)
	m = ext.expectType("pageAction", 2*time.Second)
	ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "wait", "tabId": testTabID, "url": testPageURL, "data": map[string]any{}})
	if _, err := next.wait(t); err != nil {
		t.Fatalf("其他任务不受影响: %v", err)
	}
	page := env.bridge.activity.query(ActivityFilter{UserID: env.user, Limit: 20})
	found := false
	for _, a := range page.Items {
		found = found || (a.Action == "user_stop" && a.TaskID == "task-a")
	}
	if !found {
		t.Fatalf("活动时间线应记录 user_stop: %+v", page.Items)
	}
}

// 没有进行中的动作时叫停（弹窗「停止助理」）：最近一次使用浏览器的任务被叫停。
func TestUserStopWithoutRunningActionStopsLastTask(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	base := PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-c", TabID: testTabID, ExpectedOrigin: testOrigin, Action: "read"}
	call := startPageAction(t, env.bridge, base)
	m := ext.expectType("pageAction", 2*time.Second)
	ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "read", "tabId": testTabID, "url": testPageURL, "data": map[string]any{}})
	if _, err := call.wait(t); err != nil {
		t.Fatal(err)
	}
	ext.send(map[string]any{"type": "user_stop", "reason": "popup"})
	waitFor(t, 2*time.Second, "叫停最近的任务", func() bool {
		env.bridge.mu.Lock()
		defer env.bridge.mu.Unlock()
		_, ok := env.bridge.sessions[info.SessionID].stopped["task-c"]
		return ok
	})
	if _, err := env.bridge.PageAction(context.Background(), base); !IsCode(err, CodeUserStopped) {
		t.Fatalf("最近的任务应被叫停: %v", err)
	}
}
