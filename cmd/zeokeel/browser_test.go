package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/websocket"

	"github.com/zeokeel/zeokeel/internal/browser"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// ---- 辅助 ----

type browserConfirmResult struct {
	allow bool
	err   error
}

func browserStartConfirm(ctx context.Context, rt *browserRuntime, req browser.ConfirmationRequest) <-chan browserConfirmResult {
	ch := make(chan browserConfirmResult, 1)
	go func() {
		allow, err := rt.Confirm(ctx, req)
		ch <- browserConfirmResult{allow: allow, err: err}
	}()
	return ch
}

func browserWaitConfirm(t *testing.T, ch <-chan browserConfirmResult, timeout time.Duration) browserConfirmResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(timeout):
		t.Fatalf("等待 Confirm 返回超时（%v）", timeout)
		return browserConfirmResult{}
	}
}

func browserWaitFor(t *testing.T, timeout time.Duration, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if pred() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func browserTestDomainReq(user uuid.UUID) browser.ConfirmationRequest {
	script := "const c = document.cookie; // 读取登录态"
	return browser.ConfirmationRequest{
		Kind: browser.ConfirmDomainGrant, UserID: user, TaskID: "task-1", SessionID: "sess-public-1",
		Origin: "https://crm.example.com", URL: "https://crm.example.com", RequestID: "r-1", TabID: 7,
		Script: script, ScriptSHA256: browser.ScriptSHA256(script),
	}
}

func browserTestNetworkReq(user uuid.UUID, sessionID, approvalID string) browser.ConfirmationRequest {
	script := "fetch('/api/orders', {method:'POST'})"
	return browser.ConfirmationRequest{
		Kind: browser.ConfirmNetworkRequest, UserID: user, TaskID: "task-2", SessionID: sessionID, Origin: "https://crm.example.com",
		RequestID: "r-net", ApprovalID: approvalID, TabID: 12, Method: "POST",
		URL: "https://crm.example.com/api/orders", ResourceType: "XHR",
		Script: script, ScriptSHA256: browser.ScriptSHA256(script),
	}
}

// ---- browserRuntime 委托确认队列：Confirm/List/Decide 语义 ----

func TestBrowserRuntimeConfirmationAllowAndDeny(t *testing.T) {
	ctx := context.Background()
	u, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())

	t.Run("允许", func(t *testing.T) {
		rt := &browserRuntime{}
		req := browserTestDomainReq(u)
		ch := browserStartConfirm(ctx, rt, req)
		browserWaitFor(t, 2*time.Second, "域级授权进入 pending", func() bool {
			items, err := rt.ListBrowserConfirmations(ctx, u)
			return err == nil && len(items) == 1
		})
		items, err := rt.ListBrowserConfirmations(ctx, u)
		if err != nil || len(items) != 1 {
			t.Fatalf("ListBrowserConfirmations = %v, %v", items, err)
		}
		p := items[0]
		if !strings.HasPrefix(p.ID, "bconf_") || p.Kind != browser.ConfirmDomainGrant || p.UserID != u ||
			p.TaskID != "task-1" || p.SessionID != "sess-public-1" || p.Origin != "https://crm.example.com" ||
			p.URL != "https://crm.example.com" || p.TabID != 7 || p.Script != req.Script || p.ScriptSHA256 != req.ScriptSHA256 {
			t.Fatalf("pending 字段错误: %+v", p)
		}
		if p.CreatedAt.IsZero() || p.ExpiresAt.Sub(p.CreatedAt) < 19*time.Second || p.ExpiresAt.Sub(p.CreatedAt) > 21*time.Second {
			t.Fatalf("默认可视窗口应约 20s: %v ~ %v", p.CreatedAt, p.ExpiresAt)
		}
		// 他人不可见、不可决定。
		if got, _ := rt.ListBrowserConfirmations(ctx, other); len(got) != 0 {
			t.Fatalf("他人不应看到 pending: %+v", got)
		}
		if st, found, err := rt.DecideBrowserConfirmation(ctx, other, p.ID, true); err != nil || found || st != "" {
			t.Fatalf("他人决定应 not_found: (%q, %v, %v)", st, found, err)
		}
		if st, found, err := rt.DecideBrowserConfirmation(ctx, u, "bconf_unknown", true); err != nil || found || st != "" {
			t.Fatalf("未知 id 应 not_found: (%q, %v, %v)", st, found, err)
		}
		// 允许 → 唤醒等待者。
		st, found, err := rt.DecideBrowserConfirmation(ctx, u, p.ID, true)
		if err != nil || !found || st != platform.BrowserConfirmationAllowed {
			t.Fatalf("Decide allow = (%q, %v, %v)", st, found, err)
		}
		r := browserWaitConfirm(t, ch, 2*time.Second)
		if !r.allow || r.err != nil {
			t.Fatalf("Confirm = (%v, %v)", r.allow, r.err)
		}
		if got, _ := rt.ListBrowserConfirmations(ctx, u); len(got) != 0 {
			t.Fatalf("已决定后不应再出现在 pending: %+v", got)
		}
		// 已决重复调用幂等；改成 allow=false 也不能翻转。
		if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, p.ID, false); !found || st != platform.BrowserConfirmationAllowed {
			t.Fatalf("重复 Decide 应保持 allowed: (%q, %v)", st, found)
		}
	})

	t.Run("拒绝", func(t *testing.T) {
		rt := &browserRuntime{}
		req := browserTestNetworkReq(u, "sess-a", "r-1|12.3")
		ch := browserStartConfirm(ctx, rt, req)
		browserWaitFor(t, 2*time.Second, "逐次确认进入 pending", func() bool {
			items, _ := rt.ListBrowserConfirmations(ctx, u)
			return len(items) == 1
		})
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		id := items[0].ID
		if id != "sess-a:r-1|12.3" {
			t.Fatalf("逐次确认 id 应为 <sessionId>:<approvalId>: %q", id)
		}
		st, found, err := rt.DecideBrowserConfirmation(ctx, u, id, false)
		if err != nil || !found || st != platform.BrowserConfirmationDenied {
			t.Fatalf("Decide deny = (%q, %v, %v)", st, found, err)
		}
		r := browserWaitConfirm(t, ch, 2*time.Second)
		if r.allow || r.err != nil {
			t.Fatalf("Confirm = (%v, %v)，拒绝必须返回 false,nil", r.allow, r.err)
		}
		if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, id, true); !found || st != platform.BrowserConfirmationDenied {
			t.Fatalf("已拒绝后 Decide(true) 必须保持 denied: (%q, %v)", st, found)
		}
	})
}

