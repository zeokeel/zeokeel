// 连接器与企业应用（第 23 章 5.7、ADR-381～386）的模拟：
// 员工 platform.connector.mine / get / set_enabled / disconnect / auth.start / poll / cancel / session.set；
// 管理员 platform.connector.catalog / grant.set / options.set / check，platform.enterprise_app.list / save / clear / check。
// 测试用 approve / deny / markExpired / markError / importDemo 推进状态（模拟员工在手机上授权、后台发现过期等）。
import { ApiFailure, type Args, type CallCtx, forbidden, invalid, type MockBackend, notFound } from './backend.ts'
import { orgDisabledError, resumeConnectorWaiters } from './connectorRun.ts'

type Status = 'available' | 'not_connected' | 'expired' | 'error' | 'not_enabled'
type AppKind = 'wecom' | 'dingtalk' | 'feishu' | 'wecom_bot' | 'wechat_mp'

export interface MockConnectorPkg {
  name: string
  title: string
  vendor: string
  description: string
  version: string
  license: string
  /** org：企业凭据即可用；personal：员工需授权。 */
  modes: Array<'org' | 'personal'>
  app: AppKind | null
  abilities: string[]
  groups: { read: string[]; selfWrite: string[]; outbound: string[] }
  domains: string[]
  /** 随连接器提供的技能（ADR-419）。 */
  skills?: Array<{ name: string; title: string; description: string; content: string }>
}

interface Account {
  status: 'connected' | 'expired' | 'error'
  mode: 'org' | 'personal'
  error?: string
}

interface Pending {
  state: string
  userId: string
  name: string
  status: 'pending' | 'done' | 'expired' | 'denied'
  expiresAt: string
  /** 两步授权的第一步（关联应用，ADR-493）。 */
  link?: boolean
}

export interface MockGrant {
  subjectType: 'all' | 'department' | 'group'
  subjectId?: string
  label: string
}

export interface MockEnterpriseApp {
  kind: 'wecom' | 'dingtalk' | 'feishu' | 'wechat_mp'
  title: string
  appId: string
  hasSecret: boolean
  agentId?: string
  bot?: { botId: string; hasSecret: boolean }
  login: boolean
  directory: boolean
  notify: boolean
}

export interface ConnectorsMock {
  packages: MockConnectorPkg[]
  grants: Map<string, MockGrant[]>
  options: Map<string, { enabled?: boolean; allowPersonalAuth: boolean; allowSessionRule: boolean }>
  accounts: Map<string, Account>
  /** 员工关掉的（"让助理使用"开关）。 */
  disabled: Set<string>
  /** 本次对话里关掉的：`${conversationId}:${name}`。 */
  sessionOff: Set<string>
  pending: Map<string, Pending>
  /** 员工所属的部门 / 用户组 ID（开放范围判定）。 */
  memberOf: Map<string, Set<string>>
  apps: MockEnterpriseApp[]
  customAllowed: boolean
  unreachable: boolean
  /** 关闭扫码登录时按"最后一个登录方式"拒绝（ADR-423）。 */
  lastLogin: boolean
  /** 账号密码登录开关（platform.login.password.*，ADR-423）。 */
  password: { on: boolean; accounts: number }
  recent: Map<string, Array<{ at: string; summary: string; kind: 'read' | 'self_write' | 'outbound'; ok: boolean }>>
  importDemo(): void
  /** 员工在手机上完成授权（最近一次扫码）。 */
  approve(userId: string, name: string): void
  deny(userId: string, name: string): void
  markExpired(userId: string, name: string): void
  markError(userId: string, name: string, reason: string): void
  /** 公司在厂商后台还没有开通（ADR-404）：开始授权即返回 connector_org_disabled。 */
  orgDisabled: Set<string>
  /** 两步授权的连接器（像飞书：先关联应用再登录，ADR-493）与已关联应用的 userId:name。 */
  twoStep: Set<string>
  linked: Set<string>
  /** 员工点"通知管理员"的记录。 */
  notified: Array<{ userId: string; name: string }>
}

