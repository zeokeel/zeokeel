package browser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

type pageActionCall struct {
	ch chan pageActionOut
}

type pageActionOut struct {
	res PageActionResult
	err error
}

func startPageAction(t *testing.T, b *Bridge, req PageActionRequest) *pageActionCall {
	t.Helper()
	c := &pageActionCall{ch: make(chan pageActionOut, 1)}
	run.Go(context.Background(), "test-page-action", func(ctx context.Context) error {
		res, err := b.PageAction(ctx, req)
		c.ch <- pageActionOut{res, err}
		return nil
	}, nil)
	return c
}

func (c *pageActionCall) wait(t *testing.T) (PageActionResult, error) {
	t.Helper()
	select {
	case out := <-c.ch:
		return out.res, out.err
	case <-time.After(5 * time.Second):
		t.Fatal("等待页面动作结果超时")
	}
	return PageActionResult{}, nil
}

// 只读动作（第 21.10.2 节，ADR-471）：下发 pageAction，结果原样带回；不登记保护记录、不带 digest。
func TestPageActionReadOnly(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	call := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-1",
		TabID: testTabID, ExpectedOrigin: testOrigin + "/", Action: "read", Args: json.RawMessage(`{"mode":"outline"}`)})
	m := ext.expectType("pageAction", 2*time.Second)
	if m["action"] != "read" || m["tabId"] != float64(testTabID) || m["expectedOrigin"] != testOrigin || m["digest"] != nil {
		t.Fatalf("pageAction 帧错误: %v", m)
	}
	if args, _ := m["args"].(map[string]any); args["mode"] != "outline" {
		t.Fatalf("args 应原样下发: %v", m["args"])
	}
	ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "read", "tabId": testTabID,
		"url": testPageURL, "title": "CRM", "durationMs": 12, "data": map[string]any{"elements": []any{map[string]any{"ref": "e1", "role": "button", "name": "提交"}}}})
	res, err := call.wait(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != testPageURL || res.Title != "CRM" || !strings.Contains(string(res.Data), `"e1"`) || res.DurationMS != 12 {
		t.Fatalf("结果: %+v %s", res, res.Data)
	}
	env.bridge.mu.Lock()
	_, guarded := env.bridge.sessions[info.SessionID].guards[testTabID]
	_, busy := env.bridge.sessions[info.SessionID].tabBusy[testTabID]
	env.bridge.mu.Unlock()
	if guarded || busy {
		t.Fatalf("只读动作不应登记保护记录，结束后应释放标签页: guarded=%v busy=%v", guarded, busy)
	}
	page := env.bridge.activity.query(ActivityFilter{UserID: env.user, Limit: 10})
	found := false
	for _, a := range page.Items {
		found = found || a.Action == "page_read"
	}
	if !found {
		t.Fatalf("应记录活动 page_read: %+v", page.Items)
	}
}

// 写操作：平台计算动作摘要并登记保护记录；动作引发的提交请求按保护期规则逐次确认；动作写审计。
func TestPageActionWriteGuardsAndAudits(t *testing.T) {
	log := &confirmLog{}
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = allowDomainConfirmer(log, func(context.Context, ConfirmationRequest) (bool, error) { return true, nil })
	})
	info, ext := env.connect()
	call := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-2",
		TabID: testTabID, ExpectedOrigin: testOrigin, Action: "click", Args: json.RawMessage(`{"ref":"e3"}`), Purpose: "点击「提交」"})
	m := ext.expectType("pageAction", 2*time.Second)
	digest, _ := m["digest"].(string)
	if len(digest) != 64 {
		t.Fatalf("写操作应带 digest: %v", m)
	}
	ext.send(map[string]any{"type": "confirm_request", "approvalId": m["requestId"].(string) + "|F1", "requestId": m["requestId"], "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/save", "resourceType": "XHR", "scriptSha256": digest, "at": time.Now().UnixMilli()})
	cr := ext.expectType("confirm_result", 2*time.Second)
	if cr["allow"] != true {
		t.Fatalf("确认结果: %v", cr)
	}
	ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "click", "tabId": testTabID,
		"url": testPageURL, "title": "CRM", "data": map[string]any{"clicked": map[string]any{"ref": "e3"}, "confirmations": []any{map[string]any{"method": "POST", "allow": true}}}})
	if _, err := call.wait(t); err != nil {
		t.Fatal(err)
	}
	var net []ConfirmationRequest
	for _, r := range log.list() {
		if r.Kind == ConfirmNetworkRequest {
			net = append(net, r)
		}
	}
	if len(net) != 1 || net[0].Purpose != "点击「提交」" || net[0].TaskID != "task-2" || net[0].ScriptSHA256 != digest || !strings.Contains(net[0].Script, "click") {
		t.Fatalf("确认上下文: %+v", net)
	}
	env.audit.waitFor(t, 2*time.Second, func(rs []AuditRecord) bool {
		for _, r := range rs {
			if r.Action == "page_click" && r.Outcome == OutcomeOK && r.TaskID == "task-2" && r.ScriptSHA256 == digest && r.Origin == testOrigin {
				return true
			}
		}
		return false
	})
}