func TestBrowserRuntimeConfirmationNetworkIDUniqueness(t *testing.T) {
	ctx := context.Background()
	u := uuid.Must(uuid.NewV7())
	rt := &browserRuntime{}
	chA := browserStartConfirm(ctx, rt, browserTestNetworkReq(u, "sess-a", "r-1|12.3"))
	browserWaitFor(t, 2*time.Second, "sess-a pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	chB := browserStartConfirm(ctx, rt, browserTestNetworkReq(u, "sess-b", "r-1|12.3"))
	browserWaitFor(t, 2*time.Second, "sess-b pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 2
	})
	items, _ := rt.ListBrowserConfirmations(ctx, u)
	ids := map[string]platform.BrowserConfirmation{}
	for _, it := range items {
		ids[it.ID] = it
	}
	a, okA := ids["sess-a:r-1|12.3"]
	b, okB := ids["sess-b:r-1|12.3"]
	if !okA || !okB || a.ID == b.ID {
		t.Fatalf("跨会话同 approvalId 的 id 必须唯一: %v", ids)
	}
	if a.Method != "POST" || a.ResourceType != "XHR" || a.URL != "https://crm.example.com/api/orders" || a.TabID != 12 || a.TaskID != "task-2" {
		t.Fatalf("逐次确认字段错误: %+v", a)
	}
	// 只允许一个会话的确认，另一个保持待决、不被误放行。
	if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, a.ID, true); !found || st != platform.BrowserConfirmationAllowed {
		t.Fatalf("Decide sess-a = (%q, %v)", st, found)
	}
	if r := browserWaitConfirm(t, chA, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("sess-a Confirm = (%v, %v)", r.allow, r.err)
	}
	if got, _ := rt.ListBrowserConfirmations(ctx, u); len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("另一会话确认不应被影响: %+v", got)
	}
	if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, b.ID, false); !found || st != platform.BrowserConfirmationDenied {
		t.Fatalf("Decide sess-b = (%q, %v)", st, found)
	}
	if r := browserWaitConfirm(t, chB, 2*time.Second); r.allow || r.err != nil {
		t.Fatalf("sess-b Confirm = (%v, %v)", r.allow, r.err)
	}
}

