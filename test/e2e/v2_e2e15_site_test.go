package e2e

// 第 17.3 节 e2e 15（站点外观与移动端）：修改 branding（主色、Logo、navLayout: top）→ 测试版站点立即生效、
// 正式版发布后生效；移动 UA 访问 /a/<key>/ 被 302 到 /m/a/<key>/；未登录访问站点 → 登录后回到原地址；
// 构建中应用对终端用户显示 "应用尚未发布"。
//
// 本文件断言 ui.manifest 的 app.branding（第 12.3.1 节）、移动端重定向（第 10.12 节）与构建中状态；
// 站点上的实际样式、登录 returnTo 跳转与 "应用尚未发布" 页面在 Playwright 中断言（WP8）。

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 1×1 透明 PNG。
const e2e15Logo = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

func brandingOf(t *testing.T, manifest map[string]any) map[string]any {
	t.Helper()
	a, _ := manifest["app"].(map[string]any)
	require.NotNil(t, a, "ui.manifest 缺少 app 字段（WP8）：%v", manifest)
	b, _ := a["branding"].(map[string]any)
	return b
}

func TestV2E2E15SiteBranding(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needInput(t, e.admin, "WP5", "", "platform.app.create", "stage")
	_, user := e.makeEndUser("user15")
	const app = "site15"
	e.createApp(e.admin, app, "站点", `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: site15, title: 站点}
spec:
  timezone: Asia/Shanghai
---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: note, title: 便签}
spec:
  titleField: title
  schema:
    type: object
    required: [title]
    properties:
      title: {type: string, title: 标题}
`)
	if b := brandingOf(t, e.callOK(e.admin, app+".ui.manifest", map[string]any{})); b != nil {
		assert.NotEqual(t, "top", b["navLayout"])
	}
	e.needCaps(t, e.admin, "WP1", app, app+".testenv.sync")
	e.callOK(e.admin, app+".testenv.sync", map[string]any{})
	e.waitTestEnv(e.admin, app, "创建并就绪", testEnvReady)

	t.Run("branding：测试版立即生效，正式版发布后生效", func(t *testing.T) {
		src := e.callOK(e.admin, app+".dsl.get", map[string]any{})["source"].(string)
		next := strings.Replace(src, "  timezone: Asia/Shanghai\n",
			"  timezone: Asia/Shanghai\n  branding:\n    primaryColor: '#1A7F4B'\n    navLayout: top\n    logo: "+e2e15Logo+"\n", 1)
		require.NotEqual(t, src, next)
		saved := e.callOK(e.admin, app+".dsl.draft.save", map[string]any{"source": next})
		require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
		e.waitTestEnv(e.admin, app, "同步 branding", testEnvReady)

		// testenv.get 的 inSync 读库；测试版快照经 zeokeel_events 异步刷新（第 4.3 节），等清单跟上再断言
		var tb map[string]any
		e.eventually(30*time.Second, "测试版清单出现新 branding", func() bool {
			tb = brandingOf(t, e.callTestOK(e.admin, app+".ui.manifest", map[string]any{}, ""))
			return tb != nil && tb["primaryColor"] == "#1A7F4B"
		})
		assert.Equal(t, "#1A7F4B", tb["primaryColor"])
		assert.Equal(t, "top", tb["navLayout"])
		assert.Equal(t, e2e15Logo, tb["logo"])
		pb := brandingOf(t, e.callOK(e.admin, app+".ui.manifest", map[string]any{}))
		assert.NotEqual(t, "top", pb["navLayout"], "正式版发布前不变")

		e.publishDraft(e.admin, app)
		e.eventually(30*time.Second, "正式版清单出现新 branding", func() bool {
			pb = brandingOf(t, e.callOK(e.admin, app+".ui.manifest", map[string]any{}))
			return pb != nil && pb["navLayout"] == "top"
		})
		assert.Equal(t, "top", pb["navLayout"], "发布后正式版生效")
	})

	t.Run("移动端 302", func(t *testing.T) {
		e.needRoute(t, "WP8", "/a/"+app+"/")
		// 只有嵌入了移动端构建（internal/web/dist/m，make web-build）的二进制才重定向；未构建前端时（CI 的 go test 作业）
		// /m/ 返回 503，此时跳过，由 Playwright real 套件（使用 make web-build 后的二进制）断言。
		if r := e.page("", "/m/", mobileUA); r.StatusCode == http.StatusServiceUnavailable {
			t.Skip("二进制未嵌入移动端构建（先 make web-build）")
		}
		resp := e.page(e.admin, "/a/"+app+"/notes?tab=1", mobileUA)
		require.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, "/m/a/"+app+"/notes?tab=1", resp.Header.Get("Location"), "保留查询串")
		assert.Contains(t, strings.Join(resp.Header.Values("Vary"), ","), "User-Agent")
		resp = e.page(e.admin, "/t/"+app+"/", mobileUA)
		require.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, "/m/t/"+app+"/", resp.Header.Get("Location"))
		resp = e.page(e.admin, "/a/"+app+"/", desktopUA)
		assert.NotEqual(t, http.StatusFound, resp.StatusCode, "桌面端不重定向")
	})

	t.Run("未登录访问站点", func(t *testing.T) {
		// 后端对站点路由做 SPA 回退（不要求会话）；"登录后回到原地址"（returnTo）由前端完成，在 Playwright 中断言。
		resp := e.page("", "/a/"+app+"/notes", desktopUA)
		assert.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, resp.StatusCode)
	})

	t.Run("构建中应用对终端用户", func(t *testing.T) {
		e.createDraftApp(e.admin, "draft15", "构建中", "", "")
		info := e.callOK(e.admin, "platform.app.get", map[string]any{"key": "draft15"})
		assert.Nil(t, info["launchedAt"], "构建中应用 launched_at 为空")
		// 终端用户：不是成员，构建中应用对其不可见；站点显示 "应用尚未发布"（Playwright）。
		code, _ := e.call(user, "draft15.ui.manifest", map[string]any{})
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, code)
		assert.Empty(t, items(t, e.callOK(user, "platform.app.list", map[string]any{})))
	})
}
