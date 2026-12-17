package browser

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// ---- 辅助 ----

type confirmResult struct {
	allow bool
	err   error
}

func startQueueConfirm(ctx context.Context, q *ConfirmationQueue, req ConfirmationRequest) <-chan confirmResult {
	ch := make(chan confirmResult, 1)
	go func() {
		allow, err := q.Confirm(ctx, req)
		ch <- confirmResult{allow: allow, err: err}
	}()
	return ch
}

func waitConfirm(t *testing.T, ch <-chan confirmResult, timeout time.Duration) confirmResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(timeout):
		t.Fatalf("等待 ConfirmationQueue.Confirm 返回超时（%v）", timeout)
		return confirmResult{}
	}
}

func testDomainConfirmReq(user uuid.UUID) ConfirmationRequest {
	script := "const c = document.cookie; // 读取登录态"
	return ConfirmationRequest{
		Kind: ConfirmDomainGrant, UserID: user, TaskID: "task-1", SessionID: "sess-public-1",
		Origin: "https://crm.example.com", URL: "https://crm.example.com", RequestID: "r-1", TabID: 7,
		Script: script, ScriptSHA256: ScriptSHA256(script), Deadline: time.Now().Add(2 * time.Second),
	}
}

func testNetworkConfirmReq(user uuid.UUID, sessionID, approvalID string) ConfirmationRequest {
	script := "fetch('/api/orders', {method:'POST'})"
	return ConfirmationRequest{
		Kind: ConfirmNetworkRequest, UserID: user, TaskID: "task-2", SessionID: sessionID, Origin: "https://crm.example.com",
		RequestID: "r-net", ApprovalID: approvalID, TabID: 12, Method: "POST",
		URL: "https://crm.example.com/api/orders", ResourceType: "XHR",
		Script: script, ScriptSHA256: ScriptSHA256(script), Deadline: time.Now().Add(2 * time.Second),
	}
}

// ---- 队列单测 ----

func TestConfirmationQueueDomainGrantAllow(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	req := testDomainConfirmReq(user)
	ch := startQueueConfirm(context.Background(), q, req)

	waitFor(t, 2*time.Second, "域级授权进入待确认", func() bool { return len(q.List(user)) == 1 })
	items := q.List(user)
	p := items[0]
	if !strings.HasPrefix(p.ID, "bconf_") || len(p.ID) <= len("bconf_") {
		t.Fatalf("domain_grant id 应为 bconf_<uuid>: %q", p.ID)
	}
	if p.Kind != ConfirmDomainGrant || p.UserID != user || p.TaskID != "task-1" || p.SessionID != "sess-public-1" ||
		p.Origin != "https://crm.example.com" || p.URL != "https://crm.example.com" || p.TabID != 7 ||
		p.Script != req.Script || p.ScriptSHA256 != req.ScriptSHA256 || p.Method != "" || p.ResourceType != "" {
		t.Fatalf("待确认条目字段错误: %+v", p)
	}
	if p.CreatedAt.IsZero() || p.ExpiresAt.Before(p.CreatedAt.Add(time.Second)) {
		t.Fatalf("createdAt/expiresAt 错误: %v / %v", p.CreatedAt, p.ExpiresAt)
	}
	if got := q.List(other); len(got) != 0 {
		t.Fatalf("其他用户不应看到待确认条目: %+v", got)
	}
	// 非所有者不可决定（按不存在处理，不泄露存在性）。
	if st, found := q.Decide(other, p.ID, true); found || st != "" {
		t.Fatalf("非所有者 Decide = (%q, %v)，want (\"\", false)", st, found)
	}
	// 未知 id。
	if st, found := q.Decide(user, "bconf_unknown", true); found || st != "" {
		t.Fatalf("未知 id Decide = (%q, %v)", st, found)
	}
	// 所有者允许 → 等待者收到 true；条目不再出现在待确认列表。
	if st, found := q.Decide(user, p.ID, true); !found || st != ConfirmationAllowed {
		t.Fatalf("Decide allow = (%q, %v)", st, found)
	}
	r := waitConfirm(t, ch, 2*time.Second)
	if !r.allow || r.err != nil {
		t.Fatalf("Confirm 应返回 (true, nil)，got (%v, %v)", r.allow, r.err)
	}
	if got := q.List(user); len(got) != 0 {
		t.Fatalf("已决定条目不应再出现在 list: %+v", got)
	}
	// 已决定重复调用幂等：仍返回 allowed；改成 false 也不能翻转为 denied。
	if st, found := q.Decide(user, p.ID, true); !found || st != ConfirmationAllowed {
		t.Fatalf("重复 Decide = (%q, %v)，want (allowed, true)", st, found)
	}
	if st, found := q.Decide(user, p.ID, false); !found || st != ConfirmationAllowed {
		t.Fatalf("已允许后 Decide(false) 必须保持 allowed: (%q, %v)", st, found)
	}
}