export const DEMO_PKGS: MockConnectorPkg[] = [
  {
    name: 'demo',
    title: '演示连接器',
    vendor: '演示公司',
    description: '测试用的假连接器：查看日程、发消息',
    version: '1.0.0',
    license: 'MIT',
    modes: ['personal'],
    app: null,
    abilities: ['消息', '日历'],
    groups: { read: ['查看日程', '搜索消息'], selfWrite: ['改自己的日程'], outbound: ['发消息'] },
    domains: ['open.demo.example'],
    skills: [
      {
        name: 'overview',
        title: '演示连接器使用总览',
        description: '第一次用演示连接器先读：怎么查、哪些要整批确认后发送',
        content: '# 演示连接器使用总览\n\n先查清楚再动手；发消息要员工确认一次后由平台发送。',
      },
      {
        name: 'im',
        title: '演示消息',
        description: '找群、看聊天记录；发消息要员工确认',
        content: '# 演示消息\n\n- 看聊天记录\n- 发消息前把草稿给员工看\n\n改写自演示公司的官方说明，许可证 MIT。',
      },
    ],
  },
  {
    name: 'demo_org',
    title: '演示企业连接器',
    vendor: '演示公司',
    description: '测试用：管理员配好企业应用即可用',
    version: '0.9.0',
    license: 'Apache-2.0',
    modes: ['org'],
    app: 'wecom_bot',
    abilities: ['消息', '文档'],
    groups: { read: ['读文档'], selfWrite: ['新建文档'], outbound: ['发消息'] },
    domains: ['qyapi.demo.example'],
  },
]

const STATUS_TEXT: Record<Status, string> = {
  available: '可用',
  not_connected: '未连接',
  expired: '需要重新授权',
  error: '连接出错',
  not_enabled: '管理员还没有开通',
}

const APP_TITLE: Record<AppKind, string> = {
  wecom: '企业微信',
  dingtalk: '钉钉',
  feishu: '飞书',
  wecom_bot: '企业微信智能机器人',
  wechat_mp: '微信公众号',
}

let seq = 0

