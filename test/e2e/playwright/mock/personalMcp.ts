// 我的 MCP 连接（第 10.14.10 节，ADR-339～342）的模拟：员工 platform.federation.mine.*、管理员 platform.federation.personal.get / set，
// 以及对话剧本：消息含 "工单 A-1" → 调用个人连接的工具成功；含 "工单 B-2" → 连接失败。
import { type Args, type CallCtx, forbidden, invalid, type MockBackend, notFound } from './backend.ts'
import { advanceStdio, installPersonalMcpStdio, type MockStdio, stdioView } from './personalMcpStdio.ts'

export interface MockMcpServer {
  id: string
  ownerId: string
  title: string
  url: string
  transport: 'streamable' | 'sse' | 'stdio'
  enabled: boolean
  token: string
  headers: Record<string, string>
  tools: Array<{ name: string; title?: string; description?: string; readOnly: boolean }>
  lastError: string | null
  off: Set<string>
  createdAt: string
  /** 登录授权的连接（ADR-377）与授权过期（ADR-380）。 */
  authKind?: 'static' | 'oauth'
  needsReauth?: boolean
  /** 在电脑环境里运行的连接（ADR-413，mock/personalMcpStdio.ts）。 */
  stdio?: MockStdio
}

/** 自定义连接的登录授权流程（ADR-379）：授权完成才建连接。 */
export interface MockMcpFlow {
  id: string
  state: string
  ownerId: string
  serverId?: string
  title: string
  url: string
  status: 'waiting' | 'done' | 'failed' | 'expired'
  resultId?: string
  error?: string
}

export interface PersonalMcpMock {
  allowed: boolean
  servers: MockMcpServer[]
  flows: MockMcpFlow[]
}

const TOOLS = [
  { name: 'get_issue', title: '查看工单', description: '按编号读取工单详情', readOnly: true },
  { name: 'close_issue', title: '关闭工单', description: '关闭一个工单并写备注', readOnly: false },
]

/** 模拟连接外部服务：地址含 down → 连不上；含 secure 且没有令牌 → 身份验证失败。 */
function probe(url: string, token: string): { tools: MockMcpServer['tools']; error: string | null } {
  if (url.includes('down')) return { tools: [], error: '地址无法访问：服务没有在运行或端口不对，请检查地址' }
  if (url.includes('secure') && token !== 'tok-ok') return { tools: [], error: '身份验证失败：请检查访问令牌或请求头' }
  return { tools: TOOLS, error: null }
}

let seq = 0
const newId = () => `0193c0de-0000-7000-8000-${String(++seq).padStart(12, '0')}`

// 内置推荐连接（与后端 internal/federation/presets.go 一致，ADR-497）
export const MCP_PRESETS = [
  { key: 'notion', title: 'Notion', url: 'https://mcp.notion.com/mcp', description: '搜索、阅读和编辑你有权限的 Notion 页面与数据库' },
  { key: 'tencent-docs', title: '腾讯文档', url: 'https://docs.qq.com/openapi/mcp', description: '查找、阅读和编辑你的腾讯文档、表格' },
  { key: 'linear', title: 'Linear', url: 'https://mcp.linear.app/mcp', description: '查看和更新你在 Linear 里的议题、项目' },
]