func TestBrowserRuntimeConfirmationTimeoutAndTombstone(t *testing.T) {
	ctx := context.Background()
	u := uuid.Must(uuid.NewV7())
	// 短 tombstone TTL 便于验证过期清理后 not_found。
	rt := &browserRuntime{confirms: browser.NewConfirmationQueue(browser.ConfirmationQueueOptions{TombstoneTTL: 80 * time.Millisecond})}
	req := browserTestDomainReq(u)
	req.Deadline = time.Now().Add(40 * time.Millisecond)
	ch := browserStartConfirm(ctx, rt, req)
	browserWaitFor(t, 2*time.Second, "pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	items, _ := rt.ListBrowserConfirmations(ctx, u)
	id := items[0].ID

	r := browserWaitConfirm(t, ch, 2*time.Second)
	if r.allow {
		t.Fatal("到期绝不能自动放行")
	}
	if !errors.Is(r.err, browser.ErrConfirmationExpired) {
		t.Fatalf("到期应返回 ErrConfirmationExpired，got %v", r.err)
	}
	if got, _ := rt.ListBrowserConfirmations(ctx, u); len(got) != 0 {
		t.Fatalf("到期后 pending 应清理: %+v", got)
	}
	// tombstone 内：decide 返回 expired（幂等，不放行）。
	if st, found, err := rt.DecideBrowserConfirmation(ctx, u, id, true); err != nil || !found || st != platform.BrowserConfirmationExpired {
		t.Fatalf("过期后 Decide = (%q, %v, %v)，want (expired, true, nil)", st, found, err)
	}
	if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, id, false); !found || st != platform.BrowserConfirmationExpired {
		t.Fatalf("过期后重复 Decide = (%q, %v)，want (expired, true)", st, found)
	}
	// 超过 tombstone TTL 后清理：同 id 返回 not_found。
	browserWaitFor(t, 2*time.Second, "tombstone 清理", func() bool {
		_, found, _ := rt.DecideBrowserConfirmation(ctx, u, id, true)
		return !found
	})

	// 缺省 Deadline：默认 20s；ctx 取消后移除并返回 false。
	rt2 := &browserRuntime{}
	req2 := browserTestDomainReq(u)
	req2.Deadline = time.Time{}
	cancelCtx, cancel := context.WithCancel(ctx)
	ch2 := browserStartConfirm(cancelCtx, rt2, req2)
	browserWaitFor(t, 2*time.Second, "pending（默认 20s）", func() bool {
		items, _ := rt2.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	items, _ = rt2.ListBrowserConfirmations(ctx, u)
	if d := items[0].ExpiresAt.Sub(items[0].CreatedAt); d < 19*time.Second || d > 21*time.Second {
		t.Fatalf("默认 expiresAt 应约 createdAt+20s，got %v", d)
	}
	cancel()
	r2 := browserWaitConfirm(t, ch2, 2*time.Second)
	if r2.allow || !errors.Is(r2.err, context.Canceled) {
		t.Fatalf("ctx 取消应返回 (false, context.Canceled)，got (%v, %v)", r2.allow, r2.err)
	}
	if got, _ := rt2.ListBrowserConfirmations(ctx, u); len(got) != 0 {
		t.Fatalf("取消后 pending 应清理: %+v", got)
	}
	if _, found, _ := rt2.DecideBrowserConfirmation(ctx, u, items[0].ID, true); found {
		t.Fatal("取消后 Decide 应返回 not_found")
	}
}

func TestBrowserRuntimeConfirmationContextCancel(t *testing.T) {
	u := uuid.Must(uuid.NewV7())
	rt := &browserRuntime{}
	ctx, cancel := context.WithCancel(context.Background())
	ch := browserStartConfirm(ctx, rt, browserTestDomainReq(u))
	browserWaitFor(t, 2*time.Second, "pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(context.Background(), u)
		return len(items) == 1
	})
	cancel()
	r := browserWaitConfirm(t, ch, 2*time.Second)
	if r.allow || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("ctx 取消 = (%v, %v)，want (false, context.Canceled)", r.allow, r.err)
	}
}

