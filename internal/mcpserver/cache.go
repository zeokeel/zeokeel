package mcpserver

import (
	"container/list"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// serverKey 决定按请求构建的 *mcp.Server 能否复用（规格第 10.10.1 节）：端点、快照号、用户授权范围
// （注册表给出的授权指纹；没有时为用户 ID），以及影响工具定义的阶段、暴露方式与客户端是否声明 MCP Apps。
// OAuth scope 不影响工具列表（第 10.9.4 节），不进入键。
type serverKey struct {
	app      string
	env      contract.Env // v2：测试环境端点与正式版分开缓存
	snapshot int64
	authz    string
	stage    Stage
	exposure Exposure
	ui       bool
}

func keyOf(rc *requestCtx) serverKey {
	authz := rc.view.AuthzKey
	if authz == "" {
		authz = "user:" + rc.principal.UserID.String()
	}
	exp := rc.view.Exposure
	if exp == "" {
		exp = ExposureProgressive
	}
	return serverKey{app: rc.app, env: rc.principal.Env, snapshot: rc.view.SnapshotNo, authz: authz, stage: rc.view.Stage, exposure: exp, ui: rc.ui}
}

type cacheEntry struct {
	key     serverKey
	server  *mcp.Server
	expires time.Time
}

// serverCache 是带 TTL 的 LRU 缓存。缓存的 *mcp.Server 不持有请求状态：
// handler 一律从 ctx 取本次请求的 Principal 与视图（requestCtx）。
type serverCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	max   int
	ll    *list.List // 前端为最近使用
	items map[serverKey]*list.Element
}

func newServerCache(ttl time.Duration, max int) *serverCache {
	return &serverCache{ttl: ttl, max: max, ll: list.New(), items: map[serverKey]*list.Element{}}
}

func (c *serverCache) get(k serverKey, now time.Time) *mcp.Server {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[k]
	if !ok {
		return nil
	}
	e := el.Value.(*cacheEntry)
	if !now.Before(e.expires) {
		c.ll.Remove(el)
		delete(c.items, k)
		return nil
	}
	c.ll.MoveToFront(el)
	return e.server
}

func (c *serverCache) put(k serverKey, s *mcp.Server, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.ll.Remove(el)
	}
	c.items[k] = c.ll.PushFront(&cacheEntry{key: k, server: s, expires: now.Add(c.ttl)})
	for c.ll.Len() > c.max {
		last := c.ll.Back()
		c.ll.Remove(last)
		delete(c.items, last.Value.(*cacheEntry).key)
	}
}

// evictBefore 删除某端点快照号小于 snapshot 的条目。
func (c *serverCache) evictBefore(app string, env contract.Env, snapshot int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.items {
		if k.app == app && k.env == env && k.snapshot < snapshot {
			c.ll.Remove(el)
			delete(c.items, k)
		}
	}
}

func (c *serverCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// serverFor 返回本次请求使用的 *mcp.Server：命中缓存时复用，否则构建并缓存。
func (h *Handler) serverFor(rc *requestCtx) *mcp.Server {
	k := keyOf(rc)
	if s := h.servers.get(k, h.now()); s != nil {
		return s
	}
	s := h.buildServer(rc)
	h.servers.put(k, s, h.now())
	return s
}
