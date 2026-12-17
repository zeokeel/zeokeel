package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 浏览器连接多实例共享（ADR-294）：连接码、在线状态、待确认与动作中继都在平台库。
func TestBrowserSharedStore(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("bs"))
	other := e.seedUser(t, uniq("bs"))
	now := time.Now()

	// 连接码：同一用户只保留最新；兑换即删；关闭时清空。
	h1, h2 := [32]byte{1}, [32]byte{2}
	if err := e.svc.SaveBrowserPairing(ctx, h1, u, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SaveBrowserPairing(ctx, h2, u, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.TakeBrowserPairing(ctx, h1); err != ErrBrowserPairingNotFound {
		t.Fatalf("旧码应作废: %v", err)
	}
	got, exp, err := e.svc.TakeBrowserPairing(ctx, h2)
	if err != nil || got != u || exp.Before(now) {
		t.Fatalf("兑换: %v %v %v", got, exp, err)
	}
	if _, _, err := e.svc.TakeBrowserPairing(ctx, h2); err != ErrBrowserPairingNotFound {
		t.Fatal("一次性")
	}
	_ = e.svc.SaveBrowserPairing(ctx, h1, other, now.Add(time.Minute))
	if err := e.svc.ClearBrowserPairings(ctx); err != nil || e.count(t, `SELECT count(*) FROM platform.browser_pairing`) != 0 {
		t.Fatalf("清空: %v", err)
	}

	// 在线状态：按实例整体替换；超过 90 秒未刷新视为离线。
	dev := uuid.Must(uuid.NewV7())
	if err := e.svc.SyncBrowserPresence(ctx, "inst-a", []BrowserConnection{
		{SessionID: "sa1", UserID: u, DeviceID: dev, DeviceName: "Chrome · Windows", Browser: "chrome", ExtVersion: "0.2.0", ConnectedAt: now.Add(-time.Minute)},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SyncBrowserPresence(ctx, "inst-b", []BrowserConnection{
		{SessionID: "sb1", UserID: u, DeviceName: "Edge", Browser: "edge", ConnectedAt: now},
		{SessionID: "sb2", UserID: other, DeviceName: "Chrome", Browser: "chrome", ConnectedAt: now},
	}, now); err != nil {
		t.Fatal(err)
	}
	cs, err := e.svc.BrowserPresence(ctx, u)
	if err != nil || len(cs) != 2 || cs[0].SessionID != "sb1" || cs[1].DeviceID != dev || cs[1].Instance != "inst-a" {
		t.Fatalf("在线连接（新连接在前、带实例）: %+v %v", cs, err)
	}
	if all, _ := e.svc.BrowserPresence(ctx, uuid.Nil); len(all) != 3 {
		t.Fatalf("全员: %+v", all)
	}
	_ = e.svc.SyncBrowserPresence(ctx, "inst-b", nil, now)
	if cs, _ := e.svc.BrowserPresence(ctx, u); len(cs) != 1 {
		t.Fatalf("实例断开后整体替换: %+v", cs)
	}
	e.exec(t, `UPDATE platform.browser_presence SET heartbeat_at = now() - interval '2 minutes'`)
	if cs, _ := e.svc.BrowserPresence(ctx, u); len(cs) != 0 {
		t.Fatalf("心跳超时视为离线: %+v", cs)
	}

	// 待确认：写入、只列本人未过期、决定一次、过期不可决定。
	det := json.RawMessage(`{"origin":"https://crm.example.com"}`)
	if err := e.svc.InsertBrowserConfirmation(ctx, "c1", u, "network_request", det, now, now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	_ = e.svc.InsertBrowserConfirmation(ctx, "c2", u, "network_request", det, now, now.Add(-time.Second))
	list, err := e.svc.PendingBrowserConfirmations(ctx, u)
	if err != nil || len(list) != 1 || list[0].ID != "c1" || string(list[0].Detail) != `{"origin": "https://crm.example.com"}` {
		t.Fatalf("待确认: %+v %v", list, err)
	}
	if l2, _ := e.svc.PendingBrowserConfirmations(ctx, other); len(l2) != 0 {
		t.Fatal("他人不可见")
	}
	if st, ok, _ := e.svc.DecideSharedBrowserConfirmation(ctx, other, "c1", true); ok {
		t.Fatalf("他人决定按不存在: %v", st)
	}
	if st, ok, err := e.svc.DecideSharedBrowserConfirmation(ctx, u, "c1", true); !ok || st != "allowed" || err != nil {
		t.Fatalf("决定: %v %v %v", st, ok, err)
	}
	if st, _ := e.svc.BrowserConfirmationState(ctx, "c1"); st != "allowed" {
		t.Fatalf("状态: %v", st)
	}
	if st, ok, _ := e.svc.DecideSharedBrowserConfirmation(ctx, u, "c1", false); !ok || st != "allowed" {
		t.Fatalf("已决定的保持原结果: %v", st)
	}
	if st, ok, _ := e.svc.DecideSharedBrowserConfirmation(ctx, u, "c2", true); !ok || st != "expired" {
		t.Fatalf("过期: %v", st)
	}

	// 动作中继：请求实例写入；承接实例领取（只领自己的）、回写结果；过期清理。
	id, err := e.svc.EnqueueBrowserRelay(ctx, BrowserRelayRequest{Instance: "inst-a", SessionID: "sa1", UserID: u, Kind: "tabs",
		Request: json.RawMessage(`{"x":1}`), Deadline: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if rs, _ := e.svc.ClaimBrowserRelays(ctx, "inst-b"); len(rs) != 0 {
		t.Fatal("不应领取别的实例的请求")
	}
	rs, err := e.svc.ClaimBrowserRelays(ctx, "inst-a")
	if err != nil || len(rs) != 1 || rs[0].ID != id || rs[0].Kind != "tabs" || string(rs[0].Request) != `{"x": 1}` {
		t.Fatalf("领取: %+v %v", rs, err)
	}
	if rs, _ := e.svc.ClaimBrowserRelays(ctx, "inst-a"); len(rs) != 0 {
		t.Fatal("同一请求只领取一次")
	}
	if res, done, _ := e.svc.BrowserRelayResult(ctx, id); done || res != nil {
		t.Fatal("未完成")
	}
	if err := e.svc.FinishBrowserRelay(ctx, id, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if res, done, _ := e.svc.BrowserRelayResult(ctx, id); !done || string(res) != `{"ok": true}` {
		t.Fatalf("结果: %s %v", res, done)
	}
	e.exec(t, `UPDATE platform.browser_relay SET created_at = now() - interval '11 minutes'`)
	e.exec(t, `UPDATE platform.browser_confirmation SET expires_at = now() - interval '11 minutes'`)
	if err := e.svc.PurgeBrowserShared(ctx); err != nil || e.count(t, `SELECT count(*) FROM platform.browser_relay`) != 0 ||
		e.count(t, `SELECT count(*) FROM platform.browser_confirmation`) != 0 {
		t.Fatalf("清理: %v", err)
	}
}