func TestBrowserRuntimeConfirmationConcurrentDecideAllowsOnce(t *testing.T) {
	ctx := context.Background()
	u := uuid.Must(uuid.NewV7())
	for round := 0; round < 15; round++ {
		rt := &browserRuntime{}
		ch := browserStartConfirm(ctx, rt, browserTestDomainReq(u))
		browserWaitFor(t, 2*time.Second, "pending", func() bool {
			items, _ := rt.ListBrowserConfirmations(ctx, u)
			return len(items) == 1
		})
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		id := items[0].ID

		const n = 12
		statuses := make([]platform.BrowserConfirmationStatus, n)
		founds := make([]bool, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				statuses[i], founds[i], _ = rt.DecideBrowserConfirmation(ctx, u, id, i%2 == 0)
			}(i)
		}
		close(start)
		wg.Wait()
		r := browserWaitConfirm(t, ch, 2*time.Second)
		want := statuses[0]
		for i := range statuses {
			if !founds[i] || statuses[i] != want {
				t.Fatalf("并发 decide 状态不一致: found=%v statuses=%v", founds, statuses)
			}
		}
		switch want {
		case platform.BrowserConfirmationAllowed:
			if !r.allow || r.err != nil {
				t.Fatalf("终态 allowed 时 Confirm 应为 (true,nil)，got (%v,%v)", r.allow, r.err)
			}
		case platform.BrowserConfirmationDenied:
			if r.allow || r.err != nil {
				t.Fatalf("终态 denied 时 Confirm 应为 (false,nil)，got (%v,%v)", r.allow, r.err)
			}
		default:
			t.Fatalf("并发 decide 返回未知状态 %q", want)
		}
		if got, _ := rt.ListBrowserConfirmations(ctx, u); len(got) != 0 {
			t.Fatalf("并发决定后 pending 应为空: %+v", got)
		}
	}
}

func TestBrowserRuntimeConfirmationDuplicatePendingAndUniqueDomainIDs(t *testing.T) {
	ctx := context.Background()
	u := uuid.Must(uuid.NewV7())
	rt := &browserRuntime{}

	// 同一 (sessionId, approvalId) 重复进入：第二个必须 fail-closed（不覆盖原等待者）。
	req := browserTestNetworkReq(u, "sess-dup", "r-9|1")
	ch1 := browserStartConfirm(ctx, rt, req)
	browserWaitFor(t, 2*time.Second, "第一个 pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	ch2 := browserStartConfirm(ctx, rt, req)
	r2 := browserWaitConfirm(t, ch2, 2*time.Second)
	if r2.allow || r2.err == nil {
		t.Fatalf("重复 pending 应拒绝并报错，got (%v, %v)", r2.allow, r2.err)
	}
	if items, _ := rt.ListBrowserConfirmations(ctx, u); len(items) != 1 {
		t.Fatalf("重复请求不应新增 pending: %+v", items)
	}
	if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, "sess-dup:r-9|1", true); !found || st != platform.BrowserConfirmationAllowed {
		t.Fatalf("原确认 Decide = (%q, %v)", st, found)
	}
	if r1 := browserWaitConfirm(t, ch1, 2*time.Second); !r1.allow || r1.err != nil {
		t.Fatalf("原确认 Confirm = (%v, %v)", r1.allow, r1.err)
	}

	// domain_grant 每次生成不同 id。
	chA := browserStartConfirm(ctx, rt, browserTestDomainReq(u))
	browserWaitFor(t, 2*time.Second, "域 A pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	chB := browserStartConfirm(ctx, rt, browserTestDomainReq(u))
	browserWaitFor(t, 2*time.Second, "域 B pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 2
	})
	items, _ := rt.ListBrowserConfirmations(ctx, u)
	if items[0].ID == items[1].ID || !strings.HasPrefix(items[0].ID, "bconf_") || !strings.HasPrefix(items[1].ID, "bconf_") {
		t.Fatalf("domain_grant id 必须唯一且以 bconf_ 开头: %q / %q", items[0].ID, items[1].ID)
	}
	for _, it := range items {
		if st, found, _ := rt.DecideBrowserConfirmation(ctx, u, it.ID, true); !found || st != platform.BrowserConfirmationAllowed {
			t.Fatalf("Decide %s = (%q, %v)", it.ID, st, found)
		}
	}
	if r := browserWaitConfirm(t, chA, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("域 A Confirm = (%v, %v)", r.allow, r.err)
	}
	if r := browserWaitConfirm(t, chB, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("域 B Confirm = (%v, %v)", r.allow, r.err)
	}
}

