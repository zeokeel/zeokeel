import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

// 企业机器人（第 23 章 5.7.5，ADR-394）：管理后台「集成」分组（shell/consoleNav.ts 的 bots → integration）。
const REQUIRES = { ability: 'admin.bots' } as const

export const routes: RouteObject[] = [
  {
    id: 'platform-admin-bots',
    path: 'admin/integrations/bots',
    handle: { requires: REQUIRES },
    ...lazyPage(
      () => import('./BotsPage.tsx'),
      (m) => m.BotsPage,
    ),
  },
  {
    id: 'platform-admin-bot-new',
    path: 'admin/integrations/bots/new',
    handle: { requires: REQUIRES },
    ...lazyPage(
      () => import('./BotWizardPage.tsx'),
      (m) => m.BotWizardPage,
    ),
  },
  {
    id: 'platform-admin-bot',
    path: 'admin/integrations/bots/:id',
    handle: { requires: REQUIRES },
    ...lazyPage(
      () => import('./BotDetailPage.tsx'),
      (m) => m.BotDetailPage,
    ),
  },
]

export const nav: NavItem[] = [
  {
    key: 'bots',
    group: 'platform-admin',
    label: 'bots.title',
    path: '/admin/integrations/bots',
    order: 48,
    requires: REQUIRES,
  },
]
