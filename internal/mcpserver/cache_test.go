package mcpserver

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func cacheRC(app string, snap int64, authz string, user uuid.UUID) *requestCtx {
	v := &EndpointView{Tools: crmTools("crm"), Stage: StageWrite, SnapshotNo: snap, AuthzKey: authz}
	return &requestCtx{app: app, principal: &contract.Principal{UserID: user}, view: v, tools: buildToolset(v, app, "app:crm:read")}
}

func TestServerCache_KeyedBySnapshotAndAuthz(t *testing.T) {
	e := newEnv(t)
	h := e.h
	a := h.serverFor(cacheRC("crm", 41, "roles:sales", testUser))
	if b := h.serverFor(cacheRC("crm", 41, "roles:sales", otherUser)); b != a {
		t.Fatal("同一快照、同一授权指纹应复用 *mcp.Server")
	}
	if b := h.serverFor(cacheRC("crm", 42, "roles:sales", testUser)); b == a {
		t.Fatal("快照号不同必须重新构建")
	}
	if b := h.serverFor(cacheRC("crm", 41, "roles:admin", testUser)); b == a {
		t.Fatal("授权指纹不同必须重新构建")
	}
	if b := h.serverFor(cacheRC("erp", 41, "roles:sales", testUser)); b == a {
		t.Fatal("端点不同必须重新构建")
	}
	// 没有授权指纹时按用户缓存
	c := h.serverFor(cacheRC("crm", 41, "", testUser))
	if d := h.serverFor(cacheRC("crm", 41, "", testUser)); d != c {
		t.Fatal("同一用户应复用")
	}
	if d := h.serverFor(cacheRC("crm", 41, "", otherUser)); d == c {
		t.Fatal("无授权指纹时不同用户不得共用")
	}
}

func TestServerCache_TTLAndSize(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	e := newEnv(t, func(o *Options) {
		o.Now = func() time.Time { return now }
		o.ServerCacheTTL = time.Minute
		o.ServerCacheSize = 2
	})
	h := e.h
	a := h.serverFor(cacheRC("crm", 1, "k", testUser))
	now = now.Add(59 * time.Second)
	if h.serverFor(cacheRC("crm", 1, "k", testUser)) != a {
		t.Fatal("未过期应命中")
	}
	now = now.Add(2 * time.Second)
	if h.serverFor(cacheRC("crm", 1, "k", testUser)) == a {
		t.Fatal("超过 TTL 应重建")
	}
	h.serverFor(cacheRC("crm", 2, "k", testUser))
	h.serverFor(cacheRC("crm", 3, "k", testUser)) // 超过容量，淘汰最久未用的（快照 1）
	if h.servers.len() != 2 || h.servers.get(keyOf(cacheRC("crm", 1, "k", testUser)), now) != nil {
		t.Fatalf("cache size = %d", h.servers.len())
	}
}

func TestServerCache_SharedServerUsesPerRequestPrincipal(t *testing.T) {
	e := newEnv(t)
	for _, tok := range []string{"t-write", "t-other", "t-write"} {
		cs := e.connect(t, "/mcp/apps/crm", tok, v2026, nil)
		if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "opportunity_query"}); err != nil {
			t.Fatal(err)
		}
	}
	e.reg.mu.Lock()
	users := slices.Clone(e.reg.users)
	e.reg.mu.Unlock()
	if !slices.Equal(users, []uuid.UUID{testUser, otherUser, testUser}) {
		t.Fatalf("principals = %v", users)
	}
	if e.h.servers.len() != 1 {
		t.Fatalf("cached servers = %d, want 1", e.h.servers.len())
	}
}

func TestServerCache_SnapshotChangedEvictsOldEntries(t *testing.T) {
	e := newEnv(t)
	h := e.h
	h.serverFor(cacheRC("crm", 41, "k", testUser))
	h.serverFor(cacheRC("erp", 7, "k", testUser))
	h.SnapshotChanged(t.Context(), "crm", 42)
	if h.servers.len() != 1 {
		t.Fatalf("cached servers = %d, want 1 (erp)", h.servers.len())
	}
}