export function installPersonalMcp(b: MockBackend, init: Partial<PersonalMcpMock> = {}): PersonalMcpMock {
  const m: PersonalMcpMock = { allowed: true, servers: [], flows: [], ...init }
  const baseView = (s: MockMcpServer, conv?: string) => ({
    id: s.id,
    title: s.title,
    url: s.url,
    transport: s.transport,
    enabled: s.enabled,
    sessionEnabled: conv ? !s.off.has(conv) : true,
    authSet: s.token !== '',
    headerNames: Object.keys(s.headers).sort(),
    toolPrefix: `mcp__${s.title.toLowerCase().replace(/[^a-z0-9]/g, '') || 'c0193'}__`,
    toolCount: s.tools.length,
    tools: s.tools,
    toolsAt: s.lastError ? null : s.createdAt,
    lastError: s.lastError,
    createdAt: s.createdAt,
    updatedAt: s.createdAt,
    authKind: s.authKind ?? 'static',
    needsReauth: s.needsReauth ?? false,
    stdio: s.stdio ? stdioView(s.stdio) : null,
  })
  const view = (s: MockMcpServer, conv?: string) => {
    advanceStdio(s)
    return baseView(s, conv)
  }
  const mine = (ctx: CallCtx, id: unknown) => {
    const s = m.servers.find((x) => x.id === id && x.ownerId === ctx.user.id)
    if (!s) throw notFound('MCP 连接不存在')
    return s
  }
  const needAllowed = () => {
    if (!m.allowed) throw forbidden('管理员已关闭个人 MCP 连接')
  }
  installPersonalMcpStdio(b, m, { view, mine, needAllowed, newId })
  b.on('platform.federation.mine.list', (a: Args, ctx) => ({
    allowed: m.allowed,
    max: 20,
    presets: MCP_PRESETS,
    servers: m.servers
      .filter((s) => s.ownerId === ctx.user.id)
      .map((s) => view(s, a.conversationId as string | undefined)),
  }))
  b.on('platform.federation.mine.test', (a: Args, ctx) => {
    needAllowed()
    const saved = a.id ? mine(ctx, a.id) : undefined
    const url = String(a.url ?? saved?.url ?? '')
    const token = String(a.token ?? saved?.token ?? '')
    const r = probe(url, token)
    return r.error
      ? { ok: false, toolCount: 0, tools: [], error: r.error, tookMs: 30 }
      : { ok: true, toolCount: r.tools.length, tools: r.tools, tookMs: 30 }
  })
  b.on('platform.federation.mine.add', (a: Args, ctx) => {
    needAllowed()
    if (!String(a.title ?? '').trim()) throw invalid('请填写连接名称', [])
    const token = String(a.token ?? '')
    const r = probe(String(a.url), token)
    const s: MockMcpServer = {
      id: newId(),
      ownerId: ctx.user.id,
      title: String(a.title),
      url: String(a.url),
      transport: (a.transport as MockMcpServer['transport']) ?? 'streamable',
      enabled: true,
      token,
      headers: (a.headers as Record<string, string>) ?? {},
      tools: r.tools,
      lastError: r.error,
      off: new Set(),
      createdAt: '2026-12-16T09:00:00Z',
    }
    m.servers.push(s)
    return view(s)
  })
  b.on('platform.federation.mine.update', (a: Args, ctx) => {
    const s = mine(ctx, a.id)
    if (a.enabled === true && !s.enabled) needAllowed()
    let refetch = false
    if (typeof a.title === 'string') s.title = a.title
    if (typeof a.url === 'string' && a.url !== s.url) {
      s.url = a.url
      refetch = true
    }
    if (a.transport) s.transport = a.transport as MockMcpServer['transport']
    if (a.clearToken) {
      s.token = ''
      refetch = true
    }
    if (typeof a.token === 'string') {
      s.token = a.token
      refetch = true
    }
    if (a.headers) {
      s.headers = a.headers as Record<string, string>
      refetch = true
    }
    if (typeof a.enabled === 'boolean') s.enabled = a.enabled
    if (refetch) {
      const r = probe(s.url, s.token)
      s.lastError = r.error
      if (!r.error) s.tools = r.tools
    }
    return view(s)
  })
  b.on('platform.federation.mine.refresh', (a: Args, ctx) => {
    needAllowed()
    const s = mine(ctx, a.id)
    const r = probe(s.url, s.token)
    s.lastError = r.error
    if (!r.error) s.tools = r.tools
    return view(s)
  })
  b.on('platform.federation.mine.delete', (a: Args, ctx) => {
    const s = mine(ctx, a.id)
    m.servers.splice(m.servers.indexOf(s), 1)
    return { id: s.id, deleted: true }
  })
  b.on('platform.federation.mine.session.set', (a: Args, ctx) => {
    const s = mine(ctx, a.id)
    const conv = String(a.conversationId)
    if (a.enabled) s.off.delete(conv)
    else s.off.add(conv)
    return { id: s.id, conversationId: conv, enabled: !!a.enabled }
  })
  const stats = () => ({
    allowed: m.allowed,
    servers: m.servers.length,
    users: new Set(m.servers.map((s) => s.ownerId)).size,
    enabledServers: m.servers.filter((s) => s.enabled).length,
  })
  const admin = { allowed: (u: { role: string }) => u.role === 'admin' }
  b.on('platform.federation.personal.get', { ...admin, handler: stats })
  b.on('platform.federation.personal.set', {
    ...admin,
    handler: (a: Args) => {
      m.allowed = !!a.allowed
      return stats()
    },
  })
  installPersonalMcpAuth(b, m, view, mine, needAllowed)
  if (!b.caps.has('platform.federation.list'))
    b.on('platform.federation.list', { ...admin, handler: () => ({ servers: [] }) })
  return m
}

