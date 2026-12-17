// 登录设备（ADR-292）与应用使用情况（ADR-291）的模拟：platform.me.session.* / platform.user.session.* / platform.app.usage。
import { ApiFailure, type Args, type MockBackend } from './backend.ts'

export interface MockSession {
  id: string
  userId: string
  current?: boolean
  browser: string
  os: string
  deviceType: 'desktop' | 'mobile' | 'tablet' | 'app'
  ip?: string
  ipKind: 'private' | 'public' | 'unknown'
  createdAt: string
  lastSeenAt: string
  authMethods: string[]
}

export interface AdminOpsMock {
  sessions: MockSession[]
}

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()

function days(n: number, f: (i: number) => Record<string, number>) {
  const out = []
  for (let i = n - 1; i >= 0; i--) {
    const d = new Date(Date.now() - i * 86_400_000)
    out.push({ date: d.toISOString().slice(0, 10), ...f(n - 1 - i) })
  }
  return out
}

export function installAdminOps(b: MockBackend): AdminOpsMock {
  const ids = [...b.users.values()].map((u) => u.id)
  const mk = (userId: string, id: string, o: Partial<MockSession>): MockSession => ({
    id,
    userId,
    browser: 'Chrome',
    os: 'Windows',
    deviceType: 'desktop',
    ip: '10.20.1.15',
    ipKind: 'private',
    createdAt: ago(60 * 26),
    lastSeenAt: ago(2),
    authMethods: ['pwd'],
    ...o,
  })
  const m: AdminOpsMock = { sessions: [] }
  for (const uid of ids) {
    m.sessions.push(
      mk(uid, `${uid.slice(0, 8)}cur00000000000000`.slice(0, 24), { current: true, browser: 'Edge', lastSeenAt: ago(0) }),
      mk(uid, `${uid.slice(0, 8)}mob00000000000000`.slice(0, 24), {
        browser: '企业微信',
        os: 'iOS',
        deviceType: 'mobile',
        ip: '203.0.113.24',
        ipKind: 'public',
        lastSeenAt: ago(45),
        createdAt: ago(60 * 24 * 3),
      }),
      mk(uid, `${uid.slice(0, 8)}mac00000000000000`.slice(0, 24), {
        browser: 'Safari',
        os: 'macOS',
        ip: '10.20.3.88',
        lastSeenAt: ago(60 * 20),
        createdAt: ago(60 * 24 * 6),
        authMethods: ['pwd', 'totp'],
      }),
    )
  }
  const view = (s: MockSession, withCurrent: boolean) => {
    const { userId: _u, current, ...rest } = s
    return withCurrent ? { ...rest, current: !!current } : rest
  }
  b.on('platform.me.session.list', (_a: Args, ctx) => ({
    items: m.sessions.filter((s) => s.userId === ctx.user.id).map((s) => view(s, true)),
  }))
  b.on('platform.me.session.revoke', (a: Args, ctx) => {
    const s = m.sessions.find((x) => x.id === a.id && x.userId === ctx.user.id)
    if (s?.current) throw new ApiFailure(400, 'validation_failed', '当前设备请用 "退出登录"')
    if (!s) return { revoked: false }
    m.sessions = m.sessions.filter((x) => x !== s)
    return { revoked: true }
  })
  b.on('platform.me.session.revoke_others', (_a: Args, ctx) => {
    const before = m.sessions.length
    m.sessions = m.sessions.filter((x) => x.userId !== ctx.user.id || x.current)
    return { revoked: before - m.sessions.length }
  })
  b.on('platform.user.session.list', (a: Args) => ({
    items: m.sessions.filter((s) => s.userId === a.userId).map((s) => view(s, false)),
  }))
  b.on('platform.user.session.revoke', (a: Args) => {
    const before = m.sessions.length
    m.sessions = m.sessions.filter((x) => !(x.userId === a.userId && x.id === a.id))
    return { revoked: before !== m.sessions.length }
  })
  b.on('platform.user.revoke_sessions', (a: Args) => {
    m.sessions = m.sessions.filter((x) => x.userId !== a.id)
    return { revoked: true }
  })
  b.on('platform.app.usage', (a: Args) => ({
    app: a.app,
    generatedAt: new Date().toISOString(),
    sections: ['activity', 'roles', 'approvals', 'data', 'assistant', 'errors'],
    activity: {
      active7: 18,
      active30: 26,
      prevActive7: 14,
      daily: days(30, (i) => ({ users: ([4, 9, 11, 12, 10, 3, 2][i % 7] ?? 0) + Math.floor(i / 6), calls: 40 + i * 3 })),
    },
    roles: [
      { id: 'owner', title: '应用负责人', level: 'owner', members: 1 },
      { id: 'developer', title: '应用开发者', level: 'developer', members: 2 },
      { id: 'biz_admin', title: '业务管理员', level: 'biz_admin', members: 1 },
      { id: 'sales', name: 'sales', title: '销售', level: 'business', members: 14 },
      { id: 'manager', name: 'manager', title: '销售经理', level: 'business', members: 3 },
    ],
    approvals: {
      open: 5,
      overdue: 2,
      oldest: [
        { title: '报价单 Q-2026-118 审批', assignee: '王经理', since: ago(60 * 24 * 4), dueAt: ago(60 * 24 * 2), overdue: true },
        { title: '合同 C-0931 审批', assignee: '李总监', since: ago(60 * 30), dueAt: ago(60 * 6), overdue: true },
        { title: '折扣申请 D-204', assignee: '王经理', since: ago(60 * 5), overdue: false },
      ],
    },
    data: {
      new30: 214,
      objects: [
        { name: 'customer', title: '客户', total: 1286, new7: 31, new30: 120, daily: days(30, (i) => ({ count: (i * 7) % 9 })) },
        { name: 'opportunity', title: '商机', total: 412, new7: 12, new30: 64, daily: days(30, (i) => ({ count: (i * 5) % 4 })) },
        { name: 'quote', title: '报价单', total: 233, new7: 6, new30: 30, daily: days(30, (i) => ({ count: i % 3 === 0 ? 2 : 0 })) },
      ],
    },
    assistant: {
      calls30: 342,
      failed30: 11,
      failureRate: 0.0322,
      users30: 9,
      daily: days(30, (i) => ({ calls: 8 + (i % 6), failed: i % 9 === 0 ? 1 : 0 })),
    },
    errors: {
      count7: 9,
      items: [
        { capability: 'crm.quote.submit', title: '提交报价单', code: 'validation_failed', kind: 'user', count: 6, lastAt: ago(90) },
        { capability: 'crm.customer.import', title: '导入客户', code: 'internal', kind: 'system', count: 3, lastAt: ago(60 * 26) },
      ],
    },
  }))
  return m
}
