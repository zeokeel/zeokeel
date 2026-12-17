import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

export const routes: RouteObject[] = [
  {
    id: 'me-notifications',
    path: 'me/notifications',
    ...lazyPage(
      () => import('./NotificationPage.tsx'),
      (m) => m.NotificationPage,
    ),
  },
]

export const nav: NavItem[] = [
  { key: 'notifications', group: 'main', label: 'notification.title', path: '/me/notifications', order: 10 },
]
