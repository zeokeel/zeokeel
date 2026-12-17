// 管理员 AI 助理与计费页的模拟数据（自 tests/mock/80-admin-assistant.spec.ts 复制，时间固定为 2026-12-15，视觉回归用，ADR-262）。
import type { Args, MockBackend } from './backend.ts'
import { installFeedback } from './messageActions.ts'
import { installPersona } from './persona.ts'
import { installWechat } from './wechat.ts'

const NOW = new Date('2026-12-15T02:00:00Z')
const MONTH = '2026-12'

export function installAdminAssistant(
  backend: MockBackend,
  opts: { enforcing?: boolean; pricesComplete?: boolean } = {},
) {
  installWechat(backend, { enabled: false }) // 「微信 ClawBot」卡片（mock/wechat.ts）
  installFeedback(backend, undefined) // 「回答反馈」卡片（mock/messageActions.ts），默认无评价
  const users = [...backend.users.values()]
  const [u1, u2, u3, u4] = [users[0], users[1] ?? users[0], users[2] ?? users[0], users[3] ?? users[0]]
  if (!u1 || !u2 || !u3 || !u4) throw new Error('缺少模拟用户')
  const member = (u: { id: string; displayName: string }) => ({ id: u.id, displayName: u.displayName, isPrimary: true })
  backend.on('platform.org.tree', () => ({
    departments: [
      { id: 'd-legal', name: '法务部', parentId: null, depth: 0, members: [member(u1), member(u2)] },
      { id: 'd-rd', name: '研发部', parentId: null, depth: 0, members: [member(u3), member(u4)] },
    ],
  }))
  const state = { enforcing: opts.enforcing ?? false, suspended: [] as string[] }
  backend.on('platform.agent.readiness', () => ({
    ready: true,
    billingMode: state.enforcing ? 'enforcing' : 'metering',
    items: [
      { key: 'assistant_enabled', status: 'ok', blocking: false, facts: { setting: 'assistant.enabled' } },
      { key: 'model', status: 'ok', blocking: false, facts: { model: 'deepseek-v4' } },
      opts.pricesComplete
        ? { key: 'price', status: 'ok', blocking: false, facts: { models: 1, missingModels: [] } }
        : { key: 'price', status: 'warn', blocking: false, facts: { models: 2, missingModels: ['qwen-max'] } },
      { key: 'billing', status: 'info', blocking: false, facts: { enabled: state.enforcing } },
      { key: 'budget', status: 'ok', blocking: false, facts: { orgAvailable: 37699.5 } },
      { key: 'runtime', status: 'warn', blocking: false, facts: { reason: 'userns 不可用' } },
      { key: 'browser', status: 'off', blocking: false, facts: {} },
      { key: 'skills', status: 'info', blocking: false, facts: { enabled: 1 } },
      { key: 'mcp', status: 'info', blocking: false, facts: { grants: 0 } },
      { key: 'suspended', status: 'info', blocking: false, facts: { count: state.suspended.length } },
    ],
  }))
  const acc = (id: string, ownerType: string, ownerId: string, budget: number, used: number) => ({
    id,
    ownerType,
    ownerId,
    period: `${MONTH}-01`,
    budget,
    used,
    carryOver: 0,
    updatedAt: NOW.toISOString(),
  })
  backend.on('platform.billing.account.list', () => ({
    items: [
      acc('a-org', 'org', 'org', 50000, 12300.5),
      acc('a-legal', 'department', 'd-legal', 12000, 11200),
      acc('a-rd', 'department', 'd-rd', 1000, 300),
    ],
  }))
  backend.on('platform.billing.price.list', () => ({
    items: [
      {
        modelId: 'deepseek-v4',
        inputPerMtok: 2,
        outputPerMtok: 8,
        cacheReadPerMtok: 0.5,
        currency: 'CNY',
        effectiveFrom: `${MONTH}-01T00:00:00Z`,
        effectiveTo: null,
      },
    ],
  }))
  const costs: Record<string, number> = { [u1.id]: 11000.25, [u2.id]: 200, [u3.id]: 150, [u4.id]: 100.25 }
  const deptOf = (id: string) => (id === u1.id || id === u2.id ? 'd-legal' : 'd-rd')
  backend.on('platform.billing.usage.summary', (a: Args) => {
    const dept = a.departmentId as string | undefined
    const user = a.userId as string | undefined
    const ids = Object.keys(costs).filter((id) => (!dept || deptOf(id) === dept) && (!user || id === user))
    const byKey: Record<string, number> = {}
    for (const id of ids) {
      const key =
        a.groupBy === 'user'
          ? id
          : a.groupBy === 'department'
            ? deptOf(id)
            : a.groupBy === 'app'
              ? 'crm'
              : 'deepseek-v4'
      byKey[key] = (byKey[key] ?? 0) + (costs[id] ?? 0)
    }
    const items = Object.entries(byKey).map(([key, cost]) => ({
      key,
      calls: 12,
      inputTokens: 120000,
      outputTokens: 34000,
      cacheReadTokens: 0,
      cost,
      currency: 'CNY',
    }))
    const total = items.reduce((s, i) => s + i.cost, 0)
    return {
      groupBy: a.groupBy,
      items,
      totals: {
        calls: 12 * items.length,
        inputTokens: 120000 * items.length,
        outputTokens: 34000 * items.length,
        cacheReadTokens: 0,
        costs: [{ currency: 'CNY', cost: total }],
      },
      truncated: false,
    }
  })
  backend.on('platform.billing.usage.query', (a: Args) => {
    const user = a.userId as string | undefined
    const ids = Object.keys(costs).filter((id) => !user || id === user)
    return {
      items: ids.map((id, i) => ({
        id: i + 1,
        at: NOW.toISOString(),
        userId: id,
        departmentId: deptOf(id),
        app: 'crm',
        purpose: 'personal',
        taskId: `t-${i}`,
        modelId: 'deepseek-v4',
        inputTokens: 1200,
        outputTokens: 340,
        cacheReadTokens: 0,
        cost: 0.0312,
        currency: 'CNY',
      })),
    }
  })
  backend.on('platform.assistant.suspension.list', () => ({
    items: state.suspended.map((userId) => ({ userId, at: NOW.toISOString(), by: u1.id })),
  }))
  backend.on('platform.assistant.suspension.set', (a: Args) => {
    const id = String(a.userId)
    state.suspended = a.suspended ? [...new Set([...state.suspended, id])] : state.suspended.filter((x) => x !== id)
    return { userId: id, suspended: Boolean(a.suspended) }
  })
  const defaults: Record<string, unknown> = {}
  backend.on('platform.settings.get', () => ({ settings: { ...defaults } }))
  backend.on('platform.settings.update', (a: Args) => {
    if (a.key === 'billing.enforce') state.enforcing = Boolean(a.value)
    if (a.values) Object.assign(defaults, a.values as Record<string, unknown>)
    return { key: a.key, value: a.value }
  })
  // 「助理人设与组织守则」卡片（ADR-256）
  if (!backend.caps.has('platform.agent.admin.persona.get')) installPersona(backend)
  return { u1, u2, u3, u4, state, defaults }
}
