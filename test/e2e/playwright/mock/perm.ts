// 权限与成员管理的模拟能力（第 8.3.1 节、12.11.5 节，ADR-230、231、235、236、239）：
// crm 的内置角色 + 业务角色（role.list 的 level / summary / default）、role.impact、role.explain、
// platform.user.app_access、platform.app.assign_owner（含负责人人数），以及员工外部服务授权（federation）。
import type { BrowserContext } from '@playwright/test'
import { ApiFailure, type Args, type MockBackend, type MockUser } from './backend.ts'
import type { CrmScenario } from './crm.ts'

type Level = 'owner' | 'developer' | 'biz_admin' | 'business'

interface RoleDef {
  id: string
  name: string
  title: string
  builtin: boolean
  level: Level
  summary: string
  default?: boolean
}

export interface Binding {
  role: string
  subjectType: 'user' | 'group' | 'department'
  subjectId: string
  displayName: string
  includeSubDepartments?: boolean
}

/** 本人在 crm 中的身份：负责人 / 业务管理员 / 开发者 / 普通成员。 */
export type CrmAccess = 'owner' | 'biz_admin' | 'developer' | 'member'

const BUILTIN: RoleDef[] = [
  {
    id: 'rol_admin',
    name: 'admin',
    title: '应用负责人',
    builtin: true,
    level: 'owner',
    summary: '可修改应用结构、管理全部成员、查看和修改全部数据',
  },
  {
    id: 'rol_developer',
    name: 'developer',
    title: '应用开发者',
    builtin: true,
    level: 'developer',
    summary: '可修改应用结构与测试版，不能管理正式版成员',
  },
  {
    id: 'rol_biz_admin',
    name: 'biz_admin',
    title: '业务管理员',
    builtin: true,
    level: 'biz_admin',
    summary: '可管理业务角色的成员、查看全部数据',
  },
]

export class PermScenario {
  readonly roles: RoleDef[]
  readonly bindings: Binding[] = []
  /** 用户名 → 在 crm 中的身份（未列出的按 crm 场景：admin 为负责人，其他为普通成员）。 */
  readonly access = new Map<string, CrmAccess>()
  /** crm 以外应用的负责人人数（platform.app.list 的 ownerCount，仅平台管理员可见；crm 按负责人绑定计算）。 */
  readonly ownerCounts = new Map<string, number>()

  constructor(
    readonly backend: MockBackend,
    readonly crm: CrmScenario,
    opts: { defaultRole?: boolean } = {},
  ) {
    this.roles = [
      ...BUILTIN,
      {
        id: 'r_sales',
        name: 'sales',
        title: '销售',
        builtin: false,
        level: 'business',
        summary: '可查看、新建、修改本人负责的商机',
        ...(opts.defaultRole === false ? {} : { default: true }),
      },
      {
        id: 'r_mgr',
        name: 'sales_manager',
        title: '销售经理',
        builtin: false,
        level: 'business',
        summary: '可查看、修改下属负责的商机',
      },
    ]
    const { admin } = crm.users
    this.bindings.push({ role: 'rol_admin', subjectType: 'user', subjectId: admin.id, displayName: admin.displayName })
    this.install()
  }

  private ownerCount(app: string): number {
    if (app !== 'crm') return this.ownerCounts.get(app) ?? 0
    return this.bindings.filter((x) => x.role === 'rol_admin').length
  }

  /** 去掉全部负责人（模拟负责人都已离职）。 */
  removeOwners(): void {
    for (let i = this.bindings.length - 1; i >= 0; i--)
      if (this.bindings[i]?.role === 'rol_admin') this.bindings.splice(i, 1)
  }

  private accessOf(u: MockUser): CrmAccess {
    return this.access.get(u.username) ?? (u.role === 'admin' ? 'owner' : 'member')
  }