func TestConfirmationQueueDomainGrantDeny(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	ch := startQueueConfirm(context.Background(), q, testDomainConfirmReq(user))
	waitFor(t, 2*time.Second, "域级授权进入待确认", func() bool { return len(q.List(user)) == 1 })
	id := q.List(user)[0].ID

	if st, found := q.Decide(user, id, false); !found || st != ConfirmationDenied {
		t.Fatalf("Decide deny = (%q, %v)", st, found)
	}
	r := waitConfirm(t, ch, 2*time.Second)
	if r.allow || r.err != nil {
		t.Fatalf("Confirm 应返回 (false, nil)，got (%v, %v)", r.allow, r.err)
	}
	if st, found := q.Decide(user, id, true); !found || st != ConfirmationDenied {
		t.Fatalf("已拒绝后 Decide(true) 必须保持 denied: (%q, %v)", st, found)
	}
}

func TestConfirmationQueueNetworkRequestIDAndFields(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	ch1 := startQueueConfirm(context.Background(), q, testNetworkConfirmReq(user, "sess-a", "r-1|12.3"))
	waitFor(t, 2*time.Second, "第一个网络确认待决", func() bool { return len(q.List(user)) == 1 })
	ch2 := startQueueConfirm(context.Background(), q, testNetworkConfirmReq(user, "sess-b", "r-1|12.3"))
	waitFor(t, 2*time.Second, "第二个网络确认待决", func() bool { return len(q.List(user)) == 2 })

	items := q.List(user)
	byID := map[string]PendingConfirmation{}
	for _, it := range items {
		byID[it.ID] = it
	}
	p1, ok := byID["sess-a:r-1|12.3"]
	if !ok {
		t.Fatalf("network_request id 应为 <sessionId>:<approvalId>，got %v", byID)
	}
	if p1.Kind != ConfirmNetworkRequest || p1.Method != "POST" || p1.URL != "https://crm.example.com/api/orders" ||
		p1.ResourceType != "XHR" || p1.TabID != 12 || p1.TaskID != "task-2" || p1.Origin != "https://crm.example.com" ||
		p1.SessionID != "sess-a" || p1.Script == "" || p1.ScriptSHA256 != ScriptSHA256(p1.Script) {
		t.Fatalf("network_request 字段错误: %+v", p1)
	}
	if _, ok := byID["sess-b:r-1|12.3"]; !ok {
		t.Fatalf("跨会话同 approvalId 必须得到不同 id: %v", byID)
	}
	// 只决定第一个会话的确认，另一个不受影响（不会跨会话误放行）。
	if st, found := q.Decide(user, "sess-a:r-1|12.3", true); !found || st != ConfirmationAllowed {
		t.Fatalf("Decide sess-a = (%q, %v)", st, found)
	}
	if r := waitConfirm(t, ch1, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("sess-a Confirm = (%v, %v)", r.allow, r.err)
	}
	if st, found := q.Decide(user, "sess-b:r-1|12.3", false); !found || st != ConfirmationDenied {
		t.Fatalf("Decide sess-b = (%q, %v)", st, found)
	}
	if r := waitConfirm(t, ch2, 2*time.Second); r.allow || r.err != nil {
		t.Fatalf("sess-b Confirm = (%v, %v)", r.allow, r.err)
	}
}