export function installConnectors(b: MockBackend, init: { imported?: boolean } = {}): ConnectorsMock {
  const key = (u: string, n: string) => `${u}:${n}`
  const m: ConnectorsMock = {
    packages: init.imported === false ? [] : [...DEMO_PKGS],
    grants: new Map(),
    options: new Map(),
    accounts: new Map(),
    disabled: new Set(),
    sessionOff: new Set(),
    pending: new Map(),
    memberOf: new Map(),
    apps: [
      {
        kind: 'wecom',
        title: '企业微信',
        appId: 'ww-demo-corp',
        hasSecret: true,
        agentId: '1000002',
        bot: { botId: '', hasSecret: false },
        login: true,
        directory: false,
        notify: true,
      },
      { kind: 'dingtalk', title: '钉钉', appId: '', hasSecret: false, login: false, directory: false, notify: false },
      { kind: 'feishu', title: '飞书', appId: '', hasSecret: false, login: false, directory: false, notify: false },
      {
        kind: 'wechat_mp',
        title: '微信公众号',
        appId: '',
        hasSecret: false,
        login: false,
        directory: false,
        notify: false,
      },
    ],
    customAllowed: true,
    unreachable: false,
    lastLogin: false,
    password: { on: true, accounts: 3 },
    recent: new Map(),
    importDemo() {
      m.packages = [...DEMO_PKGS]
    },
    orgDisabled: new Set(),
    twoStep: new Set(),
    linked: new Set(),
    notified: [],
    approve(userId, name) {
      for (const p of m.pending.values())
        if (p.userId === userId && p.name === name && p.status === 'pending') p.status = 'done'
    },
    deny(userId, name) {
      for (const p of m.pending.values())
        if (p.userId === userId && p.name === name && p.status === 'pending') p.status = 'denied'
    },
    markExpired(userId, name) {
      const a = m.accounts.get(key(userId, name))
      if (a) a.status = 'expired'
    },
    markError(userId, name, reason) {
      const a = m.accounts.get(key(userId, name)) ?? { status: 'connected' as const, mode: 'org' as const }
      m.accounts.set(key(userId, name), { ...a, status: 'error', error: reason })
    },
  }

  const appConfigured = (k: AppKind | null): boolean => {
    if (!k) return true
    if (k === 'wecom_bot') return !!m.apps.find((a) => a.kind === 'wecom')?.bot?.botId
    const a = m.apps.find((x) => x.kind === k)
    return !!a?.appId && a.hasSecret
  }
  const opts = (n: string) => ({
    enabled: true,
    ...(m.options.get(n) ?? { allowPersonalAuth: false, allowSessionRule: true }),
  })
  // 默认对全员开放：没有开放范围 = 全员；管理员可以关闭（ADR-493）
  const granted = (userId: string, n: string) => {
    if (opts(n).enabled === false) return false
    const gs = m.grants.get(n) ?? []
    return (
      gs.length === 0 ||
      gs.some((g) => g.subjectType === 'all' || (g.subjectId && (m.memberOf.get(userId)?.has(g.subjectId) ?? false)))
    )
  }
  const pkg = (n: unknown) => {
    const p = m.packages.find((x) => x.name === n)
    if (!p) throw notFound('连接器不存在')
    return p
  }
  const allowedModes = (p: MockConnectorPkg) =>
    p.modes.filter((x) => x === 'org' || !p.modes.includes('org') || opts(p.name).allowPersonalAuth)

  const card = (p: MockConnectorPkg, userId: string, conv?: string) => {
    const acct = m.accounts.get(key(userId, p.name))
    const modes = allowedModes(p)
    const mode = acct?.mode ?? modes[0] ?? 'personal'
    let status: Status
    if (!granted(userId, p.name) || !appConfigured(p.app)) status = 'not_enabled'
    else if (mode === 'org') status = acct?.status === 'error' ? 'error' : 'available'
    else if (!acct) status = 'not_connected'
    else status = acct.status === 'connected' ? 'available' : acct.status === 'expired' ? 'expired' : 'error'
    const closedText =
      opts(p.name).enabled === false ? '管理员已关闭' : !granted(userId, p.name) ? '没有开放给你' : STATUS_TEXT[status]
    const text =
      status === 'available' && mode === 'personal'
        ? '已连接'
        : status === 'not_enabled'
          ? closedText
          : STATUS_TEXT[status]
    const modeText = mode === 'org' ? `通过公司${p.vendor}` : `用你的${p.vendor}账号`
    const hint =
      status === 'not_connected'
        ? `需要你用${p.vendor}账号授权一次`
        : status === 'error'
          ? (acct?.error ?? '对方服务连不上')
          : status === 'expired'
            ? '授权已过期，重新授权后助理才能继续使用'
            : status === 'not_enabled'
              ? ''
              : modeText
    const action =
      status === 'available'
        ? 'detail'
        : status === 'not_connected'
          ? 'authorize'
          : status === 'expired'
            ? 'reauthorize'
            : status === 'error'
              ? 'retry'
              : 'none'
    return {
      name: p.name,
      title: p.title,
      vendor: p.vendor,
      description: p.description,
      version: p.version,
      iconData: '',
      abilities: p.abilities,
      status,
      statusText: text,
      hint,
      action,
      mode: status === 'not_enabled' ? '' : mode,
      modeText,
      authOptions:
        modes.length > 1
          ? modes.map((x) => ({ mode: x, label: x === 'org' ? `通过公司${p.vendor}` : `用我的${p.vendor}账号授权` }))
          : [],
      enabled: !m.disabled.has(key(userId, p.name)),
      ...(conv ? { sessionEnabled: !m.sessionOff.has(`${conv}:${p.name}`) } : {}),
      lastUsedAt: m.recent.get(key(userId, p.name))?.[0]?.at ?? null,
      ...skillFields(p, status, !m.disabled.has(key(userId, p.name))),
    }
  }

  b.on('platform.connector.mine', (a: Args, ctx: CallCtx) => ({
    customAllowed: m.customAllowed,
    items: m.packages.map((p) => card(p, ctx.user.id, a.conversationId as string | undefined)),
  }))
  b.on('platform.connector.get', (a: Args, ctx) => {
    const p = pkg(a.name)
    const c = card(p, ctx.user.id)
    return {
      ...c,
      method:
        c.mode === 'org'
          ? `通过公司${p.vendor}应用，你不需要授权`
          : `用你自己的${p.vendor}账号授权，助理按你的权限办事`,
      groups: p.groups,
      recent: (m.recent.get(key(ctx.user.id, p.name)) ?? []).slice(0, 10),
      rules: [],
      tech: { version: p.version, license: p.license, vendor: p.vendor, domains: p.domains },
    }
  })
  b.on('platform.connector.set_enabled', (a: Args, ctx) => {
    const p = pkg(a.name)
    if (a.enabled) m.disabled.delete(key(ctx.user.id, p.name))
    else m.disabled.add(key(ctx.user.id, p.name))
    return card(p, ctx.user.id)
  })
  b.on('platform.connector.disconnect', (a: Args, ctx) => {
    const p = pkg(a.name)
    m.accounts.delete(key(ctx.user.id, p.name))
    return card(p, ctx.user.id)
  })
  b.on('platform.connector.session.set', (a: Args) => {
    const k = `${a.conversationId}:${a.name}`
    if (a.enabled) m.sessionOff.delete(k)
    else m.sessionOff.add(k)
    return { name: a.name, sessionEnabled: !!a.enabled }
  })
  b.on('platform.connector.auth.start', (a: Args, ctx) => {
    const p = pkg(a.name)
    if (!granted(ctx.user.id, p.name) || !appConfigured(p.app)) throw forbidden(`公司还没有开通${p.title}`)
    if (m.orgDisabled.has(p.name)) throw orgDisabledError(p.title)
    const modes = allowedModes(p)
    const mode = (a.mode as 'org' | 'personal' | undefined) ?? modes[0] ?? 'personal'
    if (mode === 'org') {
      m.accounts.set(key(ctx.user.id, p.name), { status: 'connected', mode: 'org' })
      return { state: '', status: 'done', kind: 'none', card: card(p, ctx.user.id) }
    }
    if (m.twoStep.has(p.name) && !m.linked.has(key(ctx.user.id, p.name))) {
      seq += 1
      const state = `st-${seq}`
      const expiresAt = new Date(Date.now() + 10 * 60_000).toISOString()
      m.pending.set(state, { state, userId: ctx.user.id, name: p.name, status: 'pending', expiresAt, link: true })
      return {
        state,
        status: 'pending',
        kind: 'link',
        step: 'link_app',
        url: `https://open.demo.example/app?code=${seq}`,
        expiresAt,
      }
    }
    return signIn(ctx.user.id, p.name, m.twoStep.has(p.name))
  })
  const signIn = (userId: string, name: string, step: boolean) => {
    seq += 1
    const state = `st-${seq}`
    const code = `DEMO-${1000 + seq}`
    const expiresAt = new Date(Date.now() + 10 * 60_000).toISOString()
    m.pending.set(state, { state, userId, name, status: 'pending', expiresAt })
    return {
      state,
      status: 'pending' as const,
      kind: 'device' as const,
      ...(step ? { step: 'sign_in' as const } : {}),
      url: `https://auth.demo.example/device?code=${code}`,
      userCode: code,
      expiresAt,
    }
  }
  b.on('platform.connector.auth.poll', (a: Args, ctx) => {
    const p = pkg(a.name)
    const s = m.pending.get(String(a.state))
    if (!s || s.userId !== ctx.user.id) return { status: 'expired' }
    if (s.status === 'done' && s.link) {
      // 关联应用完成：进入第二步登录，换成新的 state
      m.pending.delete(s.state)
      m.linked.add(key(ctx.user.id, p.name))
      return { status: 'pending', next: signIn(ctx.user.id, p.name, true) }
    }
    if (s.status === 'done') {
      m.pending.delete(s.state)
      m.accounts.set(key(ctx.user.id, p.name), { status: 'connected', mode: 'personal' })
      resumeConnectorWaiters(ctx.user.id, p.name) // 授权完成：等这个连接器的任务自动继续（ADR-404）
      return { status: 'done', card: card(p, ctx.user.id) }
    }
    if (s.status === 'denied') return { status: 'denied', message: '你在授权页上拒绝了授权' }
    if (Date.parse(s.expiresAt) < Date.now()) return { status: 'expired' }
    return { status: s.status }
  })
  b.on('platform.connector.auth.cancel', (a: Args) => {
    m.pending.delete(String(a.state))
    return {}
  })
  b.on('platform.connector.auth.notify_admin', (a: Args, ctx) => {
    const p = pkg(a.name)
    const before = m.notified.some((n) => n.userId === ctx.user.id && n.name === p.name)
    if (!before) m.notified.push({ userId: ctx.user.id, name: p.name })
    return { sent: !before }
  })

  // ---------- 管理员 ----------
  const admin = { allowed: (u: { role: string }) => u.role === 'admin' }
  const catalogItem = (p: MockConnectorPkg) => {
    let connected = 0
    for (const [k, v] of m.accounts) if (k.endsWith(`:${p.name}`) && v.status === 'connected') connected++
    return {
      name: p.name,
      title: p.title,
      vendor: p.vendor,
      description: p.description,
      version: p.version,
      license: p.license,
      iconData: '',
      versions: [{ version: p.version, importedAt: '2026-12-16T01:00:00Z', current: true }],
      problems: [],
      enterpriseApp: p.app ? { kind: p.app, title: APP_TITLE[p.app], configured: appConfigured(p.app) } : null,
      supportsPersonal: p.modes.includes('personal'),
      supportsOrg: p.modes.includes('org'),
      grants: m.grants.get(p.name) ?? [],
      options: opts(p.name),
      usage: { connected, calls7d: connected * 7, outbound7d: connected },
      skills: skillItems(p),
    }
  }
  // 随连接器提供的技能全文：员工只能看开放给自己的，管理员看全部（ADR-419）
  b.on('platform.connector.skill.get', (a: Args, ctx: CallCtx) => {
    const [conn, name] = String(a.key ?? '').split('/')
    const p = m.packages.find((x) => x.name === conn)
    const sk = p?.skills?.find((x) => x.name === name)
    if (!p || !sk) throw notFound('技能不存在')
    if (ctx.user.role !== 'admin' && card(p, ctx.user.id).status === 'not_enabled') throw notFound('技能不存在')
    return {
      key: a.key,
      title: sk.title,
      connector: p.name,
      connectorTitle: p.title,
      content: sk.content,
      license: p.license,
    }
  })
  b.on('platform.connector.catalog', {
    ...admin,
    handler: () => ({
      dir: '/var/lib/zeokeel/connectors',
      importCommand: 'zeokeel connector import zeokeel-connectors-<日期>.tar',
      items: m.packages.map(catalogItem),
    }),
  })
  b.on('platform.connector.grant.set', {
    ...admin,
    handler: (a: Args) => {
      const p = pkg(a.name)
      const gs = (a.grants as Array<{ subjectType: MockGrant['subjectType']; subjectId?: string }>) ?? []
      m.grants.set(
        p.name,
        gs.map((g) => ({ ...g, label: g.subjectType === 'all' ? '全员' : (g.subjectId ?? '') })),
      )
      return catalogItem(p)
    },
  })
  b.on('platform.connector.options.set', {
    ...admin,
    handler: (a: Args) => {
      const p = pkg(a.name)
      const o = { ...opts(p.name) }
      if (typeof a.enabled === 'boolean') o.enabled = a.enabled
      if (typeof a.allowPersonalAuth === 'boolean') o.allowPersonalAuth = a.allowPersonalAuth
      if (typeof a.allowSessionRule === 'boolean') o.allowSessionRule = a.allowSessionRule
      m.options.set(p.name, o)
      return catalogItem(p)
    },
  })
  b.on('platform.connector.check', {
    ...admin,
    handler: (a: Args) => {
      const p = pkg(a.name)
      return {
        ok: !m.unreachable,
        items: p.domains.map((d) => ({ domain: d, ok: !m.unreachable, message: m.unreachable ? '连接超时' : '' })),
      }
    },
  })

  const appView = (a: MockEnterpriseApp) => {
    const configured = !!a.appId && a.hasSecret
    const usesConnector = m.packages.some(
      (p) =>
        (p.app === a.kind || (p.app === 'wecom_bot' && a.kind === 'wecom')) && (m.grants.get(p.name) ?? []).length > 0,
    )
    return {
      kind: a.kind,
      title: a.title,
      configured,
      idpId: a.kind === 'wechat_mp' || !configured ? null : `idp-${a.kind}`,
      idpName: a.kind === 'wechat_mp' || !configured ? '' : `${a.title}登录`,
      appId: a.appId,
      hasSecret: a.hasSecret,
      ...(a.agentId ? { agentId: a.agentId } : {}),
      ...(a.kind === 'wecom' ? { bot: a.bot ?? { botId: '', hasSecret: false } } : {}),
      uses:
        a.kind === 'wechat_mp'
          ? [
              { key: 'login', label: '扫码登录', state: 'na', detail: '' },
              { key: 'directory', label: '通讯录同步', state: 'na', detail: '' },
              { key: 'notify', label: '消息通知', state: 'na', detail: '' },
              { key: 'connector', label: '员工连接器', state: 'na', detail: '' },
              {
                key: 'bot',
                label: '企业机器人',
                state: 'off',
                detail: '还没有机器人使用公众号',
                link: '/admin/integrations/bots',
              },
            ]
          : [
              {
                key: 'login',
                label: '扫码登录',
                state: a.login ? 'on' : 'off',
                detail: a.login ? `登录页显示${a.title}扫码登录` : `登录页不显示${a.title}扫码登录`,
              },
              {
                key: 'directory',
                label: '通讯录同步',
                state: a.directory ? 'on' : 'off',
                detail: a.directory ? '按计划同步组织架构' : '不同步组织架构',
              },
              { key: 'notify', label: '消息通知', state: a.notify ? 'on' : 'off', detail: '' },
              {
                key: 'connector',
                label: '员工连接器',
                state: usesConnector ? 'on' : 'off',
                detail: usesConnector ? '' : '没有连接器使用',
                link: '/admin/integrations/connectors',
              },
              {
                key: 'bot',
                label: '企业机器人',
                state: 'off',
                detail: '没有机器人使用',
                link: '/admin/integrations/bots',
              },
            ],
    }
  }
  const findApp = (k: unknown) => {
    const a = m.apps.find((x) => x.kind === k)
    if (!a) throw notFound('企业应用不存在')
    return a
  }
  b.on('platform.enterprise_app.list', { ...admin, handler: () => ({ items: m.apps.map(appView) }) })
  b.on('platform.enterprise_app.save', {
    ...admin,
    handler: (a: Args) => {
      const app = findApp(a.kind)
      const appId = typeof a.appId === 'string' ? a.appId : app.appId
      if (!appId) throw invalid('请填写应用 ID', [{ field: 'appId', reason: 'required', message: '请填写应用 ID' }])
      if (!app.hasSecret && !a.secret)
        throw invalid('请填写应用 Secret', [{ field: 'secret', reason: 'required', message: '请填写应用 Secret' }])
      app.appId = appId
      if (a.secret) app.hasSecret = true
      if (typeof a.agentId === 'string') app.agentId = a.agentId
      if (app.kind === 'wecom' && typeof a.botId === 'string') {
        app.bot = { botId: a.botId, hasSecret: !!a.botSecret || !!app.bot?.hasSecret }
      }
      return appView(app)
    },
  })
  // 登录方式页下方的单点登录与 LDAP（原身份源页）：IM 身份源在上方各自一行，列表里不重复
  b.on('platform.idp.list', {
    ...admin,
    handler: () => ({
      items: m.apps
        .filter((a) => a.kind !== 'wechat_mp' && a.appId && a.hasSecret)
        .map((a) => ({
          id: `idp-${a.kind}`,
          kind: a.kind,
          name: `${a.title}登录`,
          enabled: a.login || a.directory || a.notify,
          config: {
            clientId: a.appId,
            ...(a.agentId ? { agentId: a.agentId } : {}),
            qrLogin: a.login,
            inAppLogin: a.login,
          },
          hasSecret: true,
          sync: null,
          linkedUsers: 0,
        })),
    }),
  })
  // 用途开关（ADR-422、423）：没有凭据时拒绝；lastLogin 为 true 时关闭登录返回 conflict
  b.on('platform.enterprise_app.set_use', {
    ...admin,
    handler: (a: Args) => {
      const app = findApp(a.kind)
      if (!app.appId || !app.hasSecret) throw invalid(`请先填写${app.title}的应用凭据（应用 ID 与 Secret）`, [])
      const use = a.use as 'login' | 'directory' | 'notify'
      if (use === 'login' && a.on === false && app.login && m.lastLogin) {
        throw new ApiFailure(409, 'conflict', '这是最后一个可用的登录方式，关闭后所有人都无法登录', {
          hint: '请先开启另一种登录方式（如其他企业应用的扫码登录或单点登录），再关闭它',
        })
      }
      app[use] = a.on === true
      return appView(app)
    },
  })
  // 账号密码登录（ADR-423）：没有开着扫码登录的应用时不能关闭
  b.on('platform.login.password.get', {
    ...admin,
    handler: () => ({ ...m.password, canTurnOff: m.apps.some((x) => x.login) }),
  })
  b.on('platform.login.password.set', {
    ...admin,
    handler: (a: Args) => {
      if (a.on === false && !m.apps.some((x) => x.login)) {
        throw new ApiFailure(409, 'conflict', '账号密码是最后一个可用的登录方式，关闭后所有人都无法登录', {
          hint: '请先开启飞书、钉钉、企业微信扫码登录，或单点登录、LDAP，再关闭账号密码登录',
        })
      }
      m.password.on = a.on === true
      return { ...m.password }
    },
  })
  b.on('platform.enterprise_app.clear', {
    ...admin,
    handler: (a: Args) => {
      const app = findApp(a.kind)
      if (app.kind === 'wecom') app.bot = { botId: '', hasSecret: false }
      else {
        app.appId = ''
        app.hasSecret = false
      }
      return appView(app)
    },
  })
  b.on('platform.enterprise_app.check', {
    ...admin,
    handler: (a: Args) => {
      const app = findApp(a.kind)
      const bad = app.appId.includes('bad')
      const items = [
        { key: 'app', label: '应用凭据', ok: !bad, message: bad ? '应用 ID 或 Secret 不对，请到对方后台核对' : '' },
      ]
      if (app.kind === 'wecom' && app.bot?.botId) items.push({ key: 'bot', label: '智能机器人', ok: true, message: '' })
      return { ok: items.every((i) => i.ok), items }
    },
  })
  return m
}

