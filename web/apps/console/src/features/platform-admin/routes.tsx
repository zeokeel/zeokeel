import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import { NavIndex } from '../NavIndex.tsx'
import type { NavItem, NavRequires } from '../types.ts'
import { LEGACY_ADMIN_PATHS, LOGIN_METHODS_PATH } from './adminPaths.ts'

function AdminIndex() {
  return <NavIndex group="platform-admin" title="admin.title" />
}

/**
 * 平台管理页面的访问条件（第 8.11 节 "平台权限集"，ADR-232）：导航项与路由守卫共用同一份，
 * 不满足时路由守卫显示 "无权访问"，不挂载页面、不发出管理类请求（第 12.11.5 节）。
 */
export const ADMIN_REQUIRES = {
  apps: { ability: 'admin.apps' },
  users: { ability: 'admin.users' },
  departments: { ability: 'admin.departments' },
  companies: { ability: 'admin.companies' },
  calendars: { ability: 'admin.calendars' },
  positions: { ability: 'admin.positions' },
  handover: { ability: 'admin.handover' },
  settings: { ability: 'admin.settings' },
  ai: { ability: 'admin.ai' },
  groups: { ability: 'admin.groups' },
  idp: { ability: 'admin.idp' },
  'oauth-clients': { ability: 'admin.oauth' },
  roles: { ability: 'admin.roles' },
  audit: { ability: 'admin.audit' },
  jobs: { ability: 'admin.jobs' },
  system: { ability: 'admin.system' },
  announce: { ability: 'admin.announce' },
  mcp: { ability: 'admin.mcp' },
  browser: { ability: 'admin.browser' },
  skills: { ability: 'admin.skills' },
  runtime: { ability: 'admin.runtime' },
  assistant: { ability: 'admin.assistant' },
  usage: { ability: 'admin.usage' },
  billing: { ability: 'admin.billing' },
  // 模型与计费（ADR-421）：模型、计费与用量、部门用量任一可见即可进入
  models: { ability: ['admin.ai', 'admin.billing', 'admin.usage'] },
} as const satisfies Record<string, NavRequires>

/** 旧地址：只是跳转，与功能页一样按需注册。 */
function legacyRoute(from: string): RouteObject {
  return {
    id: `legacy-${from.replaceAll('/', '-')}`,
    path: from,
    ...lazyPage(
      () => import('./LegacyAdminRedirect.tsx'),
      (m) => m.LegacyAdminRedirect,
    ),
  }
}

// 平台管理页面按需加载（第 12.2 节）：只有管理员会打开，不进入首屏

