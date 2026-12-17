// View(dashboard) 页面（规格第 12.2 节路由 /apps/:app/views/:view、第 12.3.2 节）。
// 路由 views/:view 由 records 功能注册，ViewPage 已按 type 渲染仪表盘；DashboardRoute 用于单独嵌入（见 routes.tsx）。
import { DashboardPage, type UiManifest } from '@zeokeel/renderer'
import { useParams } from 'react-router'

/** isDashboardView：manifest 中的视图是否为仪表盘。 */
export function isDashboardView(m: UiManifest | undefined, view: string): boolean {
  const v = m?.views && Object.hasOwn(m.views, view) ? m.views[view] : undefined
  return v?.spec.type === 'dashboard'
}

export function DashboardRoute() {
  const { app = '', view = '' } = useParams()
  return <DashboardPage key={`${app}/${view}`} app={app} view={view} />
}
