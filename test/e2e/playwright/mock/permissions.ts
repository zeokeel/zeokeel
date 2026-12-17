// 统一权限集 platform.me.permissions 的模拟（第 8.11 节 "平台权限集"、第 12.11.5 节，ADR-232）。
// 由当前的 platform.user.me（platformRoles、adminScope）与 platform.app.list（myAccess）推导：
// 用例改写这两个能力时权限集随之变化；需要精确控制时用例可直接 backend.on('platform.me.permissions', …)。
import type { Args, CallCtx, MockBackend } from './backend.ts'

const ME = ['me.mcp', 'me.browser', 'me.skills', 'me.usage', 'me.connections', 'me.tokens']
const PLATFORM_ONLY = [
  'admin.overview',
  'admin.apps',
  'admin.app.takeover',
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
]
const SCOPED = ['admin.users', 'admin.departments', 'admin.groups', 'admin.roles', 'admin.mcp', 'admin.skills']

/** 平台角色 → 入口开关（第 8.11 节表）。 */
export const ROLE_ABILITIES: Record<string, string[]> = {
  platform_admin: ['build', 'app.create', ...PLATFORM_ONLY, ...SCOPED, 'admin.billing', 'admin.usage', 'admin.audit'],
  org_admin: [...SCOPED, 'admin.billing', 'admin.usage', 'admin.audit'],
  auditor: ['admin.billing', 'admin.audit'],
  app_creator: ['build', 'app.create'],
}

type AppAccess = { prod?: boolean; test?: boolean; admin?: boolean; owner?: boolean; develop?: boolean; manage?: boolean }

function callHandler(b: MockBackend, cap: string, ctx: CallCtx): Record<string, unknown> {
  const def = b.caps.get(cap)
  if (!def || (def.allowed && !def.allowed(ctx.user))) return {}
  try {
    return (def.handler({} as Args, ctx) ?? {}) as Record<string, unknown>
  } catch {
    return {}
  }
}

/** 按当前 platform.user.me 与 platform.app.list 推导本人的权限集。 */
export function derivePermissions(b: MockBackend, ctx: CallCtx): Record<string, unknown> {
  const me = callHandler(b, 'platform.user.me', ctx)
  const roles = Array.isArray(me.platformRoles) ? (me.platformRoles as string[]) : []
  const abilities = new Set<string>([...roles.flatMap((r) => ROLE_ABILITIES[r] ?? []), ...ME])
  const has = (r: string) => roles.includes(r)
  const items = (callHandler(b, 'platform.app.list', ctx).items ?? []) as Array<{
    key: string
    name?: string
    myAccess?: AppAccess
  }>
  return {
    platformRoles: roles,
    abilities: [...abilities],
    orgScope: has('platform_admin') ? [] : Array.isArray(me.adminScope) ? me.adminScope : [],
    billing: has('platform_admin') ? 'full' : has('org_admin') ? 'dept' : has('auditor') ? 'readonly' : 'self',
    mcpAccess: has('platform_admin') ? 'all' : has('org_admin') ? 'ext' : 'none',
    apps: items
      .filter((a) => a.myAccess === undefined || a.myAccess.prod || a.myAccess.test || a.myAccess.admin)
      .map((a) => {
        const m = a.myAccess ?? { prod: true }
        // myAccess.admin（旧字段）= 负责人：可开发、可管理
        const owner = m.owner ?? !!m.admin
        const develop = owner || (m.develop ?? false)
        const manage = owner || (m.manage ?? false)
        return {
          key: a.key,
          name: a.name ?? a.key,
          roles: [],
          use: !!m.prod,
          test: !!m.test || develop,
          owner,
          develop,
          manage,
          allData: manage,
        }
      }),
  }
}

/** 安装默认的 platform.me.permissions（推导式）。 */
export function installPermissions(b: MockBackend): void {
  b.on('platform.me.permissions', (_a, ctx) => derivePermissions(b, ctx))
}