export const routes: RouteObject[] = [
  {
    id: 'platform-admin-apps',
    path: 'admin/apps',
    handle: { requires: ADMIN_REQUIRES.apps, about: 'accessDenied.about.apps' },
    ...lazyPage(
      () => import('./AppsHub.tsx'),
      (m) => m.AppsPage,
    ),
  },
  // /apps 与 /admin/apps 是同一个应用页（ADR-486），默认视图不同；/apps 人人可进，内容按权限裁剪
  {
    id: 'my-apps',
    path: 'apps',
    ...lazyPage(
      () => import('./AppsHub.tsx'),
      (m) => m.MyAppsPage,
    ),
  },
  {
    id: 'platform-admin-users',
    path: 'admin/users',
    handle: { requires: ADMIN_REQUIRES.users, about: 'accessDenied.about.users' },
    ...lazyPage(
      () => import('./UsersPage.tsx'),
      (m) => m.UsersPage,
    ),
  },
  {
    id: 'platform-admin-departments',
    path: 'admin/departments',
    handle: { requires: ADMIN_REQUIRES.departments, about: 'accessDenied.about.departments' },
    ...lazyPage(
      () => import('./DepartmentsPage.tsx'),
      (m) => m.DepartmentsPage,
    ),
  },
  {
    id: 'platform-admin-companies',
    path: 'admin/companies',
    handle: { requires: ADMIN_REQUIRES.companies },
    ...lazyPage(
      () => import('./CompaniesPage.tsx'),
      (m) => m.CompaniesPage,
    ),
  },
  {
    id: 'platform-admin-calendars',
    path: 'admin/calendars',
    handle: { requires: ADMIN_REQUIRES.calendars },
    ...lazyPage(
      () => import('./CalendarsPage.tsx'),
      (m) => m.CalendarsPage,
    ),
  },
  {
    id: 'platform-admin-positions',
    path: 'admin/positions',
    handle: { requires: ADMIN_REQUIRES.positions },
    ...lazyPage(
      () => import('./PositionsPage.tsx'),
      (m) => m.PositionsPage,
    ),
  },
  {
    id: 'platform-admin-handover',
    path: 'admin/handover',
    handle: { requires: ADMIN_REQUIRES.handover },
    ...lazyPage(
      () => import('./HandoverPage.tsx'),
      (m) => m.HandoverPage,
    ),
  },
  {
    id: 'platform-admin-settings',
    path: 'admin/settings',
    handle: { requires: ADMIN_REQUIRES.settings },
    ...lazyPage(
      () => import('./SettingsPage.tsx'),
      (m) => m.SettingsPage,
    ),
  },
  {
    // 模型与计费的入口与 "模型" 页签：有 admin.ai 时为 AI 模型页，否则跳到第一个能看的页签（ADR-421）
    id: 'platform-admin-ai',
    path: 'admin/models',
    handle: { requires: ADMIN_REQUIRES.models },
    ...lazyPage(
      () => import('./ModelsHome.tsx'),
      (m) => m.ModelsHome,
    ),
  },
  {
    id: 'platform-admin-groups',
    path: 'admin/groups',
    handle: { requires: ADMIN_REQUIRES.groups, about: 'accessDenied.about.groups' },
    ...lazyPage(
      () => import('./GroupsPage.tsx'),
      (m) => m.GroupsPage,
    ),
  },
  {
    // 登录方式（ADR-421）：账号密码、飞书 / 钉钉 / 企业微信（凭据与 "这份凭据还用于"）、单点登录、LDAP
    id: 'admin-login-methods',
    path: 'admin/login-methods',
    handle: { requires: ADMIN_REQUIRES.idp },
    ...lazyPage(
      () => import('./LoginMethodsPage.tsx'),
      (m) => m.LoginMethodsPage,
    ),
  },
  {
    id: 'platform-admin-oauth-clients',
    path: 'admin/oauth-clients',
    handle: { requires: ADMIN_REQUIRES['oauth-clients'] },
    ...lazyPage(
      () => import('./OAuthClientsPage.tsx'),
      (m) => m.OAuthClientsPage,
    ),
  },
  {
    id: 'platform-admin-roles',
    path: 'admin/roles',
    handle: { requires: ADMIN_REQUIRES.roles, about: 'accessDenied.about.roles' },
    ...lazyPage(
      () => import('./PlatformRolesPage.tsx'),
      (m) => m.PlatformRolesPage,
    ),
  },
  {
    id: 'platform-admin-audit',
    path: 'admin/audit',
    handle: { requires: ADMIN_REQUIRES.audit, about: 'accessDenied.about.audit' },
    ...lazyPage(
      () => import('./AuditPage.tsx'),
      (m) => m.AuditPage,
    ),
  },
  {
    id: 'platform-admin-jobs',
    path: 'admin/jobs',
    handle: { requires: ADMIN_REQUIRES.jobs },
    ...lazyPage(
      () => import('./JobsPage.tsx'),
      (m) => m.JobsPage,
    ),
  },
  {
    id: 'platform-admin-system',
    path: 'admin/system',
    handle: { requires: ADMIN_REQUIRES.system },
    ...lazyPage(
      () => import('./SystemStatusPage.tsx'),
      (m) => m.SystemStatusPage,
    ),
  },
  {
    id: 'platform-admin-announce',
    path: 'admin/announce',
    handle: { requires: ADMIN_REQUIRES.announce },
    ...lazyPage(
      () => import('./AnnouncePage.tsx'),
      (m) => m.AnnouncePage,
    ),
  },
  {
    id: 'platform-admin-mcp',
    path: 'admin/mcp',
    handle: { requires: ADMIN_REQUIRES.mcp, about: 'accessDenied.about.mcp' },
    ...lazyPage(
      () => import('./McpPage.tsx'),
      (m) => m.McpPage,
    ),
  },
  {
    id: 'platform-admin-browser',
    path: 'admin/browser',
    handle: { requires: ADMIN_REQUIRES.browser },
    ...lazyPage(
      () => import('./BrowserPolicyPage.tsx'),
      (m) => m.BrowserPolicyPage,
    ),
  },
  {
    id: 'platform-admin-skills',
    path: 'admin/skills',
    handle: { requires: ADMIN_REQUIRES.skills, about: 'accessDenied.about.skills' },
    ...lazyPage(
      () => import('./SkillsAdminPage.tsx'),
      (m) => m.SkillsAdminPage,
    ),
  },
  {
    id: 'platform-admin-runtime',
    path: 'admin/runtime',
    handle: { requires: ADMIN_REQUIRES.runtime },
    ...lazyPage(
      () => import('./RuntimePage.tsx'),
      (m) => m.RuntimePage,
    ),
  },
  {
    id: 'platform-admin-assistant',
    path: 'admin/assistant',
    handle: { requires: ADMIN_REQUIRES.assistant },
    ...lazyPage(
      () => import('./AssistantReadinessPage.tsx'),
      (m) => m.AssistantReadinessPage,
    ),
  },
  {
    // 员工定时任务概况（第 21.13.4 节，ADR-255）：与 "AI 助理启用与概览" 同一访问条件
    id: 'platform-admin-routines',
    path: 'admin/routines',
    handle: { requires: ADMIN_REQUIRES.assistant },
    ...lazyPage(
      () => import('./AdminRoutinesPage.tsx'),
      (m) => m.AdminRoutinesPage,
    ),
  },
  {
    id: 'platform-admin-usage',
    path: 'admin/models/usage',
    handle: { requires: ADMIN_REQUIRES.usage, about: 'accessDenied.about.usage' },
    ...lazyPage(
      () => import('./ModelsHome.tsx'),
      (m) => m.ModelsUsagePage,
    ),
  },
  {
    id: 'platform-admin-billing',
    path: 'admin/models/billing',
    handle: { requires: ADMIN_REQUIRES.billing, about: 'accessDenied.about.billing' },
    ...lazyPage(
      () => import('./ModelsHome.tsx'),
      (m) => m.ModelsBillingPage,
    ),
  },
  ...Object.keys(LEGACY_ADMIN_PATHS).map(legacyRoute),
  {
    id: 'platform-admin',
    path: 'admin',
    ...lazyPage(
      async () => AdminIndex,
      (c) => c,
    ),
  },
  {
    // 未知的 /admin/* 地址显示 404（第八轮审计：此前静默渲染管理首页）
    id: 'platform-admin-not-found',
    path: 'admin/*',
    ...lazyPage(
      () => import('../../shell/pages.tsx'),
      (m) => m.ConsoleNotFound,
    ),
  },
  {
    id: 'me-jobs',
    path: 'me/jobs',
    handle: { requires: { capability: 'platform.job.list' } },
    ...lazyPage(
      () => import('./JobsPage.tsx'),
      (m) => m.MyJobsPage,
    ),
  },
]