func TestConfirmationQueueExpiryAndTombstone(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	q := NewConfirmationQueue(ConfirmationQueueOptions{TombstoneTTL: 120 * time.Millisecond})
	req := testDomainConfirmReq(user)
	req.Deadline = time.Now().Add(40 * time.Millisecond)
	ch := startQueueConfirm(context.Background(), q, req)
	waitFor(t, 2*time.Second, "确认进入待决", func() bool { return len(q.List(user)) == 1 })
	id := q.List(user)[0].ID

	r := waitConfirm(t, ch, 2*time.Second)
	if r.allow {
		t.Fatal("到期绝不能自动放行")
	}
	if !errors.Is(r.err, ErrConfirmationExpired) {
		t.Fatalf("到期应返回 ErrConfirmationExpired，got %v", r.err)
	}
	if got := q.List(user); len(got) != 0 {
		t.Fatalf("已过期条目不应出现在 list: %+v", got)
	}
	// tombstone 内重试：返回 expired（幂等、不二次唤醒/不放行）。
	if st, found := q.Decide(user, id, true); !found || st != ConfirmationExpired {
		t.Fatalf("过期后 Decide = (%q, %v)，want (expired, true)", st, found)
	}
	if st, found := q.Decide(user, id, false); !found || st != ConfirmationExpired {
		t.Fatalf("过期后重复 Decide = (%q, %v)，want (expired, true)", st, found)
	}
	// 超过 tombstone TTL 后清理，同 id 返回 not_found。
	waitFor(t, 2*time.Second, "过期 tombstone 清理", func() bool {
		_, found := q.Decide(user, id, true)
		return !found
	})
}

func TestConfirmationQueueExpiredDeadlineAlreadyPast(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	req := testDomainConfirmReq(user)
	req.Deadline = time.Now().Add(-time.Second)
	r := waitConfirm(t, startQueueConfirm(context.Background(), q, req), 2*time.Second)
	if r.allow || !errors.Is(r.err, ErrConfirmationExpired) {
		t.Fatalf("截止时间已过应直接拒绝: (%v, %v)", r.allow, r.err)
	}
	if got := q.List(user); len(got) != 0 {
		t.Fatalf("截止时间已过的请求不应登记 pending: %+v", got)
	}
}

func TestConfirmationQueueDefaultDeadline(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	req := testDomainConfirmReq(user)
	req.Deadline = time.Time{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = startQueueConfirm(ctx, q, req)
	waitFor(t, 2*time.Second, "确认进入待决", func() bool { return len(q.List(user)) == 1 })
	p := q.List(user)[0]
	if d := p.ExpiresAt.Sub(p.CreatedAt); d < 19*time.Second || d > 21*time.Second {
		t.Fatalf("默认确认有效期应约 20s，got %v", d)
	}
	cancel()
}

func TestConfirmationQueueContextCancel(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	ctx, cancel := context.WithCancel(context.Background())
	ch := startQueueConfirm(ctx, q, testDomainConfirmReq(user))
	waitFor(t, 2*time.Second, "确认进入待决", func() bool { return len(q.List(user)) == 1 })
	id := q.List(user)[0].ID
	cancel()
	r := waitConfirm(t, ch, 2*time.Second)
	if r.allow || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("ctx 取消应返回 (false, context.Canceled)，got (%v, %v)", r.allow, r.err)
	}
	if got := q.List(user); len(got) != 0 {
		t.Fatalf("取消后应移除 pending: %+v", got)
	}
	if st, found := q.Decide(user, id, true); found || st != "" {
		t.Fatalf("取消后 Decide 应按不存在处理: (%q, %v)", st, found)
	}
}

func TestConfirmationQueueConcurrentDecideAllowsOnce(t *testing.T) {
	for round := 0; round < 20; round++ {
		q := NewConfirmationQueue(ConfirmationQueueOptions{})
		user := uuid.Must(uuid.NewV7())
		ch := startQueueConfirm(context.Background(), q, testDomainConfirmReq(user))
		waitFor(t, 2*time.Second, "确认进入待决", func() bool { return len(q.List(user)) == 1 })
		id := q.List(user)[0].ID

		const n = 16
		var wg sync.WaitGroup
		results := make([]string, n)
		foundFlags := make([]bool, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				results[i], foundFlags[i] = q.Decide(user, id, i%2 == 0)
			}(i)
		}
		close(start)
		wg.Wait()
		r := waitConfirm(t, ch, 2*time.Second)
		// 所有并发 decide 必须看到同一个终态；等待者收到的允许结果必须与终态一致（只放行一次）。
		want := results[0]
		for i := range results {
			if !foundFlags[i] {
				t.Fatalf("并发 Decide[%d] 应 found=true", i)
			}
			if results[i] != want {
				t.Fatalf("并发 Decide 返回不一致: %v", results)
			}
		}
		switch want {
		case ConfirmationAllowed:
			if !r.allow || r.err != nil {
				t.Fatalf("终态 allowed 时 Confirm 应为 (true, nil)，got (%v, %v)", r.allow, r.err)
			}
		case ConfirmationDenied:
			if r.allow || r.err != nil {
				t.Fatalf("终态 denied 时 Confirm 应为 (false, nil)，got (%v, %v)", r.allow, r.err)
			}
		default:
			t.Fatalf("并发 Decide 返回未知状态 %q", want)
		}
	}
}

