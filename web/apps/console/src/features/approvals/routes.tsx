import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

export const routes: RouteObject[] = [
  {
    id: 'approvals',
    path: 'approvals',
    ...lazyPage(
      () => import('./ApprovalCenterPage.tsx'),
      (m) => m.ApprovalCenterPage,
    ),
    handle: { frame: 'app', shell: 'site' },
  },
]

export const nav: NavItem[] = [
  {
    key: 'approvals',
    group: 'app',
    label: 'app.approvals',
    path: 'approvals',
    order: 10,
    requires: { capability: '{app}.approval.list_tasks' },
  },
]
