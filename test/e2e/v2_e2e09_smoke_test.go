package e2e

// 第 17.3 节 e2e 9（冒烟）：以平台管理员、应用构建者、终端用户三种身份遍历控制台与应用站点的全部固定路由
// （第 12.2 节）；工作台在 0 个应用与 12 个应用时都正常渲染。
//
// 本文件覆盖 HTTP 与能力层：每个固定路由由后端以 SPA 回退应答（不是 404，不缓存，第 10.12 节）；工作台与门户
// 使用的能力（platform.app.list、platform.template.list 等）对三种身份都返回 200 且结构正确。
// 浏览器层面的 "无未捕获异常、无控制台错误、无 CSP 违规" 在 Playwright 用例 tests/real 中断言（WP6）。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// consoleRoutes 是第 12.2 节控制台的固定路由（:app 以 key 代入，:name 以模板名代入）。
func consoleRoutes(app, template string) []string {
	return []string{
		"/", "/new", "/new?mode=steps", "/templates", "/templates/" + template,
		"/studio/" + app, "/studio/" + app + "/build", "/studio/" + app + "/model", "/studio/" + app + "/flows",
		"/studio/" + app + "/pages", "/studio/" + app + "/roles", "/studio/" + app + "/test", "/studio/" + app + "/publish",
		"/studio/" + app + "/versions", "/studio/" + app + "/settings/basic", "/studio/" + app + "/advanced/dsl",
	}
}

// siteRoutes 是第 12.12 节应用站点的固定路由（正式版与测试版）。
func siteRoutes(app string) []string {
	return []string{"/a/" + app + "/", "/t/" + app + "/"}
}

// smokeRoutes 断言每个路由都由后端应答（SPA 回退：200，或未构建前端时 503），不是 404。
func (e *v2env) smokeRoutes(t *testing.T, sid string, routes []string) {
	t.Helper()
	for _, r := range routes {
		resp := e.page(sid, r, desktopUA)
		assert.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, resp.StatusCode, "路由 %s", r)
		if resp.StatusCode == http.StatusOK {
			assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html"), "路由 %s 应回退到 index.html", r)
			assert.Contains(t, []string{"no-store", "no-cache"}, resp.Header.Get("Cache-Control"), "路由 %s 的回退不缓存", r)
		}
	}
}

func TestV2E2E09Smoke(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needCaps(t, e.admin, "WP5", "", "platform.template.list")
	e.needRoute(t, "WP8", "/studio/x")

	_, builder := e.makeBuilder("builder9")
	_, user := e.makeEndUser("user9")
	who := map[string]string{"平台管理员": e.admin, "应用构建者": builder, "终端用户": user}

	t.Run("0 个应用", func(t *testing.T) {
		for name, sid := range who {
			list := e.callOK(sid, "platform.app.list", map[string]any{})
			assert.Empty(t, items(t, list), "%s 看到的应用", name)
			e.smokeRoutes(t, sid, []string{"/", "/new", "/templates"})
		}
	})

	// 12 个模板各建一个应用（第 14.8 节）。
	tpls := items(t, e.callOK(e.admin, "platform.template.list", map[string]any{}))
	if len(tpls) < 12 {
		t.Skipf("等待 WP9：模板目录只有 %d 个模板（应为 12 个）", len(tpls))
	}
	for i, tp := range tpls[:12] {
		name := tp["name"].(string)
		e.confirm(e.admin, "platform.app.create", map[string]any{"key": fmt.Sprintf("s%02d", i), "name": tp["title"], "template": name})
	}
	for i := range 12 {
		key := fmt.Sprintf("s%02d", i)
		e.eventually(180*time.Second, "应用 "+key+" 变为 active", func() bool {
			_, out := e.call(e.admin, "platform.app.get", map[string]any{"key": key})
			return out["status"] == "active"
		})
	}

	t.Run("12 个应用", func(t *testing.T) {
		list := e.callOK(e.admin, "platform.app.list", map[string]any{})
		assert.Len(t, items(t, list), 12)
		for _, it := range items(t, list) {
			assert.NotNil(t, it["myAccess"], "app.list 的 v2 字段 myAccess（WP5）：%v", it)
		}
		// 构建者看不到他人应用（第 8.11 节），终端用户没有任何应用角色。
		assert.Empty(t, items(t, e.callOK(builder, "platform.app.list", map[string]any{})))
		assert.Empty(t, items(t, e.callOK(user, "platform.app.list", map[string]any{})))
		e.smokeRoutes(t, e.admin, consoleRoutes("s00", tpls[0]["name"].(string)))
		e.smokeRoutes(t, e.admin, siteRoutes("s00"))
		e.smokeRoutes(t, builder, []string{"/", "/new", "/templates"})
		e.smokeRoutes(t, user, append([]string{"/"}, siteRoutes("s00")...))
	})

	t.Run("构建者的应用", func(t *testing.T) {
		e.needInput(t, builder, "WP5", "", "platform.app.create", "stage")
		e.createDraftApp(builder, "b9", "构建者应用", "", "")
		list := items(t, e.callOK(builder, "platform.app.list", map[string]any{}))
		require.Len(t, list, 1)
		assert.Equal(t, "b9", list[0]["key"])
		e.smokeRoutes(t, builder, consoleRoutes("b9", tpls[0]["name"].(string)))
	})
}
