import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

// 保存的视图（第 12.9 节）：个人设置中的管理页面；表格上的选择与另存为由渲染器的 SavedViewsControl 提供。
export const routes: RouteObject[] = [
  {
    id: 'me-saved-views',
    path: 'me/saved-views',
    ...lazyPage(
      () => import('./SavedViewsPage.tsx'),
      (m) => m.SavedViewsPage,
    ),
  },
]

export const nav: NavItem[] = [
  { key: 'saved-views', group: 'me', label: 'savedViews.title', path: '/me/saved-views', order: 40 },
]
