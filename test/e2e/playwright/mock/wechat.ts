// 微信 ClawBot（第 21.12.5 节，ADR-303～306）的模拟：员工 platform.assistant.wechat.get / bind / update / unbind，
// 管理员 admin.get / admin.set。测试用 scan / confirm / problem 推进扫码与连接状态（模拟手机上的操作）。
import { ApiFailure, type Args, type MockBackend } from './backend.ts'

export interface MockWechatBinding {
  status: 'pending' | 'active' | 'expired' | 'none'
  notify: boolean
  qrUrl?: string
  qrState?: string
  qrExpiresAt?: string
  boundAt?: string
  lastInboundAt?: string
  problem?: string
}

export interface WechatMock {
  enabled: boolean
  baseUrl: string
  bindings: Map<string, MockWechatBinding>
  /** 手机扫了码（未确认）。 */
  scan(userId: string): void
  /** 手机上确认：绑定完成。 */
  confirm(userId: string): void
  problem(userId: string, problem: string | undefined): void
}

export function installWechat(b: MockBackend, opts: { enabled?: boolean } = {}): WechatMock {
  let qrSeq = 0
  const m: WechatMock = {
    enabled: opts.enabled ?? true,
    baseUrl: '',
    bindings: new Map(),
    scan(userId) {
      const x = m.bindings.get(userId)
      if (x?.status === 'pending') x.qrState = 'scaned'
    },
    confirm(userId) {
      const x = m.bindings.get(userId)
      if (x?.status !== 'pending') return
      m.bindings.set(userId, { status: 'active', notify: true, boundAt: new Date().toISOString() })
    },
    problem(userId, problem) {
      const x = m.bindings.get(userId)
      if (!x) return
      if (problem) x.problem = problem
      else delete x.problem
    },
  }
  const view = (userId: string) => {
    const x = m.bindings.get(userId)
    return { available: m.enabled, ...(x ? { binding: { ...x } } : {}) }
  }
  b.on('platform.assistant.wechat.get', (_a: Args, ctx) => view(ctx.user.id))
  b.on('platform.assistant.wechat.bind', (_a: Args, ctx) => {
    if (!m.enabled) throw new ApiFailure(503, 'unavailable', '管理员尚未开启微信助理，请联系管理员')
    qrSeq++
    m.bindings.set(ctx.user.id, {
      status: 'pending',
      notify: true,
      qrUrl: `https://liteapp.weixin.qq.com/q/mock${qrSeq}?bot_type=3`,
      qrState: 'wait',
      qrExpiresAt: new Date(Date.now() + 5 * 60_000).toISOString(),
    })
    return view(ctx.user.id)
  })
  b.on('platform.assistant.wechat.update', (a: Args, ctx) => {
    const x = m.bindings.get(ctx.user.id)
    if (x?.status === 'active') x.notify = a.notify === true
    return view(ctx.user.id)
  })
  b.on('platform.assistant.wechat.unbind', (_a: Args, ctx) => {
    m.bindings.delete(ctx.user.id)
    return view(ctx.user.id)
  })
  const admin = { allowed: (u: { role: string }) => u.role === 'admin' }
  const adminView = () => {
    const all = [...m.bindings.values()]
    return {
      enabled: m.enabled,
      baseUrl: m.baseUrl,
      defaultBaseUrl: 'https://ilinkai.weixin.qq.com',
      available: true,
      counts: {
        active: all.filter((x) => x.status === 'active').length,
        pending: all.filter((x) => x.status === 'pending').length,
        problem: all.filter((x) => x.status === 'expired' || (x.status === 'active' && !!x.problem)).length,
      },
    }
  }
  b.on('platform.assistant.wechat.admin.get', { ...admin, handler: () => adminView() })
  b.on('platform.assistant.wechat.admin.set', {
    ...admin,
    handler: (a: Args) => {
      if (typeof a.enabled === 'boolean') m.enabled = a.enabled
      if (typeof a.baseUrl === 'string') m.baseUrl = a.baseUrl
      return adminView()
    },
  })
  return m
}