/** 预置某人的一个连接。 */
export function seedPersonalMcp(m: PersonalMcpMock, ownerId: string, o: Partial<MockMcpServer> = {}): MockMcpServer {
  const s: MockMcpServer = {
    id: newId(),
    ownerId,
    title: '工单系统',
    url: 'http://10.0.0.8:8080/mcp',
    transport: 'streamable',
    enabled: true,
    token: 'tok-ok',
    headers: {},
    tools: TOOLS,
    lastError: null,
    off: new Set(),
    createdAt: '2026-12-16T09:00:00Z',
    ...o,
  }
  m.servers.push(s)
  return s
}

/** 对话剧本：消息含 "工单 A-1"（成功）或 "工单 B-2"（连接失败）时调用个人 MCP 工具；返回 true 表示已处理。 */
export function mcpScript<T extends { goal: string }>(
  t: T,
  push: (t: T, type: string, payload?: Record<string, unknown>) => void,
  finish: (t: T, text: string) => void,
): boolean {
  const ok = t.goal.includes('工单 A-1')
  if (!ok && !t.goal.includes('工单 B-2')) return false
  const mcp = { connectionId: 'c1', connection: '工单系统', tool: 'get_issue', toolTitle: '查看工单' }
  push(t, 'tool_started', {
    turnSeq: 1,
    callId: 'm1',
    capabilityId: 'mcp__jira__get_issue',
    title: '工单系统 · 查看工单',
    sideEffect: false,
    mcp,
  })
  if (ok) {
    push(t, 'tool_result', { callId: 'm1', capabilityId: 'mcp__jira__get_issue', ok: true, sideEffect: false, mcp })
    push(t, 'origin_changed', { from: 'user_directive', to: 'autonomous', reason: 'external_tool' })
    finish(t, '工单 A-1 的状态是「处理中」，负责人是王工。')
  } else {
    push(t, 'tool_result', {
      callId: 'm1',
      capabilityId: 'mcp__jira__get_issue',
      ok: false,
      sideEffect: false,
      mcp: { ...mcp, error: '连接超时（60 秒内没有响应）：请检查地址是否正确、服务是否在运行' },
    })
    finish(t, '工单系统暂时连不上，请稍后再试或检查连接。')
  }
  return true
}

const CALLBACK = 'https://paas.example.com/federation/mcp-callback'

/**
 * 自定义连接的探测与登录授权（第 23.5.6.1 节，ADR-377～380）。地址约定：
 * 含 down → 连不上；含 secure → 需要令牌（tok-ok 正确）；含 oauth → 需要登录授权，其中含 noreg 且没填 Client ID → 需要登记应用；
 * 授权地址直接指向本站回调页（模拟对方同意）：含 deny → 对方返回拒绝；含 slow → 停在一个普通页面（不完成）。
 */