// 参数校验与并发：未知动作、非法来源、黑名单站点不下发；同一标签页同时只有一个动作；插件错误码原样带回。
func TestPageActionValidationBusyAndErrors(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	ctx := context.Background()
	base := PageActionRequest{UserID: env.user, SessionID: info.SessionID, TabID: testTabID, ExpectedOrigin: testOrigin, Action: "read"}
	bad := []PageActionRequest{base, base, base, base, base}
	bad[0].Action = "evaluate"
	bad[1].TabID = 0
	bad[2].ExpectedOrigin = "https://crm.example.com/path"
	bad[3].ExpectedOrigin = "https://x.bank.example"
	bad[4].Args = json.RawMessage(`[1]`)
	for i, r := range bad {
		if _, err := env.bridge.PageAction(ctx, r); err == nil {
			t.Fatalf("第 %d 个非法请求应被拒绝", i)
		}
	}
	if _, err := env.bridge.PageAction(ctx, PageActionRequest{UserID: env.other, SessionID: info.SessionID, TabID: testTabID, ExpectedOrigin: testOrigin, Action: "read"}); !IsCode(err, CodeForbidden) {
		t.Fatalf("他人不能使用会话: %v", err)
	}
	first := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TabID: testTabID, ExpectedOrigin: testOrigin,
		Action: "wait", Args: json.RawMessage(`{"for":"text","text":"完成","timeoutMs":1000}`)})
	m := ext.expectType("pageAction", 2*time.Second)
	if _, err := env.bridge.PageAction(ctx, base); !IsCode(err, CodeTabBusy) {
		t.Fatalf("同一标签页并发应 tab_busy: %v", err)
	}
	ext.send(map[string]any{"type": "error", "requestId": m["requestId"], "code": "timeout", "message": "等待超时", "tabId": testTabID})
	if _, err := first.wait(t); !IsCode(err, CodeTimeout) {
		t.Fatalf("插件错误码应原样带回: %v", err)
	}
	// 释放后可再次执行。
	again := startPageAction(t, env.bridge, base)
	m = ext.expectType("pageAction", 2*time.Second)
	ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "read", "tabId": testTabID, "url": testPageURL, "data": map[string]any{}})
	if _, err := again.wait(t); err != nil {
		t.Fatal(err)
	}
}

// ADR-499：平台已放弃（超时 / 取消）的请求，插件晚到的结果与错误直接丢弃，不算协议违规、不吊销会话。
func TestPageActionLateReplyAfterGiveUp(t *testing.T) {
	env := newBridgeEnv(t, nil)
	info, ext := env.connect()
	for _, late := range []string{"pageActionResult", "error"} {
		ctx, cancel := context.WithCancel(context.Background())
		c := &pageActionCall{ch: make(chan pageActionOut, 1)}
		run.Go(context.Background(), "test-page-action-cancel", func(context.Context) error {
			res, err := env.bridge.PageAction(ctx, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-1",
				TabID: testTabID, ExpectedOrigin: testOrigin + "/", Action: "read", Args: json.RawMessage(`{}`)})
			c.ch <- pageActionOut{res, err}
			return nil
		}, nil)
		m := ext.expectType("pageAction", 2*time.Second)
		cancel()
		if _, err := c.wait(t); err == nil {
			t.Fatal("取消后应返回错误")
		}
		if late == "error" {
			ext.send(map[string]any{"type": "error", "requestId": m["requestId"], "code": "timeout", "message": "页面没有响应", "tabId": testTabID})
		} else {
			ext.send(map[string]any{"type": "pageActionResult", "requestId": m["requestId"], "ok": true, "action": "read", "tabId": testTabID,
				"url": testPageURL, "title": "CRM", "data": map[string]any{}})
		}
		// 会话仍在：下一次动作照常完成
		next := startPageAction(t, env.bridge, PageActionRequest{UserID: env.user, SessionID: info.SessionID, TaskID: "task-1",
			TabID: testTabID, ExpectedOrigin: testOrigin + "/", Action: "read", Args: json.RawMessage(`{}`)})
		m2 := ext.expectType("pageAction", 2*time.Second)
		ext.send(map[string]any{"type": "pageActionResult", "requestId": m2["requestId"], "ok": true, "action": "read", "tabId": testTabID,
			"url": testPageURL, "title": "CRM", "data": map[string]any{}})
		if _, err := next.wait(t); err != nil {
			t.Fatalf("晚到的 %s 不应断开会话: %v", late, err)
		}
	}
}