const item = (key: string, label: string, order: number, requires: NavItem['requires']): NavItem => ({
  key,
  group: 'platform-admin',
  label,
  path: `/admin/${key}`,
  order,
  ...(requires ? { requires } : {}),
})

export const nav: NavItem[] = [
  // 平台管理导航（第 12.11.1 节；分组见 shell/consoleNav.ts）：可见性只读平台权限集，与路由守卫同一条件
  item('apps', 'admin.apps', 10, ADMIN_REQUIRES.apps),
  item('users', 'admin.users', 20, ADMIN_REQUIRES.users),
  item('departments', 'admin.departments', 30, ADMIN_REQUIRES.departments),
  item('companies', 'company.title', 31, ADMIN_REQUIRES.companies),
  item('positions', 'positions.title', 32, ADMIN_REQUIRES.positions),
  item('groups', 'groups.title', 35, ADMIN_REQUIRES.groups),
  item('handover', 'handover.title', 37, ADMIN_REQUIRES.handover),
  item('calendars', 'workCalendar.title', 38, ADMIN_REQUIRES.calendars),
  { ...item('login-methods', 'loginMethods.nav', 40, ADMIN_REQUIRES.idp), path: LOGIN_METHODS_PATH },
  item('oauth-clients', 'oauthClient.title', 50, ADMIN_REQUIRES['oauth-clients']),
  item('mcp', 'mcp.title', 54, ADMIN_REQUIRES.mcp),
  item('roles', 'platformRoles.title', 55, ADMIN_REQUIRES.roles),
  item('models', 'modelsBilling.nav', 56.5, ADMIN_REQUIRES.models),
  item('assistant', 'readiness.title', 57, ADMIN_REQUIRES.assistant),
  item('routines', 'adminRoutines.nav', 57.5, ADMIN_REQUIRES.assistant),
  item('skills', 'skillsAdmin.title', 59, ADMIN_REQUIRES.skills),
  item('runtime', 'runtime.title', 59.2, ADMIN_REQUIRES.runtime),
  item('browser', 'browserPolicy.title', 59.4, ADMIN_REQUIRES.browser),
  item('audit', 'audit.title', 60, ADMIN_REQUIRES.audit),
  item('jobs', 'jobs.title', 70, ADMIN_REQUIRES.jobs),
  item('settings', 'admin.settings', 80, ADMIN_REQUIRES.settings),
  item('announce', 'broadcast.nav', 85, ADMIN_REQUIRES.announce),
  item('system', 'system.title', 90, ADMIN_REQUIRES.system),
  {
    key: 'jobs',
    group: 'me',
    label: 'jobs.mine',
    path: '/me/jobs',
    order: 40,
    requires: { capability: 'platform.job.list' },
  },
]
