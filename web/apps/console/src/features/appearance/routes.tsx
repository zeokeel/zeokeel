import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

// 外观设置（第 12.10.7 节，ADR-438）：主题、背景、透明度；管理员另有全站默认背景。
export const routes: RouteObject[] = [
  {
    id: 'me-appearance',
    path: 'me/appearance',
    ...lazyPage(
      () => import('./AppearancePage.tsx'),
      (m) => m.AppearancePage,
    ),
  },
]

export const nav: NavItem[] = [
  { key: 'appearance', group: 'me', label: 'appearance.nav', path: '/me/appearance', order: 21 },
]