/** 给员工加一条使用记录（详情抽屉 "最近使用"）。 */
export function seedConnectorUse(m: ConnectorsMock, userId: string, name: string, summary: string, ok = true): void {
  const k = `${userId}:${name}`
  const list = m.recent.get(k) ?? []
  list.unshift({ at: new Date().toISOString(), summary, kind: 'read', ok })
  m.recent.set(k, list)
}

function skillItems(p: MockConnectorPkg) {
  return (p.skills ?? []).map((s) => ({
    key: `${p.name}/${s.name}`,
    name: s.name,
    title: s.title,
    description: s.description,
    overview: s.name === 'overview',
  }))
}

function skillFields(p: MockConnectorPkg, status: Status, enabled: boolean) {
  if (status === 'not_enabled') return { skills: [], skillsActive: false, skillsHint: '' }
  const active = enabled && (status === 'available' || status === 'error')
  const hint = active
    ? ''
    : !enabled
      ? `打开${p.title}后，助理会按这些技能帮你处理${p.title}里的事`
      : status === 'expired'
        ? `重新授权${p.title}后，这些技能会重新生效`
        : `授权${p.title}后，助理会按这些技能帮你处理${p.title}里的事`
  return { skills: skillItems(p), skillsActive: active, skillsHint: hint }
}
