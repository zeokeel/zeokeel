package mcpserver

import (
	"context"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const methodSubscriptionsListen = "subscriptions/listen"

// listenerHub 记录本进程中各端点打开的 subscriptions/listen 会话（SDK 的订阅表只在单个 *mcp.Server 内，
// 而 *mcp.Server 按请求构建或缓存，所以按端点另行登记）。
type listenerHub struct {
	mu    sync.Mutex
	byApp map[string]map[*mcp.ServerSession]int
}

func newListenerHub() *listenerHub {
	return &listenerHub{byApp: map[string]map[*mcp.ServerSession]int{}}
}

func (l *listenerHub) add(app string, s *mcp.ServerSession) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byApp[app] == nil {
		l.byApp[app] = map[*mcp.ServerSession]int{}
	}
	l.byApp[app][s]++
}

func (l *listenerHub) remove(app string, s *mcp.ServerSession) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byApp[app][s]--; l.byApp[app][s] <= 0 {
		delete(l.byApp[app], s)
	}
	if len(l.byApp[app]) == 0 {
		delete(l.byApp, app)
	}
}

func (l *listenerHub) sessions(app string) []*mcp.ServerSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*mcp.ServerSession, 0, len(l.byApp[app]))
	for s := range l.byApp[app] {
		out = append(out, s)
	}
	return out
}

func (l *listenerHub) count(app string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.byApp[app])
}

// trackListens 是接收中间件：subscriptions/listen 在挂起期间登记到 listenerHub。
func (h *Handler) trackListens(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != methodSubscriptionsListen {
			return next(ctx, method, req)
		}
		rc, ok := requestFrom(ctx)
		ss, isServer := req.GetSession().(*mcp.ServerSession)
		if ok && isServer {
			h.listeners.add(listenerKey(rc), ss)
			defer h.listeners.remove(listenerKey(rc), ss)
		}
		return next(ctx, method, req)
	}
}
