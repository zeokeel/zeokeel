// /admin/assistant 就绪清单的纯逻辑（platform.agent.readiness，第 20.6.6 节，ADR-209）。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export type ReadinessStatus = 'ok' | 'todo' | 'warn' | 'off' | 'info'

export interface ReadinessItem {
  key: string
  status: ReadinessStatus
  blocking: boolean
  facts: Record<string, unknown>
}

export interface ReadinessOutput {
  ready: boolean
  billingMode: 'metering' | 'enforcing'
  items: ReadinessItem[]
}

export const READINESS_KEY = ['platform.agent.readiness'] as const

/** 清单展示顺序（服务端顺序之外的未知项排在最后）。 */
export const READINESS_ORDER = [
  'assistant_enabled',
  'model',
  'price',
  'billing',
  'budget',
  'runtime',
  'browser',
  'skills',
  'mcp',
  'suspended',
] as const

export async function fetchReadiness(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<ReadinessOutput> {
  return client.call<ReadinessOutput>('platform.agent.readiness', {}, opts.signal ? { signal: opts.signal } : {})
}

export function sortReadiness(items: readonly ReadinessItem[]): ReadinessItem[] {
  const rank = (k: string) => {
    const i = (READINESS_ORDER as readonly string[]).indexOf(k)
    return i < 0 ? READINESS_ORDER.length : i
  }
  return [...items].sort((a, b) => rank(a.key) - rank(b.key))
}

export function readinessSummary(o: ReadinessOutput): { ready: boolean; blocking: number; optional: number } {
  // blocking 表示「当前阻塞」；防御：状态已是 ok 的不计入
  const blocking = o.items.filter((i) => i.blocking && i.status !== 'ok').length
  const optional = o.items.filter((i) => !i.blocking && i.status === 'off').length
  return { ready: blocking === 0, blocking, optional }
}

export type ReadinessTone = 'success' | 'error' | 'warning' | 'neutral' | 'processing'

export function readinessTone(i: Pick<ReadinessItem, 'status' | 'blocking'>): ReadinessTone {
  if (i.status === 'ok') return 'success'
  if (i.blocking) return 'error'
  if (i.status === 'todo' || i.status === 'warn') return 'warning'
  if (i.status === 'off') return 'neutral'
  return 'processing'
}

export type ReadinessLabel =
  | ReadinessStatus
  | 'notConfigured'
  | 'configured'
  | 'meteringOnly'
  | 'enforcing'
  | 'inactive'
  | 'noNeed'
  | 'none'
  | 'hasSuspended'
  | 'optional'

const count = (i: Pick<ReadinessItem, 'facts'>, k: string): number => {
  const v = i.facts[k]
  return typeof v === 'number' && Number.isFinite(v) ? v : 0
}

/**
 * 状态标签（文案键 readiness.status.<label>）与语义色（ADR-218）。服务端的 info 只表示「不影响使用、附带说明」，
 * 标签按项目换成能表达状态的词：未配置 / 已配置 / 只计量 / 已开启计费 / 暂不生效 / 无需配置 / 无 / 有暂停；
 * 语义色仍按 StatusTag 规则——好的状态 success、需要留意 warning、未启用或不生效 neutral、阻塞 error。
 */
export function readinessState(
  i: Pick<ReadinessItem, 'key' | 'status' | 'blocking' | 'facts'>,
  mode: ReadinessOutput['billingMode'],
): { label: ReadinessLabel; tone: ReadinessTone } {
  if (i.status !== 'info') return { label: i.status, tone: readinessTone(i) }
  switch (i.key) {
    case 'price':
      return missingModels(i as ReadinessItem).length > 0
        ? { label: 'notConfigured', tone: 'warning' }
        : { label: 'configured', tone: 'success' }
    case 'billing':
      return mode === 'enforcing' ? { label: 'enforcing', tone: 'success' } : { label: 'meteringOnly', tone: 'neutral' }
    case 'budget':
      return mode === 'enforcing' ? { label: 'configured', tone: 'success' } : { label: 'inactive', tone: 'neutral' }
    case 'skills':
      return count(i, 'enabled') > 0
        ? { label: 'configured', tone: 'success' }
        : { label: 'notConfigured', tone: 'neutral' }
    case 'mcp':
      return count(i, 'grants') > 0 ? { label: 'configured', tone: 'success' } : { label: 'noNeed', tone: 'success' }
    case 'suspended':
      return count(i, 'count') > 0 ? { label: 'hasSuspended', tone: 'warning' } : { label: 'none', tone: 'success' }
    default:
      return { label: 'optional', tone: 'neutral' }
  }
}

function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x !== '') : []
}

export function missingModels(i: ReadinessItem | undefined): string[] {
  return strings(i?.facts.missingModels)
}

/** 每一项的「去配置」入口（不留死路，20.6.7 P7）。 */
export function readinessHref(i: ReadinessItem): string {
  switch (i.key) {
    case 'assistant_enabled':
      return '/admin/system'
    case 'model':
      return '/admin/models'
    case 'price': {
      const m = missingModels(i)[0]
      return m ? `/admin/models/billing?tab=prices&model=${encodeURIComponent(m)}` : '/admin/models/billing?tab=prices'
    }
    case 'billing':
      return '/admin/models/billing'
    case 'budget':
      return '/admin/models/billing?tab=budgets'
    case 'runtime':
      return '/admin/runtime'
    case 'browser':
      return '/admin/browser'
    case 'skills':
      return '/admin/skills'
    case 'mcp':
      return '/admin/mcp'
    case 'suspended':
      return '/admin/models/billing?tab=overview'
    default:
      return '/admin/assistant'
  }
}

export function numberFact(i: ReadinessItem | undefined, key: string): number | undefined {
  const v = i?.facts[key]
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

export function stringFact(i: ReadinessItem | undefined, key: string): string | undefined {
  const v = i?.facts[key]
  return typeof v === 'string' && v !== '' ? v : undefined
}

export interface EnableProblem {
  key: 'price' | 'budget'
  href: string
  models?: string[]
}

/** 开启计费前检查：在用模型都有价目、组织当期有可用额度；不满足时不能开启（ADR-210）。 */
export function billingEnableCheck(o: ReadinessOutput): { canEnable: boolean; problems: EnableProblem[] } {
  const problems: EnableProblem[] = []
  const price = o.items.find((i) => i.key === 'price')
  const models = missingModels(price)
  if (price && (price.status !== 'ok' || models.length > 0)) {
    problems.push({ key: 'price', href: readinessHref(price), models })
  }
  const budget = o.items.find((i) => i.key === 'budget')
  const available = numberFact(budget, 'orgAvailable')
  if (available === undefined || available <= 0) {
    problems.push({ key: 'budget', href: '/admin/models/billing?tab=budgets' })
  }
  return { canEnable: problems.length === 0, problems }
}

/** 计费总开关的设置键（第 20.5.3 节；由计费引擎批次定义，界面经 settings.update 写入并走人工确认）。 */
export const BILLING_ENABLED_SETTING = 'billing.enforce'