function installPersonalMcpAuth(
  b: MockBackend,
  m: PersonalMcpMock,
  view: (s: MockMcpServer) => unknown,
  mine: (ctx: CallCtx, id: unknown) => MockMcpServer,
  needAllowed: () => void,
) {
  const newFlow = (ownerId: string, title: string, url: string, serverId?: string) => {
    const f: MockMcpFlow = {
      id: newId(),
      state: `st-${++seq}`,
      ownerId,
      title,
      url,
      status: 'waiting',
      ...(serverId ? { serverId } : {}),
    }
    m.flows.push(f)
    const authorizeUrl = url.includes('slow')
      ? '/me/mcp-connections#waiting-for-authorization'
      : url.includes('deny')
        ? `/federation/mcp-callback?state=${f.state}&error=access_denied`
        : `/federation/mcp-callback?state=${f.state}&code=c-${f.state}`
    return { flowId: f.id, authorizeUrl, expiresAt: '2026-12-16T10:00:00Z' }
  }
  b.on('platform.federation.mine.connect', (a: Args, ctx) => {
    needAllowed()
    const url = String(a.url ?? '')
    const token = String(a.token ?? '')
    const out = { callbackUrl: CALLBACK }
    if (url.includes('down'))
      return { ...out, result: 'unreachable', error: '地址无法访问：服务没有在运行或端口不对，请检查地址' }
    if (url.includes('oauth') || MCP_PRESETS.some((p) => p.url === url)) {
      if (url.includes('noreg') && !String(a.clientId ?? '').trim()) return { ...out, result: 'need_client_id' }
      return { ...out, result: 'authorize', ...newFlow(ctx.user.id, String(a.title), url) }
    }
    if (url.includes('secure')) {
      if (token === 'tok-ok') return { ...out, result: 'ready', toolCount: TOOLS.length, tools: TOOLS }
      return token
        ? { ...out, result: 'need_token', error: '访问令牌不对或已失效：请到对方系统重新获取后再试' }
        : { ...out, result: 'need_token' }
    }
    return { ...out, result: 'ready', toolCount: TOOLS.length, tools: TOOLS }
  })
  b.on('platform.federation.mine.auth.finish', (a: Args, ctx) => {
    const f = m.flows.find((x) => x.state === a.state && x.ownerId === ctx.user.id && x.status === 'waiting')
    if (!f) throw invalid('授权请求无效或已过期，请回到原页面重新授权', [])
    if (a.error || !a.code) {
      f.status = 'failed'
      f.error = a.error === 'access_denied' ? '你在对方页面没有同意授权，连接没有建立' : '对方服务没有完成授权，请重试'
      return { status: 'failed', error: f.error }
    }
    let s = f.serverId ? m.servers.find((x) => x.id === f.serverId) : undefined
    if (s) {
      s.needsReauth = false
      s.lastError = null
    } else {
      s = {
        id: newId(),
        ownerId: ctx.user.id,
        title: f.title,
        url: f.url,
        transport: 'streamable',
        enabled: true,
        token: '',
        headers: {},
        tools: TOOLS,
        lastError: null,
        off: new Set(),
        createdAt: '2026-12-16T09:00:00Z',
        authKind: 'oauth',
      }
      m.servers.push(s)
    }
    f.status = 'done'
    f.resultId = s.id
    return { status: 'done', connection: view(s) }
  })
  const flowOf = (ctx: CallCtx, id: unknown) => {
    const f = m.flows.find((x) => x.id === id && x.ownerId === ctx.user.id)
    if (!f) throw notFound('授权流程不存在')
    return f
  }
  b.on('platform.federation.mine.auth.status', (a: Args, ctx) => {
    const f = flowOf(ctx, a.flowId)
    const conn = f.resultId ? m.servers.find((x) => x.id === f.resultId) : undefined
    return { status: f.status, ...(f.error ? { error: f.error } : {}), ...(conn ? { connection: view(conn) } : {}) }
  })
  b.on('platform.federation.mine.auth.cancel', (a: Args, ctx) => {
    const f = flowOf(ctx, a.flowId)
    const cancelled = f.status === 'waiting'
    if (cancelled) f.status = 'expired'
    return { flowId: f.id, cancelled }
  })
  b.on('platform.federation.mine.reauthorize', (a: Args, ctx) => {
    needAllowed()
    const s = mine(ctx, a.id)
    if (s.authKind !== 'oauth') throw invalid('这个连接不是登录授权的，不需要重新授权', [])
    return newFlow(ctx.user.id, s.title, s.url, s.id)
  })
}