  private roleOf(ref: unknown): RoleDef {
    const r = this.roles.find((x) => (x.builtin ? x.id === ref : x.name === ref))
    if (!r) throw new ApiFailure(422, 'validation_failed', '角色不存在', { fieldErrors: [] })
    return r
  }

  private install(): void {
    const b = this.backend
    const users = this.crm.users
    const nameOf = (id: string) => Object.values(users).find((u) => u.id === id)?.displayName ?? id
    // platform.app.list：myAccess 带 owner / develop / manage（ADR-232），平台管理员看到 ownerCount（ADR-235）
    const list = (u: MockUser) =>
      this.crm.apps.map((a) => {
        const acc = this.accessOf(u)
        return {
          ...a,
          companyId: null,
          origin: 'template:crm',
          launchedAt: '2026-12-01T00:00:00Z',
          hasDraft: false,
          testEnvStatus: 'none',
          mcpStage: 'readonly',
          myAccess: {
            prod: true,
            test: acc === 'owner' || acc === 'developer',
            admin: acc === 'owner',
            owner: acc === 'owner',
            develop: acc === 'developer',
            manage: acc === 'owner' || acc === 'biz_admin',
          },
          ...(u.role === 'admin' ? { ownerCount: this.ownerCount(a.key) } : {}),
        }
      })
    b.on('platform.app.list', (_a, ctx) => ({ items: list(ctx.user) }))
    // 统一权限集（ADR-232）：平台管理员有全部入口；每个应用的 use / owner / manage 等按本场景的身份
    b.on('platform.me.permissions', (_a, ctx) => {
      const u = ctx.user
      const acc = this.accessOf(u)
      const admin = u.role === 'admin'
      return {
        platformRoles: admin ? ['platform_admin'] : [],
        abilities: [
          ...(admin
            ? [
                'build',
                'app.create',
                'admin.overview',
                'admin.apps',
                'admin.app.takeover',
                'admin.users',
                'admin.roles',
              ]
            : []),
          'me.mcp',
          'me.browser',
          'me.skills',
          'me.usage',
          'me.connections',
          'me.tokens',
        ],
        orgScope: [],
        billing: admin ? 'full' : 'self',
        mcpAccess: admin ? 'all' : 'none',
        apps: this.crm.apps.map((a) => ({
          key: a.key,
          name: a.name,
          roles: [],
          use: true,
          test: acc === 'owner' || acc === 'developer',
          owner: acc === 'owner',
          develop: acc === 'owner' || acc === 'developer',
          manage: acc === 'owner' || acc === 'biz_admin',
          allData: acc === 'owner' || acc === 'biz_admin',
        })),
      }
    })
    b.on('crm.role.list', () => ({
      roles: this.roles.map((r) => ({
        ...r,
        memberCount: this.bindings.filter((x) => x.role === (r.builtin ? r.id : r.name)).length,
      })),
    }))
    b.on('crm.role.members', (a: Args) => {
      const r = this.roleOf(a.role)
      const key = r.builtin ? r.id : r.name
      return {
        role: { id: r.id, name: r.name, title: r.title },
        members: this.bindings
          .filter((x) => x.role === key)
          .map((x) => ({ ...x, includeSubDepartments: !!x.includeSubDepartments, createdAt: '2026-12-01T00:00:00Z' })),
      }
    })
    const affected = (a: Args) => (a.subjectType === 'user' ? 1 : a.subjectType === 'group' ? 6 : 37)
    b.on('crm.role.impact', (a: Args) => {
      const r = this.roleOf(a.role)
      const who =
        a.subjectType === 'user' ? nameOf(String(a.subjectId)) : `所选${a.subjectType === 'group' ? '用户组' : '部门'}`
      return {
        roleId: r.id,
        level: r.level,
        high: r.builtin,
        summary: `授予 ${who}「${r.title}」：${r.summary}。`,
        affectedUsers: affected(a),
        warnings: a.subjectType === 'department' ? [`按部门授予${r.title}：将来调入该部门的人也会自动获得`] : [],
      }
    })
    b.on('crm.role.bind', {
      confirm: true,
      title: '添加角色成员',
      handler: (a: Args, ctx) => {
        const r = this.roleOf(a.role)
        if (r.builtin && this.accessOf(ctx.user) !== 'owner')
          throw new ApiFailure(403, 'forbidden', '只有应用负责人可以授予内置角色')
        this.bindings.push({
          role: r.builtin ? r.id : r.name,
          subjectType: a.subjectType as Binding['subjectType'],
          subjectId: String(a.subjectId),
          displayName: a.subjectType === 'user' ? nameOf(String(a.subjectId)) : String(a.subjectId),
          includeSubDepartments: !!a.includeSubDepartments,
        })
        return { role: r.name, roleId: r.id, subjectType: a.subjectType, subjectId: a.subjectId, created: true }
      },
    })
    b.on('crm.role.unbind', (a: Args) => {
      const r = this.roleOf(a.role)
      const key = r.builtin ? r.id : r.name
      const i = this.bindings.findIndex((x) => x.role === key && x.subjectId === a.subjectId)
      if (i >= 0) this.bindings.splice(i, 1)
      return { removed: i >= 0 }
    })
    const explain = (userId: string) =>
      this.roles.flatMap((r) => {
        const key = r.builtin ? r.id : r.name
        const own = this.bindings.filter((x) => x.role === key && x.subjectId === userId)
        return own.length
          ? [{ id: r.id, name: r.name, title: r.title, level: r.level, sources: own.map(() => ({ type: 'user' })) }]
          : []
      })
    b.on('crm.role.explain', (a: Args) => {
      const id = String(a.userId)
      const roles = explain(id)
      return {
        user: { id, displayName: nameOf(id) },
        roles,
        canUse: roles.length > 0,
        ...(roles.length ? {} : { reason: '他不在本应用的任何角色中' }),
      }
    })
    b.on('platform.user.app_access', {
      allowed: (u) => u.role === 'admin',
      handler: (a: Args) => ({
        apps: this.crm.apps.map((x) => ({
          key: x.key,
          name: x.name,
          roles: x.key === 'crm' ? explain(String(a.userId)) : [],
        })),
      }),
    })
    b.on('platform.app.assign_owner', {
      confirm: true,
      risk: 'critical',
      title: '接管应用',
      allowed: (u) => u.role === 'admin',
      handler: (a: Args) => {
        const userId = String(a.userId)
        const exists = this.bindings.some((x) => x.role === 'rol_admin' && x.subjectId === userId)
        if (!exists)
          this.bindings.push({ role: 'rol_admin', subjectType: 'user', subjectId: userId, displayName: nameOf(userId) })
        return { app: a.app, userId, created: !exists }
      },
    })
  }
}

