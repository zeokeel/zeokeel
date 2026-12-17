// 统一权限集 platform.me.permissions（第 8.11 节 "平台权限集"、第 12.11.5 节，ADR-232）。
// 控制台与站点的入口、页面、按钮可见性只读这里与 /api/capabilities；不得按角色名判断。

/** 平台入口开关全集（取值与授予条件见第 8.11 节 "平台权限集" 表）。 */
export const PLATFORM_ABILITIES = [
  'build',
  'app.create',
  'admin.overview',
  'admin.apps',
  'admin.app.takeover',
  'admin.users',
  'admin.departments',
  'admin.groups',
  'admin.roles',
  'admin.companies',
  'admin.positions',
  'admin.handover',
  'admin.calendars',
  'admin.idp',
  'admin.oauth',
  'admin.settings',
  'admin.system',
  'admin.announce',
  'admin.jobs',
  'admin.assistant',
  'admin.ai',
  'admin.runtime',
  'admin.browser',
  'admin.bots',
  'admin.mcp',
  'admin.skills',
  'admin.billing',
  'admin.usage',
  'admin.audit',
  'me.mcp',
  'me.browser',
  'me.skills',
  'me.usage',
  'me.connections',
  'me.tokens',
] as const

export type PlatformAbility = (typeof PLATFORM_ABILITIES)[number]

/** 计费界面范围：full 全部可写；dept 本人与所辖部门；readonly 全部只读（审计员）；self 只看本人。 */
export type BillingAccess = 'full' | 'dept' | 'readonly' | 'self'
/** MCP 访问限制的管理范围：all 全部；ext 只管理外部服务（ext:）；none 不可管理。 */
export type McpAccess = 'all' | 'ext' | 'none'

export interface PermissionRole {
  id: string
  name: string
  title: string
  /** owner | developer | biz_admin | business */
  level: string
}

/** 本人在某个应用中的权限摘要（只列有任一有效角色的应用）。 */
export interface AppPermission {
  key: string
  name: string
  roles: PermissionRole[]
  /** 正式版有任一角色。 */
  use: boolean
  /** 测试版可访问。 */
  test: boolean
  /** 负责人。 */
  owner: boolean
  /** 负责人或开发者：构建工作室。 */
  develop: boolean
  /** 负责人或业务管理员：应用设置（角色与成员、运行记录）。 */
  manage: boolean
  /** 可读全部数据（负责人或业务管理员）。 */
  allData: boolean
}

export type AppAbility = 'use' | 'test' | 'owner' | 'develop' | 'manage' | 'allData'

export interface MePermissions {
  /** 只用于显示 "我的身份"，不得用于判断可见性。 */
  platformRoles: string[]
  abilities: string[]
  orgScope: Array<{ id: string; name: string }>
  billing: BillingAccess
  mcpAccess: McpAccess
  apps: AppPermission[]
}

export const EMPTY_PERMISSIONS: MePermissions = {
  platformRoles: [],
  abilities: [],
  orgScope: [],
  billing: 'self',
  mcpAccess: 'none',
  apps: [],
}

const BILLING: readonly BillingAccess[] = ['full', 'dept', 'readonly', 'self']
const MCP: readonly McpAccess[] = ['all', 'ext', 'none']

const strings = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])

function appOf(raw: Record<string, unknown>): AppPermission {
  const b = (k: string) => raw[k] === true
  return {
    key: String(raw.key ?? ''),
    name: String(raw.name ?? raw.key ?? ''),
    roles: Array.isArray(raw.roles) ? (raw.roles as PermissionRole[]) : [],
    use: b('use'),
    test: b('test'),
    owner: b('owner'),
    develop: b('develop'),
    manage: b('manage'),
    allData: b('allData'),
  }
}

/** 补齐缺省字段；未知取值一律按最小权限处理。 */
export function normalizePermissions(raw: unknown): MePermissions {
  if (!raw || typeof raw !== 'object') return EMPTY_PERMISSIONS
  const r = raw as Record<string, unknown>
  return {
    platformRoles: strings(r.platformRoles),
    abilities: strings(r.abilities),
    orgScope: Array.isArray(r.orgScope) ? (r.orgScope as MePermissions['orgScope']) : [],
    billing: BILLING.includes(r.billing as BillingAccess) ? (r.billing as BillingAccess) : 'self',
    mcpAccess: MCP.includes(r.mcpAccess as McpAccess) ? (r.mcpAccess as McpAccess) : 'none',
    apps: Array.isArray(r.apps)
      ? r.apps.filter((a): a is Record<string, unknown> => !!a && typeof a === 'object').map(appOf)
      : [],
  }
}

/** platform.me.permissions（本人）。 */
export async function fetchMePermissions(
  client: { call<T>(capability: string, input?: unknown, opts?: { signal?: AbortSignal }): Promise<T> },
  opts: { signal?: AbortSignal } = {},
): Promise<MePermissions> {
  return normalizePermissions(await client.call<unknown>('platform.me.permissions', {}, opts))
}

export function hasAbility(p: MePermissions | undefined, ability: PlatformAbility | string): boolean {
  return p?.abilities.includes(ability) ?? false
}

/** 有任一平台管理入口（admin.*）：管理员身份（首页判定、门户判定，第 21.3.2 节）。 */
export function hasAnyAdminAbility(p: MePermissions | undefined): boolean {
  return p?.abilities.some((a) => a.startsWith('admin.')) ?? false
}

export function appPermission(p: MePermissions | undefined, app: string): AppPermission | undefined {
  return p?.apps.find((a) => a.key === app)
}