func TestConfirmationQueueDuplicatePendingID(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user := uuid.Must(uuid.NewV7())
	req := testNetworkConfirmReq(user, "sess-1", "r-1|9")
	ch1 := startQueueConfirm(context.Background(), q, req)
	waitFor(t, 2*time.Second, "第一个确认待决", func() bool { return len(q.List(user)) == 1 })

	// 同一 (sessionId, approvalId) 重复进入确认：不能覆盖/产生第二个等待者，必须 fail-closed。
	ch2 := startQueueConfirm(context.Background(), q, req)
	r2 := waitConfirm(t, ch2, 2*time.Second)
	if r2.allow || r2.err == nil {
		t.Fatalf("重复 pending id 必须拒绝并报错，got (%v, %v)", r2.allow, r2.err)
	}
	if got := q.List(user); len(got) != 1 {
		t.Fatalf("重复请求不应新增 pending: %+v", got)
	}
	// 原等待者仍可被正常决定。
	if st, found := q.Decide(user, "sess-1:r-1|9", true); !found || st != ConfirmationAllowed {
		t.Fatalf("Decide = (%q, %v)", st, found)
	}
	if r1 := waitConfirm(t, ch1, 2*time.Second); !r1.allow || r1.err != nil {
		t.Fatalf("原确认应 allow: (%v, %v)", r1.allow, r1.err)
	}

	// domain_grant 每次生成不同 id。
	chA := startQueueConfirm(context.Background(), q, testDomainConfirmReq(user))
	waitFor(t, 2*time.Second, "域 A 待决", func() bool { return len(q.List(user)) == 1 })
	chB := startQueueConfirm(context.Background(), q, testDomainConfirmReq(user))
	waitFor(t, 2*time.Second, "域 B 待决", func() bool { return len(q.List(user)) == 2 })
	items := q.List(user)
	if items[0].ID == items[1].ID || !strings.HasPrefix(items[0].ID, "bconf_") || !strings.HasPrefix(items[1].ID, "bconf_") {
		t.Fatalf("domain_grant id 必须唯一: %q / %q", items[0].ID, items[1].ID)
	}
	for _, it := range items {
		if st, found := q.Decide(user, it.ID, true); !found || st != ConfirmationAllowed {
			t.Fatalf("Decide %s = (%q, %v)", it.ID, st, found)
		}
	}
	if r := waitConfirm(t, chA, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("域 A Confirm: (%v, %v)", r.allow, r.err)
	}
	if r := waitConfirm(t, chB, 2*time.Second); !r.allow || r.err != nil {
		t.Fatalf("域 B Confirm: (%v, %v)", r.allow, r.err)
	}
}

