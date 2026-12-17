import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { FeatureRouteHandle } from '../types.ts'

// 应用站点自有页面（第 12.2 节 SiteShell 路由表）：路径相对 /a/:app 与 /t/:app。
export const routes: RouteObject[] = [
  {
    id: 'site-notifications',
    path: 'notifications',
    ...lazyPage(
      () => import('./SitePages.tsx'),
      (m) => m.SiteNotificationsPage,
    ),
    handle: { frame: 'site' },
  },
  {
    id: 'site-me',
    path: 'me',
    ...lazyPage(
      () => import('./SitePages.tsx'),
      (m) => m.SiteMePage,
    ),
    handle: { frame: 'site' },
  },
]

const isSitePage = (r: RouteObject) => (r.handle as FeatureRouteHandle | undefined)?.shell === 'site'

const withId = (r: RouteObject, prefix: string): RouteObject => ({ ...r, id: `${prefix}${r.id}` }) as RouteObject

/**
 * 应用站点的两棵路由（同一 SPA 的 SiteShell，第 12.12 节）：/a/:app 为正式版，/t/:app 为测试版。
 * 子路由 = 站点自有页面（frame: site）+ 应用页面中声明 shell: 'site' 的项（对象、视图、审批、检索）；
 * 应用管理与 AI 助手等构建者页面不进入站点。路由 ID 全局唯一：应用页面在 /a 下加 "site:" 前缀
 * （原 ID 仍用于旧地址 /apps/:app），测试版一律加 "site-test:" 前缀。
 */
export function siteRouteTable(app: readonly RouteObject[], site: readonly RouteObject[] = []): RouteObject[] {
  const pages = app.filter(isSitePage)
  return [
    {
      id: 'site',
      path: '/a/:app',
      ...lazyPage(
        () => import('./SiteShell.tsx'),
        (m) => m.SiteShellProd,
      ),
      children: [...pages.map((r) => withId(r, 'site:')), ...site],
    },
    {
      id: 'site-test',
      path: '/t/:app',
      ...lazyPage(
        () => import('./SiteShell.tsx'),
        (m) => m.SiteShellTest,
      ),
      children: [...pages, ...site].map((r) => withId(r, 'site-test:')),
    },
  ]
}
