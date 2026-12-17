import type { NavItem } from '../features/types.ts'

export interface ConsoleIdentity {
  /** 平台权限集 platform.me.permissions 的 abilities（ADR-232；不看角色名）。 */
  abilities: readonly string[]
  /** 个人助理可用（platform.assistant.personal.chat）：终端用户看到完整控制台与「助理」入口（第 20.6.2 节）。 */
  hasAssistant?: boolean
}

/**
 * 管理员或构建者：权限集含 build 或任一 admin.*（第 21.3.2 节）。
 * 某应用的负责人 / 开发者 / 业务管理员不因此算作构建者（ADR-229）。
 */
export function isStaff(abilities: readonly string[]): boolean {
  return abilities.some((a) => a === 'build' || a.startsWith('admin.'))
}

/** 只有 "我的应用" 与 "我的待办" 的终端用户：精简门户，没有左侧导航（第 12.11.2 节）。 */
export function isPortalUser(id: ConsoleIdentity): boolean {
  return !isStaff(id.abilities) && !id.hasAssistant
}

/**
 * 平台管理的七个分组（第 12.11.1 节，ADR-421）：成员与权限（org）、业务应用（apps）、登录方式（login）、
 * 连接器与机器人（integration）、开放接口（open）、AI 助理（ai）、审计与系统（system）。
 */
export type AdminSectionKey = 'org' | 'apps' | 'login' | 'integration' | 'open' | 'ai' | 'system'

/** 一个管理分组的定义：显示名（i18n 键）与组内导航键（features 的 NavItem.key，platform-admin 分组），按显示顺序。 */
export interface AdminSectionDef {
  section: AdminSectionKey
  label: string
  items: readonly string[]
}

/**
 * 管理后台分组的唯一定义（纯数据，ADR-421）：统一外壳在 "管理后台" 模式下按它渲染左侧栏，入口页 /admin 同样按它分组。
 * 可见性仍由各 NavItem 的 requires 决定（useNav('platform-admin')），这里只决定归属与顺序。
 */
export const ADMIN_SECTION_DEFS: readonly AdminSectionDef[] = [
  // 成员与权限
  {
    section: 'org',
    label: 'shell.section.org',
    items: ['users', 'departments', 'companies', 'positions', 'groups', 'roles', 'handover'],
  },
  // 业务应用
  { section: 'apps', label: 'shell.section.apps', items: ['apps'] },
  // 登录方式：账号密码、飞书、钉钉、企业微信（含应用凭据与 "这份凭据还用于"）、单点登录、LDAP
  { section: 'login', label: 'shell.section.login', items: ['login-methods'] },
  // 连接器与机器人：连接器目录、外部服务（MCP）、企业机器人
  { section: 'integration', label: 'shell.section.integration', items: ['connector-catalog', 'federation', 'bots'] },
  // 开放接口：第三方系统授权（OAuth 客户端）、在其他 AI 工具中使用（MCP 访问）、API 令牌
  { section: 'open', label: 'shell.section.open', items: ['oauth-clients', 'mcp', 'api-tokens'] },
  // AI 助理：模型与计费、助理设置、技能、运行环境、浏览器插件、定时任务
  {
    section: 'ai',
    label: 'shell.section.ai',
    items: ['models', 'assistant', 'skills', 'runtime', 'browser', 'routines'],
  },
  // 审计与系统
  {
    section: 'system',
    label: 'shell.section.system',
    items: ['audit', 'jobs', 'settings', 'announce', 'calendars', 'system'],
  },
]

const SECTION_OF: Readonly<Record<string, AdminSectionKey>> = Object.fromEntries(
  ADMIN_SECTION_DEFS.flatMap((d) => d.items.map((k) => [k, d.section])),
)

const sectionOf = (key: string): AdminSectionKey => SECTION_OF[key] ?? 'system'

/**
 * 统一外壳用：把当前用户可见的管理导航项装进 `{section, label, items}`（组内按定义顺序，定义之外的项在审计与系统末尾；
 * 空组省略）。只依赖 NavItem 数据，不依赖任何外壳的渲染细节。
 */
export function adminNavSections(
  items: readonly NavItem[],
): Array<{ section: AdminSectionKey; label: string; items: NavItem[] }> {
  const rank = (i: NavItem) => {
    const d = ADMIN_SECTION_DEFS.find((x) => x.section === sectionOf(i.key))
    const at = d ? d.items.indexOf(i.key) : -1
    return at < 0 ? Number.MAX_SAFE_INTEGER : at
  }
  return ADMIN_SECTION_DEFS.map((d) => ({
    section: d.section,
    label: d.label,
    items: items.filter((i) => sectionOf(i.key) === d.section).sort((a, b) => rank(a) - rank(b)),
  })).filter((s) => s.items.length > 0)
}

/** 平台管理导航按七个分组归类（与 adminNavSections 同一顺序：组内按定义顺序，空组省略；未知项归入审计与系统）。 */
export function adminSections(items: readonly NavItem[]): Array<{ key: AdminSectionKey; items: NavItem[] }> {
  return adminNavSections(items).map((s) => ({ key: s.section, items: s.items }))
}

/**
 * 侧栏分组的显示名（i18n 键）：多项分组用分组名；只有一个可见项时直接显示该项名称，
 * 避免「分组名是 AI 助理、点进去却是 Skill」的错位（ADR-209）。
 */
export function adminSectionLabel(s: { key: AdminSectionKey; items: readonly NavItem[] }): string {
  return s.items.length === 1 && s.items[0] ? s.items[0].label : `shell.section.${s.key}`
}

/** 侧栏展开的分组：当前页面所在分组（want）总是展开，保留用户手动展开的其他分组。 */
export function withOpenSection(keys: readonly string[], want: string | undefined): string[] {
  return want && !keys.includes(want) ? [...keys, want] : [...keys]
}

export type SidebarContext = { kind: 'main' } | { kind: 'me' } | { kind: 'studio'; app: string }

/** 左侧导航随位置切换：构建工作室为该应用的二级导航，个人设置为个人设置导航，其余为主导航（第 12.11.1 节）。 */
export function sidebarContext(pathname: string): SidebarContext {
  const studio = /^\/studio\/([^/]+)/.exec(pathname)
  if (studio?.[1]) return { kind: 'studio', app: decodeURIComponent(studio[1]) }
  if (pathname === '/me' || pathname.startsWith('/me/')) return { kind: 'me' }
  return { kind: 'main' }
}