func TestConfirmationQueueListOrdering(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	user, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	chans := []<-chan confirmResult{}
	for i, sid := range []string{"s-1", "s-2", "s-3"} {
		_ = i
		chans = append(chans, startQueueConfirm(context.Background(), q, testNetworkConfirmReq(user, sid, "r|1")))
		waitFor(t, 2*time.Second, "待决数量增长", func() bool { return len(q.List(user)) == len(chans) })
	}
	// 其他人也有一条待决：不得混入当前用户列表。
	otherCh := startQueueConfirm(context.Background(), q, testDomainConfirmReq(other))
	waitFor(t, 2*time.Second, "他人确认待决", func() bool { return len(q.List(other)) == 1 })

	items := q.List(user)
	if len(items) != 3 {
		t.Fatalf("当前用户待确认数 = %d，want 3", len(items))
	}
	for i := 1; i < len(items); i++ {
		if items[i].CreatedAt.Before(items[i-1].CreatedAt) {
			t.Fatalf("应按 createdAt 升序: %v", items)
		}
		if items[i].CreatedAt.Equal(items[i-1].CreatedAt) && items[i].ID < items[i-1].ID {
			t.Fatalf("同刻应按 id 升序: %v", items)
		}
	}
	for _, it := range items {
		if it.UserID != user {
			t.Fatalf("list 混入他人确认: %+v", it)
		}
	}
	for _, ch := range chans {
		q.Decide(user, q.List(user)[0].ID, true)
		<-ch
	}
	q.Decide(other, q.List(other)[0].ID, false)
	<-otherCh
}

// ---- 与 Bridge/WSS 的完整链路（确认中心 → bridge askConfirmer → 审计/下发/失败） ----

func TestWSSConfirmationCenterDomainGrantAllow(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = q
		o.ConfirmTimeout = 2 * time.Second
	})
	info, ext := env.connect()
	script := "const c = document.cookie"
	sha := ScriptSHA256(script)
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-center", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})

	// 未决定前：pending 出现在确认中心，且扩展收不到 evaluate（绝不自动放行）。
	waitFor(t, 2*time.Second, "域级授权进入确认中心", func() bool { return len(q.List(env.user)) == 1 })
	if m, err := ext.recv(120 * time.Millisecond); err == nil {
		t.Fatalf("用户未决定前不得下发 evaluate，收到: %v", m)
	}
	p := q.List(env.user)[0]
	if p.Kind != ConfirmDomainGrant || p.Origin != testOrigin || p.URL != testOrigin || p.TabID != testTabID ||
		p.Script != script || p.ScriptSHA256 != sha || p.SessionID != info.SessionID || p.TaskID != "" {
		t.Fatalf("域级授权 pending 字段错误: %+v", p)
	}
	// 其他用户看不到、不能决定。
	if got := q.List(env.other); len(got) != 0 {
		t.Fatalf("其他用户不应看到待确认: %+v", got)
	}
	if _, found := q.Decide(env.other, p.ID, true); found {
		t.Fatal("其他用户不能决定")
	}

	// 用户允许 → 唤醒等待者 → 审计 browser_grant → 下发 evaluate。
	if st, found := q.Decide(env.user, p.ID, true); !found || st != ConfirmationAllowed {
		t.Fatalf("Decide = (%q, %v)", st, found)
	}
	m, sha2 := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha2, "ok")
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	recs := env.audit.list()
	grants := auditsByKind(recs, AuditKindGrant)
	if len(grants) != 1 || grants[0].Origin != testOrigin {
		t.Fatalf("应写 browser_grant 审计: %+v", grants)
	}
	if len(q.List(env.user)) != 0 {
		t.Fatal("已决定确认应离开待确认列表")
	}
	// 重复 decide 幂等，不再触发任何动作。
	if st, found := q.Decide(env.user, p.ID, false); !found || st != ConfirmationAllowed {
		t.Fatalf("重复 Decide 应保持 allowed: (%q, %v)", st, found)
	}
	if n := len(auditsByKind(env.audit.list(), AuditKindGrant)); n != 1 {
		t.Fatalf("重复 decide 不应重复授权/审计，grant 数 = %d", n)
	}
}