// ---- setupBrowser 注入链路：Confirmer=rt → 确认中心 pending → 用户允许 → bridge 继续 ----

type browserFailDB struct{}

func (browserFailDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	return nil, errors.New("测试用数据库不可用")
}

func TestBrowserSetupInjectsConfirmerRuntime(t *testing.T) {
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7())

	rt := &browserRuntime{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt.Handler().ServeHTTP(w, r)
	}))
	srv.StartTLS()
	defer srv.Close()

	// 用真实 platform.Service（DB 为必然失败的假实现，使审计写入失败但不影响确认中心链路）。
	svc, err := platform.New(platform.Deps{DB: browserFailDB{}, Browser: rt})
	if err != nil {
		t.Fatalf("platform.New: %v", err)
	}
	cfg := &config.Config{}
	cfg.Server.PublicURL = srv.URL
	env := &serveEnv{
		cfg:   cfg,
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		spawn: func(string, func(context.Context) error) {},
	}
	w := &wiring{platform: svc, browser: rt}
	w.setupBrowser(env)
	if rt.bridge.Load() == nil {
		t.Fatal("setupBrowser 未创建浏览器桥")
	}
	t.Cleanup(func() { _ = rt.CloseBridge() })
	// 生产装配接入库共享存储（ADR-294）：确认、在线状态与动作中继走平台库。本测试的 DB 是必然失败的假实现，
	// 因此在确认装配后改用进程内确认队列验证 Confirmer 链路；库存储路径见 browser_shared_test.go 与 platform 集成测试。
	if rt.shared == nil || rt.instance != w.instanceID.String() {
		t.Fatal("setupBrowser 应注入共享存储与实例标识")
	}
	rt.shared = nil

	// 平台接口创建会话（经 browserRuntime → bridge）。
	info, err := rt.StartSession(ctx, platform.BrowserSessionStart{UserID: user, BlockedHosts: platform.DefaultBrowserSiteBlocklist()})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if rt.confirmationQueue() == nil {
		t.Fatal("确认队列未初始化")
	}

	// 模拟扩展连接（TLS + websocket）。
	cfgWS, err := websocket.NewConfig(info.ConnectURL, "chrome-extension://browser-test")
	if err != nil {
		t.Fatalf("websocket.NewConfig: %v", err)
	}
	cfgWS.TlsConfig = &tls.Config{InsecureSkipVerify: true}
	cfgWS.Dialer = &net.Dialer{Timeout: 3 * time.Second}
	ws, err := websocket.DialConfig(cfgWS)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()
	send := func(v any) {
		b, _ := json.Marshal(v)
		if err := websocket.Message.Send(ws, string(b)); err != nil {
			t.Fatalf("发送失败: %v", err)
		}
	}
	recv := func(timeout time.Duration) (map[string]any, error) {
		_ = ws.SetReadDeadline(time.Now().Add(timeout))
		var raw string
		if err := websocket.Message.Receive(ws, &raw); err != nil {
			return nil, err
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		return m, nil
	}
	send(map[string]any{"type": "auth", "protocol": browser.ProtocolVersion, "token": info.Token, "version": "0.1.0"})
	m, err := recv(2 * time.Second)
	if err != nil || m["type"] != "auth_ok" {
		t.Fatalf("auth_ok 失败: %v, %v", m, err)
	}
	send(map[string]any{"type": "ready", "protocol": browser.ProtocolVersion, "version": "0.1.0"})

	// 发起一次域级授权 evaluate：bridge 会调用注入的 Confirmer（rt），pending 应出现在确认中心。
	br := rt.bridge.Load()
	script := "document.cookie"
	sha := browser.ScriptSHA256(script)
	evalErr := make(chan error, 1)
	go func() {
		_, err := br.Evaluate(ctx, browser.EvaluateRequest{
			SessionID: info.SessionID, UserID: user, RequestID: "r-setup", TabID: 9,
			ExpectedOrigin: "https://crm.example.com", Script: script, TimeoutMS: 5000,
		})
		evalErr <- err
	}()
	browserWaitFor(t, 2*time.Second, "确认进入确认中心（证明 setupBrowser 注入了 Confirmer=rt）", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, user)
		return len(items) == 1
	})
	items, err := rt.ListBrowserConfirmations(ctx, user)
	if err != nil || len(items) != 1 {
		t.Fatalf("ListBrowserConfirmations = %v, %v", items, err)
	}
	p := items[0]
	if p.Kind != browser.ConfirmDomainGrant || p.Origin != "https://crm.example.com" || p.URL != "https://crm.example.com" ||
		p.TabID != 9 || p.Script != script || p.ScriptSHA256 != sha || p.SessionID != info.SessionID {
		t.Fatalf("pending 字段错误: %+v", p)
	}
	// 允许：bridge 写 browser_grant 审计（假 DB 必失败 → fail-closed audit_failed），不应下发 evaluate。
	if st, found, err := rt.DecideBrowserConfirmation(ctx, user, p.ID, true); err != nil || !found || st != platform.BrowserConfirmationAllowed {
		t.Fatalf("Decide = (%q, %v, %v)", st, found, err)
	}
	select {
	case e := <-evalErr:
		if browser.CodeOf(e) != browser.CodeAuditFailed {
			t.Fatalf("审计失败错误码 = %q，want audit_failed（%v）", browser.CodeOf(e), e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Evaluate 返回超时")
	}
	if m, err := recv(150 * time.Millisecond); err == nil {
		t.Fatalf("授权审计失败时不应下发 evaluate，收到: %v", m)
	}
	if got, _ := rt.ListBrowserConfirmations(ctx, user); len(got) != 0 {
		t.Fatalf("已决定确认不应留在 pending: %+v", got)
	}
}

// 未配置/初始化失败（bridge 为 nil）的禁用部署：确认中心必须 unavailable，而不是空列表/not_found；
// 黑名单已保存，ApplyPolicy 视为无可推送会话的 no-op 成功（审计高风险 #3）。
func TestBrowserRuntimeDisabledBridgeBehavior(t *testing.T) {
	rt := &browserRuntime{}
	rt.disabled.Store(true)
	ctx := context.Background()
	if _, err := rt.ListBrowserConfirmations(ctx, uuid.New()); !errors.Is(err, errBrowserBridgeNotReady) {
		t.Fatalf("禁用桥 List 应返回 errBrowserBridgeNotReady，得到 %v", err)
	}
	if _, _, err := rt.DecideBrowserConfirmation(ctx, uuid.New(), "bconf_x", true); !errors.Is(err, errBrowserBridgeNotReady) {
		t.Fatalf("禁用桥 Decide 应返回 errBrowserBridgeNotReady，得到 %v", err)
	}
	if err := rt.ApplyPolicy(ctx, []string{"*.example.com"}); err != nil {
		t.Fatalf("禁用桥 ApplyPolicy 应为 no-op 成功: %v", err)
	}
}

// 平台内嵌插件安装包（ADR-194）：GET /browser/extension.zip 返回 zip 附件；其他方法 405。
func TestBrowserExtensionZipHandler(t *testing.T) {
	h := browserExtensionHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/browser/extension.zip", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "zeokeel-browser-") || rec.Body.Len() < 100 {
		t.Fatalf("下载安装包: %d %v %d", rec.Code, rec.Header(), rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/browser/extension.zip", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405: %d", rec.Code)
	}
}

