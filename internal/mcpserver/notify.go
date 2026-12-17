package mcpserver

import (
	"context"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// SnapshotChanged 处理应用快照变化（规格第 10.10.1 节）：cmd/zeokeel 收到 zeokeel_events 的
// snapshot_changed / dsl_published（第 4.3 节）后调用，所有实例都会收到。
// 丢弃该应用旧快照的缓存 *mcp.Server，并向本进程中该应用端点上打开的 subscriptions/listen
// 推送 notifications/tools/list_changed（SDK 的 NotifyToolListChanged）。
//
// v2：app 为应用引用，测试环境为 "<key>@test"，只影响测试端点 /mcp/apps/<key>/test 的缓存与会话。
func (h *Handler) SnapshotChanged(ctx context.Context, app string, snapshot int64) {
	key, env := splitRef(app)
	h.servers.evictBefore(key, env, snapshot)
	for _, s := range h.listeners.sessions(app) {
		if err := s.NotifyToolListChanged(ctx, nil); err != nil && h.opts.Logger != nil {
			h.opts.Logger.WarnContext(ctx, "推送工具列表变化失败", "app", app, "error", err)
		}
	}
}

// testRefSuffix 是测试环境应用引用的后缀（与 store.TestRefSuffix 相同）。
const testRefSuffix = "@test"

// splitRef 把应用引用拆为 key 与环境。
func splitRef(ref string) (string, contract.Env) {
	if k, ok := strings.CutSuffix(ref, testRefSuffix); ok {
		return k, contract.EnvTest
	}
	return ref, contract.EnvProd
}

// listenerKey 是 listen 会话的登记键：端点的应用引用（测试端点为 "<key>@test"）。
func listenerKey(rc *requestCtx) string {
	if rc.app != "" && rc.principal != nil && rc.principal.Env.IsTest() {
		return rc.app + testRefSuffix
	}
	return rc.app
}