func TestWSSConfirmationCenterNetworkAllowAndDeny(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = q
		o.ConfirmTimeout = 2 * time.Second
	})
	info, ext := env.connect()

	// --- 逐次确认：允许 ---
	script := "await fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-net-ok", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	// 先完成域级授权。
	waitFor(t, 2*time.Second, "域级授权待确认", func() bool { return len(q.List(env.user)) == 1 })
	q.Decide(env.user, q.List(env.user)[0].ID, true)
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-net-ok|1", "requestId": "r-net-ok", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	waitFor(t, 2*time.Second, "逐次确认进入确认中心", func() bool { return len(q.List(env.user)) == 1 })
	p := q.List(env.user)[0]
	if p.ID != info.SessionID+":r-net-ok|1" || p.Kind != ConfirmNetworkRequest || p.Method != "POST" ||
		p.URL != testOrigin+"/api/orders" || p.ResourceType != "XHR" || p.Origin != testOrigin || p.TabID != testTabID ||
		p.Script != script || p.ScriptSHA256 != sha {
		t.Fatalf("逐次确认 pending 字段错误: %+v", p)
	}
	// 未决定前不会收到 confirm_result。
	if m, err := ext.recv(120 * time.Millisecond); err == nil {
		t.Fatalf("用户未决定前不得下发 confirm_result，收到: %v", m)
	}
	if st, found := q.Decide(env.user, p.ID, true); !found || st != ConfirmationAllowed {
		t.Fatalf("Decide allow = (%q, %v)", st, found)
	}
	cr := ext.expectType("confirm_result", 3*time.Second)
	if cr["allow"] != true || cr["approvalId"] != "r-net-ok|1" {
		t.Fatalf("confirm_result = %v", cr)
	}
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "ok")
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || len(actions[0].Confirmations) != 1 || !actions[0].Confirmations[0].Allow || actions[0].Confirmations[0].Reason != "allowed" {
		t.Fatalf("动作审计确认明细错误: %+v", actions)
	}

	// --- 逐次确认：拒绝 ---
	script2 := "await fetch('/api/orders', {method:'POST'})"
	call2 := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-net-deny", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script2, TimeoutMS: 5000,
	})
	m2, sha2 := ext.recvEvaluate(script2, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-net-deny|1", "requestId": "r-net-deny", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha2, "at": time.Now().UnixMilli(),
	})
	waitFor(t, 2*time.Second, "逐次确认待决（拒绝路径）", func() bool { return len(q.List(env.user)) == 1 })
	p2 := q.List(env.user)[0]
	if st, found := q.Decide(env.user, p2.ID, false); !found || st != ConfirmationDenied {
		t.Fatalf("Decide deny = (%q, %v)", st, found)
	}
	cr2 := ext.expectType("confirm_result", 3*time.Second)
	if cr2["allow"] != false || cr2["approvalId"] != "r-net-deny|1" {
		t.Fatalf("拒绝时 confirm_result 必须 allow=false: %v", cr2)
	}
	ext.replyError(m2["requestId"], m2["tabId"], testPageURL, sha2, "request_denied", "平台拒绝了该请求")
	if _, err := call2.wait(t, 3*time.Second); CodeOf(err) != CodeRequestDenied {
		t.Fatalf("错误码 = %q，want request_denied", CodeOf(err))
	}
	actions = auditsByKind(env.audit.list(), AuditKindAction)
	var denied *AuditRecord
	for i := range actions {
		if actions[i].RequestID == "r-net-deny" {
			denied = &actions[i]
		}
	}
	if denied == nil || len(denied.Confirmations) != 1 || denied.Confirmations[0].Allow || denied.Confirmations[0].Reason != "denied" {
		t.Fatalf("拒绝动作审计错误: %+v", denied)
	}
	if len(q.List(env.user)) != 0 {
		t.Fatal("决定后待确认列表应为空")
	}
}

func TestWSSConfirmationCenterExpiry(t *testing.T) {
	// 逐次确认：用户在 ConfirmTimeout 内未决定 → 到期拒绝（reason=timeout），绝不自动放行。
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = q
		o.ConfirmTimeout = 90 * time.Millisecond
	})
	info, ext := env.connect()
	script := "await fetch('/api/orders', {method:'POST'})"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-net-exp", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	waitFor(t, 2*time.Second, "域级授权待确认", func() bool { return len(q.List(env.user)) == 1 })
	q.Decide(env.user, q.List(env.user)[0].ID, true)
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.send(map[string]any{
		"type": "confirm_request", "approvalId": "r-net-exp|1", "requestId": "r-net-exp", "tabId": testTabID,
		"method": "POST", "url": testOrigin + "/api/orders", "resourceType": "XHR", "scriptSha256": sha, "at": time.Now().UnixMilli(),
	})
	cr := ext.expectType("confirm_result", 2*time.Second)
	if cr["allow"] != false {
		t.Fatalf("确认到期必须 allow=false: %v", cr)
	}
	ext.replyError(m["requestId"], m["tabId"], testPageURL, sha, "request_denied", "平台未在时限内确认请求")
	_, _ = call.wait(t, 3*time.Second)
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || len(actions[0].Confirmations) != 1 {
		t.Fatalf("动作审计缺少确认明细: %+v", actions)
	}
	if c := actions[0].Confirmations[0]; c.Allow || c.Reason != "timeout" {
		t.Fatalf("到期确认明细应 allow=false reason=timeout: %+v", c)
	}
	if got := q.List(env.user); len(got) != 0 {
		t.Fatalf("到期后 pending 应被清理: %+v", got)
	}
}

