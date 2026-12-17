package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 10.10.2 节（v2）：/mcp/apps/{app}/test 的受众为该端点 URL；Principal.Env = test；
// 正式版端点的 Principal.Env 恒为正式版。
func TestTestEnvEndpoint(t *testing.T) {
	e := newEnv(t)
	r := e.raw(t, "/mcp/apps/crm/test", "t-read", v2026, "tools/list", nil, nil)
	if r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	if got := e.tokens.lastResource(); got != publicURL+"/mcp/apps/crm/test" {
		t.Fatalf("resource = %q", got)
	}
	e.reg.mu.Lock()
	envs := append([]contract.Env(nil), e.reg.envs...)
	e.reg.envs = nil
	e.reg.mu.Unlock()
	if len(envs) == 0 || envs[len(envs)-1] != contract.EnvTest {
		t.Fatalf("测试端点的 Principal.Env：%v", envs)
	}
	r = e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tools/list", nil, nil)
	if r.status != 200 {
		t.Fatalf("status %d", r.status)
	}
	e.reg.mu.Lock()
	envs = e.reg.envs
	e.reg.mu.Unlock()
	if len(envs) == 0 || envs[len(envs)-1] != contract.EnvProd {
		t.Fatalf("正式版端点：%v", envs)
	}
	// 未认证时 WWW-Authenticate 指向测试端点的 PRM
	r = e.raw(t, "/mcp/apps/crm/test", "", v2026, "tools/list", nil, nil)
	if r.status != 401 || !strings.Contains(r.header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource/mcp/apps/crm/test") {
		t.Fatalf("%d %v", r.status, r.header)
	}
}

// v2：测试环境快照变化（SnapshotChanged 的 app 为 "<key>@test"）只通知测试端点的 listen 会话，正式版快照变化不通知测试端点。
func TestTestEnvSnapshotChangedNotifiesTestListeners(t *testing.T) {
	e := newEnv(t)
	got := make(chan struct{}, 4)
	cs := e.connect(t, "/mcp/apps/crm/test", "t-read", v2026, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { got <- struct{}{} },
	})
	defer cs.Close()
	waitFor(t, "listen 注册", func() bool { return e.h.listeners.count("crm@test") == 1 })
	e.h.SnapshotChanged(t.Context(), "crm", 42) // 正式版
	select {
	case <-got:
		t.Fatal("正式版快照变化不应通知测试端点")
	case <-time.After(100 * time.Millisecond):
	}
	e.h.SnapshotChanged(t.Context(), "crm@test", 7)
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("未收到测试端点的 notifications/tools/list_changed")
	}
}

// 测试环境快照变化只丢弃测试端点的缓存 *mcp.Server。
func TestTestEnvSnapshotChangedEvictsTestServers(t *testing.T) {
	c := newServerCache(time.Minute, 10)
	now := time.Now()
	c.put(serverKey{app: "crm", snapshot: 1}, nil, now)
	c.put(serverKey{app: "crm", env: contract.EnvTest, snapshot: 1}, nil, now)
	h := &Handler{servers: c, listeners: newListenerHub()}
	h.SnapshotChanged(t.Context(), "crm@test", 2)
	if c.len() != 1 {
		t.Fatalf("只丢弃测试端点的缓存：%d", c.len())
	}
	h.SnapshotChanged(t.Context(), "crm", 2)
	if c.len() != 0 {
		t.Fatalf("正式版缓存：%d", c.len())
	}
}