export interface FedServer {
  id: string
  prefix: string
  title: string
  authType: 'oauth2' | 'apikey' | 'none'
  per?: 'server' | 'user' | null
}

/**
 * 员工外部服务授权（第 10.14.4 节）：connections / connect / connect_finish / disconnect。
 * 外部 OAuth 授权页由 /mock-idp/authorize 模拟：页面上有 "同意" 与 "拒绝"，跳回 /federation/callback。
 */
export class FederationScenario {
  readonly servers: FedServer[] = [
    { id: '0193fed0-0000-7000-8000-000000000001', prefix: 'jira', title: '工单系统', authType: 'oauth2', per: null },
    { id: '0193fed0-0000-7000-8000-000000000002', prefix: 'wiki', title: '知识库', authType: 'oauth2', per: null },
    { id: '0193fed0-0000-7000-8000-000000000003', prefix: 'weather', title: '天气', authType: 'none', per: null },
  ]
  /** 用户 ID → 服务 ID → 授权状态。 */
  readonly creds = new Map<string, Map<string, { at: string; expired?: boolean }>>()
  /** state → 发起者与服务。 */
  readonly states = new Map<string, { userId: string; serverId: string }>()
  /** connect_finish 使用的授权码失败时返回的原因。 */
  failCode = 'bad-code'