func TestWSSConfirmationCenterDomainGrantExpiry(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = q
		o.ConfirmTimeout = 90 * time.Millisecond
	})
	info, ext := env.connect()
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-domain-exp", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: testScript, TimeoutMS: 5000,
	})
	waitFor(t, 2*time.Second, "域级授权待确认", func() bool { return len(q.List(env.user)) == 1 })
	// 不决定：到期后 Evaluate 失败且不下发 evaluate。
	_, err := call.wait(t, 3*time.Second)
	if CodeOf(err) != CodeDomainNotGranted {
		t.Fatalf("到期错误码 = %q，want domain_not_granted", CodeOf(err))
	}
	if !strings.Contains(err.Error(), "确认超时") {
		t.Fatalf("到期说明应含「确认超时」: %v", err)
	}
	if m, rerr := ext.recv(120 * time.Millisecond); rerr == nil {
		t.Fatalf("域级授权到期不得下发 evaluate: %v", m)
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome != OutcomeDenied || actions[0].ErrorCode != CodeDomainNotGranted {
		t.Fatalf("域级授权到期审计错误: %+v", actions)
	}
	if got := q.List(env.user); len(got) != 0 {
		t.Fatalf("到期后 pending 应被清理: %+v", got)
	}
	// 过期条目（若 tombstone 尚在）决定返回 expired；若已被取消路径删除则 not_found；绝不能返回 allowed。
	for _, it := range q.List(env.user) {
		if st, _ := q.Decide(env.user, it.ID, true); st == ConfirmationAllowed {
			t.Fatal("过期确认不得被允许")
		}
	}
	_ = info
}

// 域级授权等待期间断线/停止：待确认必须随会话失效取消，不得在断开后仍允许并写“授权成功”审计（审计阻断项）。
func TestWSSDomainGrantPendingCancelledOnDisconnect(t *testing.T) {
	q := NewConfirmationQueue(ConfirmationQueueOptions{})
	env := newBridgeEnv(t, func(o *Options) {
		o.Confirmer = q
		o.ConfirmTimeout = 5 * time.Second
	})
	info, ext := env.connect()
	script := "await fetch('/api/orders')"
	call := startEval(env.bridge, EvaluateRequest{
		SessionID: info.SessionID, UserID: env.user, RequestID: "r-disc-grant", TabID: testTabID,
		ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 5000,
	})
	waitFor(t, 2*time.Second, "域级授权进入确认中心", func() bool { return len(q.List(env.user)) == 1 })
	pendingID := q.List(env.user)[0].ID
	// 关闭扩展连接（模拟断线）。
	_ = ext.conn.Close()
	// pending 必须被取消移除；随后对该真实 pending id 的 decide 必须找不到（而非转成 allowed tombstone），且不产生授权审计。
	waitFor(t, 3*time.Second, "断线后待确认移除", func() bool { return len(q.List(env.user)) == 0 })
	if st, found := q.Decide(env.user, pendingID, true); found {
		t.Fatalf("断线后真实 pending id 不应还能被决定: %q", st)
	}
	if _, err := call.wait(t, 3*time.Second); err == nil {
		t.Fatal("断线后 Evaluate 应返回错误")
	}
	if grants := auditsByKind(env.audit.list(), AuditKindGrant); len(grants) != 0 {
		t.Fatalf("断线后不得写 browser_grant 授权成功审计: %+v", grants)
	}
	actions := auditsByKind(env.audit.list(), AuditKindAction)
	if len(actions) != 1 || actions[0].Outcome == OutcomeOK ||
		(actions[0].ErrorCode != CodeCancelled && actions[0].ErrorCode != CodeSessionClosed) {
		t.Fatalf("应有一条 cancelled/session_closed 的动作审计: %+v", actions)
	}
}
