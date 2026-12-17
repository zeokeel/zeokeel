// 测试夹具：按第 8.11 节 "平台权限集" 表给出各类身份的 abilities（只供单元测试使用）。
import { type MePermissions, normalizePermissions } from '@zeokeel/api-client'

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

export const ABILITIES = {
  platformAdmin: [
    'build',
    'app.create',
    ...PLATFORM_ONLY,
    ...SCOPED,
    'admin.billing',
    'admin.usage',
    'admin.audit',
    ...ME,
  ],
  orgAdmin: [...SCOPED, 'admin.billing', 'admin.usage', 'admin.audit', ...ME],
  auditor: ['admin.billing', 'admin.audit', ...ME],
  appCreator: ['build', 'app.create', ...ME],
  employee: [...ME],
} as const

export type Persona = keyof typeof ABILITIES

const EXTRA: Record<Persona, Partial<MePermissions>> = {
  platformAdmin: { billing: 'full', mcpAccess: 'all' },
  orgAdmin: { billing: 'dept', mcpAccess: 'ext', orgScope: [{ id: 'd1', name: '华东区' }] },
  auditor: { billing: 'readonly', mcpAccess: 'none' },
  appCreator: {},
  employee: {},
}

/** 某类身份的完整权限集（apps 可另给）。 */
export function permsOf(p: Persona, over: Partial<MePermissions> = {}): MePermissions {
  return normalizePermissions({ abilities: [...ABILITIES[p]], ...EXTRA[p], ...over })
}

const ROLE_PERSONA: Record<string, Persona> = {
  platform_admin: 'platformAdmin',
  org_admin: 'orgAdmin',
  auditor: 'auditor',
  app_creator: 'appCreator',
}
const BILLING_RANK = ['self', 'readonly', 'dept', 'full'] as const
const MCP_RANK = ['none', 'ext', 'all'] as const

/** 按平台角色组合算出权限集（服务端第 8.11 节的同一规则；测试中代替 platform.me.permissions）。 */
export function permsForRoles(roles: readonly string[], over: Partial<MePermissions> = {}): MePermissions {
  const personas = roles.map((r) => ROLE_PERSONA[r]).filter((p): p is Persona => p !== undefined)
  const all = personas.length ? personas : (['employee'] as Persona[])
  const abilities = [...new Set(all.flatMap((p) => [...ABILITIES[p]]))]
  const best = <T extends string>(rank: readonly [T, ...T[]], pick: (e: Partial<MePermissions>) => T | undefined): T =>
    rank[Math.max(0, ...all.map((p) => rank.indexOf(pick(EXTRA[p]) ?? rank[0])))] ?? rank[0]
  return normalizePermissions({
    platformRoles: [...roles],
    abilities,
    billing: best(BILLING_RANK, (e) => e.billing),
    mcpAccess: best(MCP_RANK, (e) => e.mcpAccess),
    orgScope: personas.includes('orgAdmin') ? (EXTRA.orgAdmin.orgScope ?? []) : [],
    ...over,
  })
}