  constructor(readonly backend: MockBackend) {
    const b = backend
    const mine = (userId: string) => {
      let m = this.creds.get(userId)
      if (!m) {
        m = new Map()
        this.creds.set(userId, m)
      }
      return m
    }
    // 个人设置页的路由守卫读统一权限集（ADR-232）：场景未提供时给出员工的 me.* 入口
    if (!b.caps.has('platform.me.permissions'))
      b.on('platform.me.permissions', () => ({
        platformRoles: [],
        abilities: ['me.mcp', 'me.browser', 'me.skills', 'me.usage', 'me.connections', 'me.tokens'],
        orgScope: [],
        billing: 'self',
        mcpAccess: 'none',
        apps: [],
      }))
    b.on('platform.federation.connections', (_a, ctx) => ({
      servers: this.servers.map((s) => {
        const c = mine(ctx.user.id).get(s.id)
        return { ...s, connected: !!c, connectedAt: c?.at ?? null, expired: !!c?.expired }
      }),
    }))
    b.on('platform.federation.connect', (a: Args, ctx) => {
      const s = this.servers.find((x) => x.id === a.id)
      if (!s) throw new ApiFailure(404, 'not_found', '外部服务不存在')
      const state = `st-${this.states.size + 1}`
      this.states.set(state, { userId: ctx.user.id, serverId: s.id })
      return { authorizeUrl: `/mock-idp/authorize?state=${state}&service=${encodeURIComponent(s.title)}` }
    })
    b.on('platform.federation.connect_finish', (a: Args, ctx) => {
      const st = this.states.get(String(a.state))
      if (!st || st.userId !== ctx.user.id)
        throw new ApiFailure(422, 'validation_failed', '授权请求已过期，请重新授权', { fieldErrors: [] })
      if (a.code === this.failCode)
        throw new ApiFailure(422, 'validation_failed', '外部服务拒绝了授权码（invalid_grant）', { fieldErrors: [] })
      this.states.delete(String(a.state))
      mine(ctx.user.id).set(st.serverId, { at: '2026-12-15 10:00' })
      return { id: st.serverId, connected: true }
    })
    b.on('platform.federation.disconnect', (a: Args, ctx) => ({ removed: mine(ctx.user.id).delete(String(a.id)) }))
  }

  /** 预置某人的授权（expired = 已过期且无法续期）。 */
  grant(user: MockUser, serverId: string, expired = false): void {
    let m = this.creds.get(user.id)
    if (!m) {
      m = new Map()
      this.creds.set(user.id, m)
    }
    m.set(serverId, { at: '2026-11-01 09:00', ...(expired ? { expired: true } : {}) })
  }

  /** 模拟外部授权服务器的授权页（同意 → code=ok-code；拒绝 → error=access_denied）。 */
  async installIdp(context: BrowserContext, code = 'ok-code'): Promise<void> {
    await context.route(/\/mock-idp\/authorize/, async (route) => {
      const u = new URL(route.request().url())
      const state = u.searchParams.get('state') ?? ''
      const service = u.searchParams.get('service') ?? ''
      const ok = `/federation/callback?state=${encodeURIComponent(state)}&code=${encodeURIComponent(code)}`
      const deny = `/federation/callback?state=${encodeURIComponent(state)}&error=access_denied`
      await route.fulfill({
        status: 200,
        contentType: 'text/html; charset=utf-8',
        body: `<!doctype html><html><head><meta charset="utf-8"><title>外部授权</title></head><body><h1>${service} 请求访问你的账号</h1><a id="allow" href="${ok}">同意</a> <a id="deny" href="${deny}">拒绝</a></body></html>`,
      })
    })
  }
}
