// 助理 "总是允许" 规则（第 21.8.5 节，ADR-264～266）的模拟能力。结构按后端 internal/platform/agent_auto_rule_caps.go：
// options（按确认卡给出可选范围）、create（同范围延长）、list、revoke、hits、policy.get / set（管理员，只给数量）。
// 剧本见 assistant.ts：消息含 "网页资料" 与 "新建客户" 时，读过网页后新建客户——有规则直接执行并写 auto_rule_applied，否则弹确认卡。
import { type Args, type CallCtx, type MockBackend, newId, notFound } from './backend.ts'

export interface MockAutoRule {
  id: string
  userId: string
  scope: 'object' | 'capability'
  app: string
  object?: string
  capabilityId?: string
  label: string
  covers: string[]
  createdAt: string
  expiresAt: string
  revoked: boolean
  lastUsedAt?: string
  useCount: number
}

export interface AutoRuleMock {
  rules: MockAutoRule[]
  hits: Array<{ ruleId: string; at: string; title: string; conversationId?: string; taskId?: string }>
  policy: { enabled: boolean; maxRisk: 'low' | 'medium' }
  /** 本人生效中、覆盖该能力的规则。 */
  match: (userId: string, capabilityId: string) => MockAutoRule | undefined
  /** 记录一次命中。 */
  hit: (rule: MockAutoRule, title: string, conversationId?: string, taskId?: string) => void
}

const now = () => new Date().toISOString()
const OBJECT_COVERS: Record<string, string[]> = { customer: ['新建客户', '修改客户', '转移客户负责人'] }
const TITLES: Record<string, string> = { 'crm.customer.create': '新建客户', 'crm.customer.update': '修改客户' }

export function installAutoRule(b: MockBackend): AutoRuleMock {
  const m: AutoRuleMock = {
    rules: [],
    hits: [],
    policy: { enabled: true, maxRisk: 'medium' },
    match(userId, capabilityId) {
      if (!m.policy.enabled) return undefined
      const [app, object] = capabilityId.split('.')
      return m.rules.find(
        (r) =>
          r.userId === userId &&
          !r.revoked &&
          r.expiresAt > now() &&
          r.app === app &&
          ((r.scope === 'capability' && r.capabilityId === capabilityId) ||
            (r.scope === 'object' && r.object === object)),
      )
    },
    hit(rule, title, conversationId, taskId) {
      rule.useCount += 1
      rule.lastUsedAt = now()
      m.hits.unshift({
        ruleId: rule.id,
        at: now(),
        title,
        ...(conversationId ? { conversationId } : {}),
        ...(taskId ? { taskId } : {}),
      })
    },
  }
  const mine = (ctx: CallCtx, id: string) => {
    const r = m.rules.find((x) => x.id === id)
    if (!r || r.userId !== ctx.user.id) throw notFound('规则不存在')
    return r
  }
  const scopesOf = (cap: string) => {
    const [, object] = cap.split('.')
    const title = TITLES[cap] ?? cap
    const out: Array<{ scope: 'object' | 'capability'; label: string; covers: string[] }> = []
    const covers = object ? OBJECT_COVERS[object] : undefined
    if (covers) out.push({ scope: 'object', label: '客户关系管理 · 新建/修改客户', covers })
    out.push({ scope: 'capability', label: `客户关系管理 · ${title}`, covers: [title] })
    return out
  }
  const eligible = (cap: string) => cap === 'crm.customer.create' || cap === 'crm.customer.update'

  b.on('platform.assistant.auto_rule.options', (a: Args, ctx) => {
    const c = b.confirmations.get(String(a.confirmationId))
    if (!c || c.user.id !== ctx.user.id) throw notFound('确认不存在')
    if (!m.policy.enabled) return { eligible: false, reason: 'disabled', scopes: [] }
    if (!eligible(c.capability)) return { eligible: false, reason: 'verb', scopes: [] }
    if (c.status !== 'pending') return { eligible: false, reason: 'decided', scopes: [] }
    return { eligible: true, scopes: scopesOf(c.capability), days: [30, 90, 180, 365], defaultDays: 90 }
  })
  b.on('platform.assistant.auto_rule.create', (a: Args, ctx) => {
    const c = b.confirmations.get(String(a.confirmationId))
    if (!c || c.user.id !== ctx.user.id) throw notFound('确认不存在')
    const opt = scopesOf(c.capability).find((s) => s.scope === a.scope)
    if (!opt) throw notFound('范围不存在')
    const [app = '', object] = c.capability.split('.')
    const expiresAt = new Date(Date.now() + Number(a.days ?? 90) * 86_400_000).toISOString()
    const same = m.rules.find(
      (r) =>
        r.userId === ctx.user.id &&
        !r.revoked &&
        r.scope === opt.scope &&
        (opt.scope === 'object' ? r.object === object : r.capabilityId === c.capability),
    )
    if (same) {
      same.expiresAt = expiresAt
      return { ...same, extended: true }
    }
    const r: MockAutoRule = {
      id: newId(),
      userId: ctx.user.id,
      scope: opt.scope,
      app,
      ...(opt.scope === 'object' ? { object: object ?? '' } : { capabilityId: c.capability }),
      label: opt.label,
      covers: opt.covers,
      createdAt: now(),
      expiresAt,
      revoked: false,
      useCount: 0,
    }
    m.rules.push(r)
    return { ...r, extended: false }
  })
  b.on('platform.assistant.auto_rule.list', (_a: Args, ctx) => ({
    items: m.rules
      .filter((r) => r.userId === ctx.user.id && !r.revoked)
      .map((r) => ({
        id: r.id,
        scope: r.scope,
        label: r.label,
        covers: r.covers,
        createdAt: r.createdAt,
        expiresAt: r.expiresAt,
        expired: r.expiresAt <= now(),
        lastUsedAt: r.lastUsedAt ?? null,
        useCount: r.useCount,
      })),
    policy: m.policy,
  }))
  b.on('platform.assistant.auto_rule.revoke', (a: Args, ctx) => {
    const r = mine(ctx, String(a.ruleId))
    r.revoked = true
    return { ruleId: r.id, revoked: true }
  })
  b.on('platform.assistant.auto_rule.hits', (a: Args, ctx) => {
    const r = mine(ctx, String(a.ruleId))
    return { items: m.hits.filter((h) => h.ruleId === r.id) }
  })
  b.on('platform.assistant.auto_rule.policy.get', () => {
    const active = m.rules.filter((r) => !r.revoked && r.expiresAt > now())
    return { ...m.policy, activeRules: active.length, users: new Set(active.map((r) => r.userId)).size }
  })
  b.on('platform.assistant.auto_rule.policy.set', (a: Args) => {
    if (typeof a.enabled === 'boolean') m.policy.enabled = a.enabled
    if (a.maxRisk === 'low' || a.maxRisk === 'medium') m.policy.maxRisk = a.maxRisk
    return { ...m.policy }
  })
  return m
}
