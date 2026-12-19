package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/browser"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// memBrowserShared 是平台库共享状态的内存替身（多个 browserRuntime 共用一份，模拟多实例，ADR-294）。
type memBrowserShared struct {
	mu       sync.Mutex
	presence []platform.BrowserConnection
	confirms map[string]*memConfirm
	relays   map[uuid.UUID]*memRelay
}

type memConfirm struct {
	user   uuid.UUID
	c      platform.SharedBrowserConfirmation
	status string
}

type memRelay struct {
	req    platform.BrowserRelayRequest
	status string
	result json.RawMessage
}

func newMemBrowserShared() *memBrowserShared {
	return &memBrowserShared{confirms: map[string]*memConfirm{}, relays: map[uuid.UUID]*memRelay{}}
}

func (m *memBrowserShared) BrowserPresence(_ context.Context, user uuid.UUID) ([]platform.BrowserConnection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []platform.BrowserConnection
	for _, c := range m.presence {
		if user == uuid.Nil || c.UserID == user {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memBrowserShared) InsertBrowserConfirmation(_ context.Context, id string, user uuid.UUID, kind string, detail json.RawMessage, at, exp time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.confirms[id] = &memConfirm{user: user, status: "pending", c: platform.SharedBrowserConfirmation{ID: id, Kind: kind, Detail: detail, CreatedAt: at, ExpiresAt: exp}}
	return nil
}

func (m *memBrowserShared) PendingBrowserConfirmations(_ context.Context, user uuid.UUID) ([]platform.SharedBrowserConfirmation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []platform.SharedBrowserConfirmation
	for _, c := range m.confirms {
		if c.user == user && c.status == "pending" {
			out = append(out, c.c)
		}
	}
	return out, nil
}

func (m *memBrowserShared) BrowserConfirmationState(_ context.Context, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.confirms[id]; c != nil {
		return c.status, nil
	}
	return "expired", nil
}

func (m *memBrowserShared) ExpireBrowserConfirmation(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.confirms[id]; c != nil && c.status == "pending" {
		c.status = "expired"
	}
	return nil
}

func (m *memBrowserShared) DecideSharedBrowserConfirmation(_ context.Context, user uuid.UUID, id string, allow bool) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.confirms[id]
	if c == nil || c.user != user {
		return "", false, nil
	}
	if c.status == "pending" {
		c.status = "denied"
		if allow {
			c.status = "allowed"
		}
	}
	return c.status, true, nil
}

func (m *memBrowserShared) EnqueueBrowserRelay(_ context.Context, r platform.BrowserRelayRequest) (uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID = uuid.Must(uuid.NewV7())
	m.relays[r.ID] = &memRelay{req: r, status: "pending"}
	return r.ID, nil
}

func (m *memBrowserShared) ClaimBrowserRelays(_ context.Context, inst string) ([]platform.BrowserRelayRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []platform.BrowserRelayRequest
	for _, r := range m.relays {
		if r.req.Instance == inst && r.status == "pending" {
			r.status = "running"
			out = append(out, r.req)
		}
	}
	return out, nil
}

func (m *memBrowserShared) FinishBrowserRelay(_ context.Context, id uuid.UUID, res json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.relays[id].status, m.relays[id].result = "done", res
	return nil
}

func (m *memBrowserShared) BrowserRelayResult(_ context.Context, id uuid.UUID) (json.RawMessage, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.relays[id]
	return r.result, r.status == "done", nil
}

func (m *memBrowserShared) PurgeBrowserShared(context.Context) error { return nil }

// 多实例确认（ADR-294）：实例 A 上等待的确认，员工在实例 B 上看到并允许后，A 放行。
func TestBrowserSharedConfirmationAcrossInstances(t *testing.T) {
	store := newMemBrowserShared()
	a := &browserRuntime{shared: store, instance: "a", pollEvery: 10 * time.Millisecond}
	b := &browserRuntime{shared: store, instance: "b", pollEvery: 10 * time.Millisecond}
	u := uuid.Must(uuid.NewV7())
	req := browserTestNetworkReq(u, "sess-1", "appr-1")
	ch := browserStartConfirm(context.Background(), a, req)
	var list []platform.BrowserConfirmation
	browserWaitFor(t, 2*time.Second, "实例 B 看到待确认", func() bool {
		list, _ = b.ListBrowserConfirmations(context.Background(), u)
		return len(list) == 1
	})
	if list[0].Kind != browser.ConfirmNetworkRequest || list[0].Origin != "https://crm.example.com" || list[0].SessionID != "sess-1" || list[0].Script == "" {
		t.Fatalf("确认卡内容: %+v", list[0])
	}
	st, ok, err := b.DecideBrowserConfirmation(context.Background(), u, list[0].ID, true)
	if err != nil || !ok || st != "allowed" {
		t.Fatalf("decide: %v %v %v", st, ok, err)
	}
	if r := browserWaitConfirm(t, ch, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("A 应放行: %+v", r)
	}
	// 到期未决：拒绝并标记过期
	req2 := browserTestNetworkReq(u, "sess-1", "appr-2")
	req2.Deadline = time.Now().Add(50 * time.Millisecond)
	if allow, _ := a.Confirm(context.Background(), req2); allow {
		t.Fatal("到期不得放行")
	}
	if l, _ := b.ListBrowserConfirmations(context.Background(), u); len(l) != 0 {
		t.Fatalf("过期后不再列出: %+v", l)
	}
}

// 多实例动作（ADR-294）：连接在实例 B 上，实例 A 收到的请求经中继由 B 执行。
func TestBrowserSharedRelayAcrossInstances(t *testing.T) {
	store := newMemBrowserShared()
	u := uuid.Must(uuid.NewV7())
	store.presence = []platform.BrowserConnection{{SessionID: "sb", UserID: u, DeviceName: "Chrome", Instance: "b", ConnectedAt: time.Now()}}
	a := &browserRuntime{shared: store, instance: "a", pollEvery: 10 * time.Millisecond}
	var got []browserRelayCall
	var mu sync.Mutex
	b := &browserRuntime{shared: store, instance: "b", pollEvery: 10 * time.Millisecond,
		localExec: func(_ context.Context, c browserRelayCall) (json.RawMessage, error) {
			mu.Lock()
			got = append(got, c)
			mu.Unlock()
			switch c.Kind {
			case "tabs":
				return json.Marshal([]platform.BrowserTab{{TabID: 7, URL: "https://crm.example.com/", Title: "CRM"}})
			case "evaluate":
				return json.Marshal(platform.BrowserEvaluateResult{Value: json.RawMessage(`"ok"`), URL: "https://crm.example.com/"})
			}
			return nil, &platform.BrowserActionError{Code: "tab_not_found", Message: "标签页已关闭"}
		}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.relayLoop(ctx)

	if cs := a.BrowserConnections(ctx, u); len(cs) != 1 || cs[0].SessionID != "sb" {
		t.Fatalf("A 应看到 B 上的连接: %+v", cs)
	}
	tabs, err := a.ListBrowserTabs(ctx, u, "sb")
	if err != nil || len(tabs) != 1 || tabs[0].TabID != 7 {
		t.Fatalf("中继 tabs: %+v %v", tabs, err)
	}
	res, err := a.EvaluateBrowser(ctx, platform.BrowserEvaluate{SessionID: "sb", UserID: u, TabID: 7, Script: "1", TimeoutMS: 1000, Granted: true})
	if err != nil || string(res.Value) != `"ok"` {
		t.Fatalf("中继 evaluate: %+v %v", res, err)
	}
	_, err = a.OpenBrowserTab(ctx, u, "sb", "https://crm.example.com/x", "task")
	var be *platform.BrowserActionError
	if err == nil || !asActionErr(err, &be) || be.Code != "tab_not_found" {
		t.Fatalf("错误码应透传: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || got[1].Evaluate == nil || !got[1].Evaluate.Granted || got[1].UserID != u {
		t.Fatalf("B 收到的请求: %+v", got)
	}
}

func asActionErr(err error, target **platform.BrowserActionError) bool { return errors.As(err, target) }

// 结构化页面动作（ADR-471）同样经中继由承接连接的实例执行，参数与结果原样往返。
func TestBrowserSharedRelayPageAction(t *testing.T) {
	store := newMemBrowserShared()
	u := uuid.Must(uuid.NewV7())
	store.presence = []platform.BrowserConnection{{SessionID: "sb", UserID: u, DeviceName: "Chrome", Instance: "b", ConnectedAt: time.Now()}}
	a := &browserRuntime{shared: store, instance: "a", pollEvery: 10 * time.Millisecond}
	got := make(chan browserRelayCall, 1)
	b := &browserRuntime{shared: store, instance: "b", pollEvery: 10 * time.Millisecond,
		localExec: func(_ context.Context, c browserRelayCall) (json.RawMessage, error) {
			got <- c
			return json.Marshal(platform.BrowserPageActionResult{Data: json.RawMessage(`{"clicked":{"ref":"e3"}}`), URL: "https://crm.example.com/", Title: "CRM"})
		}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.relayLoop(ctx)
	res, err := a.PageActionBrowser(ctx, platform.BrowserPageAction{SessionID: "sb", UserID: u, TaskID: "t1", TabID: 7, Action: "click",
		ExpectedOrigin: "https://crm.example.com", Args: json.RawMessage(`{"ref":"e3"}`), Purpose: "点击「提交」"})
	if err != nil || string(res.Data) != `{"clicked":{"ref":"e3"}}` || res.Title != "CRM" {
		t.Fatalf("中继 page_action: %+v %v", res, err)
	}
	c := <-got
	if c.Kind != "page_action" || c.PageAction == nil || c.PageAction.Action != "click" || string(c.PageAction.Args) != `{"ref":"e3"}` || c.PageAction.Purpose != "点击「提交」" {
		t.Fatalf("B 收到的请求: %+v", c)
	}
	var _ platform.BrowserPageActor = (*browserRuntime)(nil)
}