// browserRuntime 实现长期配对/Agent 浏览器工具接口；桥未就绪时返回 errBrowserBridgeNotReady，错误码映射为 BrowserActionError。
func TestBrowserRuntimeDevicesAdapter(t *testing.T) {
	var _ platform.BrowserDevices = (*browserRuntime)(nil)
	rt := &browserRuntime{}
	ctx := context.Background()
	if _, err := rt.StartPairing(ctx, uuid.New()); !errors.Is(err, errBrowserBridgeNotReady) {
		t.Fatalf("未就绪 StartPairing: %v", err)
	}
	if got := rt.BrowserConnections(ctx, uuid.Nil); len(got) != 0 {
		t.Fatalf("未就绪连接应为空: %v", got)
	}
	var ae *platform.BrowserActionError
	if err := browserActionErr(&browser.Error{Code: browser.CodeDisabled, Message: "关"}); !errors.As(err, &ae) || ae.Code != browser.CodeDisabled {
		t.Fatalf("错误映射: %v", err)
	}
}

// 助理免确认（ADR-500）：任务允许免确认时，网页里的提交 / 修改请求直接放行，不进确认中心；其他请求照常等员工决定。
func TestBrowserRuntimeConfirmAutoApprove(t *testing.T) {
	ctx := context.Background()
	u := uuid.Must(uuid.NewV7())
	var asked []string
	rt := &browserRuntime{autoApprove: func(_ context.Context, userID uuid.UUID, taskID string) bool {
		asked = append(asked, taskID)
		return userID == u && taskID == "task-2"
	}}
	req := browserTestNetworkReq(u, "sess-a", "r-9|1.1")
	req.Deadline = time.Now().Add(2 * time.Second)
	allow, err := rt.Confirm(ctx, req)
	if !allow || err != nil {
		t.Fatalf("免确认的任务应直接放行: (%v, %v)", allow, err)
	}
	if items, _ := rt.ListBrowserConfirmations(ctx, u); len(items) != 0 {
		t.Fatalf("不应进入确认中心: %+v", items)
	}
	other := browserTestNetworkReq(u, "sess-a", "r-10|1.1")
	other.TaskID = "task-3"
	ch := browserStartConfirm(ctx, rt, other)
	browserWaitFor(t, 2*time.Second, "task-3 pending", func() bool {
		items, _ := rt.ListBrowserConfirmations(ctx, u)
		return len(items) == 1
	})
	items, _ := rt.ListBrowserConfirmations(ctx, u)
	_, _, _ = rt.DecideBrowserConfirmation(ctx, u, items[0].ID, false)
	if r := browserWaitConfirm(t, ch, 2*time.Second); r.allow {
		t.Fatal("不免确认的任务仍要员工决定")
	}
	if len(asked) != 2 {
		t.Fatalf("应按任务判定: %v", asked)
	}
}

// 桥未能启动时向就绪清单报告原因；站点地址是 http 时说明要改成 https（ADR-550）。
func TestBrowserRuntimeUnavailableReason(t *testing.T) {
	rt := &browserRuntime{}
	if got := rt.BrowserUnavailable(); got != "" {
		t.Fatalf("未禁用时应为空：%q", got)
	}
	rt.disable(browserDisabledReason("http://localhost", errors.New("x")))
	if got := rt.BrowserUnavailable(); !strings.Contains(got, "https") {
		t.Fatalf("http 地址应提示改成 https：%q", got)
	}
	rt2 := &browserRuntime{}
	rt2.disable(browserDisabledReason("", nil))
	if got := rt2.BrowserUnavailable(); !strings.Contains(got, "站点地址") {
		t.Fatalf("未配置地址：%q", got)
	}
}
