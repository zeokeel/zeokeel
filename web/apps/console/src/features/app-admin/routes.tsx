import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import { NavIndex } from '../NavIndex.tsx'
import { STUDIO_DEVELOP, STUDIO_MANAGE } from '../nav.ts'
import type { NavItem, NavRequires } from '../types.ts'

function AppAdminIndex() {
  return <NavIndex group="app-admin" title="appAdmin.title" />
}

/** 应用管理入口对应用 admin 显示：任一应用管理能力可调用即可（第 8.11 节）。 */
export const APP_ADMIN_CAPS = [
  '{app}.dsl.get',
  '{app}.migration.list',
  '{app}.role.list',
  '{app}.trash.list',
  '{app}.secret.list',
] as const

// 页面按需加载（第 12.2 节）：DSL 编辑器（Monaco）、迁移等只在打开对应页面时下载
const studio = (
  id: string,
  path: string,
  page: ReturnType<typeof lazyPage>,
  requires: NavRequires = STUDIO_DEVELOP,
): RouteObject => ({
  id,
  path,
  ...page,
  handle: { frame: 'studio', requires },
})

// v1 应用管理页面在 v2 构建工作室中的位置（第 12.2 节；旧地址 /apps/:app/admin/* 由控制台重定向）。
export const routes: RouteObject[] = [
  studio(
    'app-admin-dsl',
    'advanced/dsl',
    lazyPage(
      () => import('./DslPage.tsx'),
      (m) => m.DslPage,
    ),
  ),
  studio(
    'app-admin-drift',
    'advanced/drift',
    lazyPage(
      () => import('./DriftPage.tsx'),
      (m) => m.DriftPage,
    ),
  ),
  studio(
    'app-admin-trash',
    'advanced/trash',
    lazyPage(
      () => import('./TrashPage.tsx'),
      (m) => m.TrashPage,
    ),
  ),
  studio(
    'app-admin',
    'advanced/*',
    lazyPage(
      async () => AppAdminIndex,
      (c) => c,
    ),
  ),
  studio(
    'app-admin-migrations',
    'versions',
    lazyPage(
      () => import('./migration/MigrationPage.tsx'),
      (m) => m.MigrationListPage,
    ),
  ),
  studio(
    'app-admin-migration',
    'versions/:id',
    lazyPage(
      () => import('./migration/MigrationPage.tsx'),
      (m) => m.MigrationPage,
    ),
  ),
  studio(
    'app-admin-roles',
    'roles',
    lazyPage(
      () => import('./RolesPage.tsx'),
      (m) => m.RolesPage,
    ),
    STUDIO_MANAGE,
  ),
  studio(
    'app-admin-settings',
    'settings',
    lazyPage(
      () => import('./AppSettingsPage.tsx'),
      (m) => m.AppSettingsPage,
    ),
  ),
  studio(
    'app-admin-secrets',
    'settings/secrets',
    lazyPage(
      () => import('./SecretsPage.tsx'),
      (m) => m.SecretsPage,
    ),
  ),
  studio(
    'app-admin-inbound',
    'settings/inbound',
    lazyPage(
      () => import('./InboundPage.tsx'),
      (m) => m.InboundPage,
    ),
  ),
  studio(
    'app-admin-bi',
    'settings/bi',
    lazyPage(
      () => import('./BiPage.tsx'),
      (m) => m.BiPage,
    ),
  ),
]

const STUDIO_PATH: Record<string, string> = {
  dsl: 'advanced/dsl',
  migrations: 'versions',
  drift: 'advanced/drift',
  roles: 'roles',
  trash: 'advanced/trash',
  settings: 'settings',
  secrets: 'settings/secrets',
  inbound: 'settings/inbound',
  bi: 'settings/bi',
}

const item = (key: string, label: string, order: number, capability: string): NavItem => ({
  key,
  group: 'app-admin',
  label,
  path: STUDIO_PATH[key] ?? key,
  order,
  requires: { capability },
})

export const nav: NavItem[] = [
  {
    key: 'admin',
    group: 'app',
    label: 'app.appAdmin',
    path: 'admin',
    order: 90,
    requires: { capability: APP_ADMIN_CAPS },
  },
  item('dsl', 'appAdmin.dsl', 10, '{app}.dsl.get'),
  item('migrations', 'appAdmin.migrations', 20, '{app}.migration.list'),
  item('drift', 'drift.title', 25, '{app}.migration.drift_check'),
  item('roles', 'appRoles.title', 30, '{app}.role.list'),
  item('trash', 'trash.title', 40, '{app}.trash.list'),
  item('settings', 'appSettings.title', 50, '{app}.dsl.get'),
  item('secrets', 'secrets.title', 60, '{app}.secret.list'),
  item('inbound', 'inbound.title', 65, '{app}.inbound.list'),
  item('bi', 'bi.title', 70, '{app}.bi.credentials.reset'),
]
