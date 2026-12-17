import { matchRoutes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { routeModules } from './features/index.ts'
import { RouterScopedApp, routeTable } from './routes.tsx'

/** frame: app 的页面不再直接挂载（站点页面由 site 功能以 site: 前缀重新挂载）。 */
function isAppFrame(r: import('react-router').RouteObject): boolean {
  return (r.handle as { frame?: string } | undefined)?.frame === 'app'
}

function pageOf(path: string): string | undefined {
  const m = matchRoutes(routeTable, path)
  return m?.at(-1)?.route.id
}

describe('路由表（第 12.2 节）', () => {
  it.each([
    ['/', 'workbench'],
    ['/apps', 'my-apps'],
    ['/login', 'login'],
    // v1 旧地址：一律经重定向页（第 12.2 节）
    ['/apps/crm', 'legacy-apps'],
    ['/apps/crm/objects/opportunity/0193a1b2', 'legacy-apps'],
    ['/apps/crm/admin/dsl', 'legacy-apps'],
    ['/apps/crm/assistant', 'legacy-apps'],
    // 构建工作室（/studio/:app）：v1 应用管理页面的新位置
    ['/studio/crm', 'studio-overview'],
    ['/studio/crm/advanced/dsl', 'app-admin-dsl'],
    ['/studio/crm/advanced/drift', 'app-admin-drift'],
    ['/studio/crm/advanced/trash', 'app-admin-trash'],
    ['/studio/crm/versions', 'app-admin-migrations'],
    ['/studio/crm/versions/mig_1', 'app-admin-migration'],
    ['/studio/crm/roles', 'app-admin-roles'],
    ['/studio/crm/settings', 'app-admin-settings'],
    ['/studio/crm/settings/secrets', 'app-admin-secrets'],
    ['/studio/crm/settings/inbound', 'app-admin-inbound'],
    ['/studio/crm/settings/bi', 'app-admin-bi'],
    ['/studio/crm/model', 'app-admin-modeling'],
    ['/studio/crm/model/customer', 'app-admin-modeling'],
    ['/studio/crm/flows/big_deal', 'studio-flows'],
    ['/studio/crm/build', 'studio-build'],
    ['/studio/crm/flows', 'studio-flows'],
    ['/studio/crm/pages', 'studio-pages'],
    ['/studio/crm/test', 'studio-test'],
    ['/studio/crm/publish', 'studio-publish'],
    ['/studio/crm/runs', 'studio-runs'],
    ['/new', 'new-app'],
    ['/templates', 'templates'],
    ['/templates/crm', 'template-detail'],
    ['/admin', 'platform-admin'],
    // 未知的管理后台地址显示 404（第八轮审计：此前静默渲染管理首页）
    ['/admin/does-not-exist', 'platform-admin-not-found'],
    ['/admin/apps', 'platform-admin-apps'],
    ['/admin/users', 'platform-admin-users'],
    ['/admin/departments', 'platform-admin-departments'],
    ['/admin/settings', 'platform-admin-settings'],
    ['/admin/models', 'platform-admin-ai'],
    ['/admin/models/billing', 'platform-admin-billing'],
    ['/admin/models/usage', 'platform-admin-usage'],
    ['/admin/login-methods', 'admin-login-methods'],
    ['/admin/enterprise-apps', 'legacy-admin-enterprise-apps'],
    // 旧地址经跳转页（ADR-421）
    ['/admin/ai', 'legacy-admin-ai'],
    ['/admin/usage', 'legacy-admin-usage'],
    ['/admin/integrations/apps', 'legacy-admin-integrations-apps'],
    ['/me/notifications', 'me-notifications'],
    ['/confirm/c1', 'confirm'],
    ['/consent/r1', 'consent'],
    ['/me', 'me'],
    ['/me/security', 'me-security'],
    ['/me/preferences', 'me-preferences'],
    ['/me/consents', 'me-consents'],
    ['/me/jobs', 'me-jobs'],
    ['/me/other', 'me'],
    ['/admin/groups', 'platform-admin-groups'],
    ['/admin/federation', 'platform-admin-federation'],
    ['/me/connections', 'me-connections'],
    ['/federation/callback', 'federation-callback'],
    ['/admin/idp', 'legacy-admin-idp'],
    ['/admin/oauth-clients', 'platform-admin-oauth-clients'],
    ['/admin/roles', 'platform-admin-roles'],
    ['/admin/audit', 'platform-admin-audit'],
    ['/admin/jobs', 'platform-admin-jobs'],
    ['/admin/system', 'platform-admin-system'],
    ['/admin/mcp', 'platform-admin-mcp'],
    ['/admin/browser', 'platform-admin-browser'],
    ['/admin/skills', 'platform-admin-skills'],
    ['/admin/runtime', 'platform-admin-runtime'],
    ['/admin/billing', 'legacy-admin-billing'],
    ['/me/browser', 'me-browser'],
    ['/me/skills', 'me-skills'],
    ['/me/usage', 'me-usage'],
    ['/assistant', 'assistant'],
    ['/assistant/tasks', 'assistant-tasks'],
    ['/assistant/tasks/task-1', 'assistant-task'],
    ['/assistant/files', 'assistant-files'],
  ])('%s → %s', (path, id) => {
    expect(pageOf(path)).toBe(id)
  })

  it('构建工作室页面在控制台外壳的 studio 路由下（第 12.11.3 节）', () => {
    for (const path of ['/studio/crm', '/studio/crm/advanced/dsl', '/studio/crm/versions/m1']) {
      const chain = matchRoutes(routeTable, path)?.map((m) => m.route.id) ?? []
      expect(chain).toContain('shell')
      expect(chain).toContain('studio')
    }
  })

  it('不再挂载 v1 的应用框架（/apps/:app 只做重定向）', () => {
    for (const path of ['/apps/crm', '/apps/crm/views/v', '/apps/crm/approvals']) {
      expect(matchRoutes(routeTable, path)?.map((m) => m.route.id)).not.toContain('app')
    }
  })

  it('功能目录的路由由 import.meta.glob 自动收集（features/*/routes.tsx）', () => {
    expect(Object.keys(routeModules).length).toBeGreaterThan(5)
    const ids = JSON.stringify(routeTable, (_k, v: unknown) => (typeof v === 'function' ? undefined : v))
    for (const mod of Object.values(routeModules))
      for (const r of mod.routes) if (!isAppFrame(r)) expect(ids).toContain(`"${r.id}"`)
  })

  it('未知路径落到 404 页', () => {
    expect(pageOf('/nope/x')).toBe('not-found')
  })

  it('路由表中不出现具体应用或对象名（第 12.1 节）', () => {
    const json = JSON.stringify(routeTable, (_k, v: unknown) => (typeof v === 'function' ? undefined : v))
    expect(json).not.toMatch(/crm|opportunity|customer/)
  })

  it('所有页面都在根路由的 antd App 之内：message / modal 中的 Link 有路由上下文（否则新建应用后白屏）', () => {
    expect(routeTable).toHaveLength(1)
    expect(routeTable[0]?.id).toBe('root')
    expect(routeTable[0]?.Component).toBe(RouterScopedApp)
    for (const path of ['/', '/login', '/admin/apps', '/apps/crm', '/confirm/c1']) {
      expect(matchRoutes(routeTable, path)?.[0]?.route.id).toBe('root')
    }
  })

  it('按需加载（lazy）的路由提供 HydrateFallback（直接打开该地址时不报 React Router 警告）', () => {
    const walk = (rs: import('react-router').RouteObject[]): import('react-router').RouteObject[] =>
      rs.flatMap((r) => [r, ...walk(r.children ?? [])])
    const lazy = walk(routeTable).filter((r) => r.lazy)
    expect(lazy.length).toBeGreaterThan(0)
    for (const r of lazy) expect(r.HydrateFallback, r.id).toBeTruthy()
  })

  it('首屏（登录页、工作台）之外的功能页面一律按需加载（第 12.2 节：首屏只下载登录与工作台）', () => {
    const walk = (rs: import('react-router').RouteObject[]): import('react-router').RouteObject[] =>
      rs.flatMap((r) => [r, ...walk(r.children ?? [])])
    // 首屏页面与外壳内置的轻量兜底页（重定向、404、入口页）可以直接打包进入口
    const eager = new Set(['login', 'confirm', 'consent', 'workbench', 'workbench-legacy'])
    const fromFeatures = new Set(Object.values(routeModules).flatMap((m) => m.routes.map((r) => r.id)))
    const pages = walk(routeTable).filter((r) => {
      const id = (r.id ?? '').replace(/^site(-test)?:/, '')
      // 只分组子路由、本身不渲染任何东西的容器路由（如 /assistant，外壳由根路由提供）不算页面
      const container = r.children !== undefined && !r.Component && !r.element && !r.lazy
      return fromFeatures.has(id) && !eager.has(id) && !container
    })
    expect(pages.length).toBeGreaterThan(30)
    for (const r of pages) {
      expect(r.lazy, r.id).toBeTruthy()
      expect(r.Component, r.id).toBeFalsy()
    }
    // 统一外壳与应用站点外壳同样按需加载（渲染器、图表只在打开应用时下载，ADR-424）
    for (const id of ['shell', 'site', 'site-test']) {
      const r = walk(routeTable).find((x) => x.id === id)
      expect(r?.lazy, id).toBeTruthy()
    }
  })
})
