import { ZkNavigationProvider } from '@zeokeel/ui'
import { App as AntApp } from 'antd'
import { Outlet, type RouteObject, useNavigate } from 'react-router'
import { type CollectedFeatures, features as collected } from './features/index.ts'
import { lazyPage } from './features/lazy.tsx'
import { siteRouteTable } from './features/site/routes.tsx'
import { DocumentTitle } from './shell/DocumentTitle.tsx'
import { ConsoleNotFound, LegacyRedirect, StudioFallbackOverview, TemplatesFallbackPage } from './shell/pages.tsx'
import { withRouteErrors } from './shell/RouteError.tsx'
import { guardRoute } from './shell/RouteGuard.tsx'

/**
 * 根路由：在路由上下文内再提供一层 antd App，使 App.useApp() 的 message / notification / modal
 * 渲染在 RouterProvider 之内（其内容中的 <Link> 需要路由上下文）；同时让 @zeokeel/ui 组件的站内链接走单页导航。
 */
export function RouterScopedApp() {
  const navigate = useNavigate()
  return (
    <ZkNavigationProvider navigate={(to) => void navigate(to)}>
      <AntApp component={false}>
        <DocumentTitle />
        <Outlet />
      </AntApp>
    </ZkNavigationProvider>
  )
}

/**
 * buildRouteTable：固定的外壳路由（第 12.2 节）+ 各功能目录导出的路由（features/*\/routes.tsx，见 features/README.md）。
 * - 无框架：登录、确认、授权页，以及应用站点（/a/:app、/t/:app，由 site 功能以 SiteShell 挂载）；
 * - 统一外壳（features/assistant/AiShell.tsx，ADR-424，按需加载）：AI 对话、我的应用、模板库、新建向导、
 *   构建工作室（/studio/:app）、管理后台、个人设置；
 * - v1 旧地址 /apps/:app/* 一律重定向（第 12.2 节）。
 * 应用和对象作为路由参数；路由表中不出现具体应用或对象名（第 12.1 节）。
 */
export function buildRouteTable(f: CollectedFeatures): RouteObject[] {
  // 每一层路由都有错误边界（ADR-260）：渲染异常显示业务化错误页，外壳保留
  return withRouteErrors([{ id: 'root', Component: RouterScopedApp, children: frameRoutes(f) }])
}

function frameRoutes(f: CollectedFeatures): RouteObject[] {
  // 受限页面（handle.requires）经路由守卫挂载：不满足时显示 "无权访问"，不挂载页面（第 12.11.5 节）
  const studio = f.studio.map(guardRoute)
  const shell = f.shell.map(guardRoute)
  const studioChildren = studio.some((r) => r.index)
    ? studio
    : [{ id: 'studio-overview', index: true, Component: StudioFallbackOverview }, ...studio]
  const fallbacks: RouteObject[] = f.shell.some((r) => r.path === 'templates')
    ? []
    : [{ id: 'templates-fallback', path: 'templates', Component: TemplatesFallbackPage }]
  return [
    ...f.bare,
    ...siteRouteTable(f.app, f.site),
    {
      id: 'shell',
      path: '/',
      ...lazyPage(
        () => import('./features/assistant/AiShell.tsx'),
        (m) => m.AiShellLayout,
      ),
      children: [
        { id: 'legacy-apps', path: 'apps/:app/*', Component: LegacyRedirect },
        { id: 'studio', path: 'studio/:app', Component: f.studioLayout ?? Outlet, children: studioChildren },
        ...shell,
        ...fallbacks,
        { id: 'not-found', path: '*', Component: ConsoleNotFound },
      ],
    },
  ]
}

export const routeTable: RouteObject[] = buildRouteTable(collected)
