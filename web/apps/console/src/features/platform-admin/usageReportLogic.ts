// 用量报表（/admin/models/billing 用量页签、/admin/models/usage 部门用量）的纯逻辑：URL 筛选、能力参数、异常与预计（第 20.5.5 节，ADR-210/211）。
import type { ApiClient } from '@zeokeel/api-client'
import { zonedParts } from '@zeokeel/ui'
import { BILLING_RANGES, BILLING_USAGE_LIMIT, type BillingRange, type BillingRangeKind } from './billingLogic.ts'

type Caller = Pick<ApiClient, 'call'>

/** 平台时区：账期按平台时区自然月（P1，默认 Asia/Shanghai）。 */
export const PLATFORM_TIME_ZONE = 'Asia/Shanghai'

export const BILLING_TABS = ['overview', 'usage', 'budgets', 'prices'] as const
export type BillingTab = (typeof BILLING_TABS)[number]

export const USAGE_GROUPS = ['detail', 'user', 'department', 'model', 'app', 'purpose', 'day'] as const
export type UsageGroup = (typeof USAGE_GROUPS)[number]
export type SummaryGroupBy = Exclude<UsageGroup, 'detail'>

const PURPOSES = ['build', 'data', 'personal', 'skill', 'routine', 'web_search'] as const

export interface UsageFilter {
  range: BillingRangeKind
  group: UsageGroup
  userId?: string
  departmentId?: string
  modelId?: string
  purpose?: (typeof PURPOSES)[number]
  app?: string
}

export interface SummaryItem {
  key: string
  calls: number
  inputTokens: number
  outputTokens: number
  cacheReadTokens: number
  /** 缓存写入 tokens（ADR-281；旧后端不返回）。 */
  cacheWriteTokens?: number
  cost: number
  currency: string
}

export interface SummaryOutput {
  groupBy: SummaryGroupBy
  items: SummaryItem[]
  totals: {
    calls: number
    inputTokens: number
    outputTokens: number
    cacheReadTokens: number
    cacheWriteTokens?: number
    costs: Array<{ currency: string; cost: number }>
  }
  truncated: boolean
  /** 数据来源：ledger = 全部来自日账本，mixed = 日账本 + 明细，detail = 全部来自明细（ADR-282）。 */
  source?: 'ledger' | 'mixed' | 'detail'
}

const PARAM = { userId: 'user', departmentId: 'dept', modelId: 'model', purpose: 'purpose', app: 'app' } as const

function str(p: URLSearchParams, k: string): string | undefined {
  const v = p.get(k)?.trim()
  return v ? v : undefined
}

export function billingTab(p: URLSearchParams): BillingTab {
  const v = p.get('tab')
  return (BILLING_TABS as readonly string[]).includes(v ?? '') ? (v as BillingTab) : 'overview'
}

/** 从 URL 读取用量筛选：非法值丢弃，默认本月 + 明细。 */
export function parseUsageFilter(p: URLSearchParams): UsageFilter {
  const range = p.get('range')
  const group = p.get('group')
  const purpose = p.get('purpose')
  const f: UsageFilter = {
    range: (BILLING_RANGES as readonly string[]).includes(range ?? '') ? (range as BillingRangeKind) : 'month',
    group: (USAGE_GROUPS as readonly string[]).includes(group ?? '') ? (group as UsageGroup) : 'detail',
  }
  const userId = str(p, PARAM.userId)
  const departmentId = str(p, PARAM.departmentId)
  const modelId = str(p, PARAM.modelId)
  const app = str(p, PARAM.app)
  if (userId) f.userId = userId
  if (departmentId) f.departmentId = departmentId
  if (modelId) f.modelId = modelId
  if (purpose && (PURPOSES as readonly string[]).includes(purpose)) f.purpose = purpose as UsageFilter['purpose']
  if (app) f.app = app
  return f
}

/** 写回 URL：保留其他参数（如 tab），默认值不写。 */
export function usageFilterSearch(base: URLSearchParams, f: UsageFilter): URLSearchParams {
  const next = new URLSearchParams(base)
  for (const k of ['range', 'group', ...Object.values(PARAM)]) next.delete(k)
  if (f.range !== 'month') next.set('range', f.range)
  if (f.group !== 'detail') next.set('group', f.group)
  for (const [field, key] of Object.entries(PARAM) as Array<[keyof typeof PARAM, string]>) {
    const v = f[field]
    if (v) next.set(key, v)
  }
  return next
}

function filterArgs(f: UsageFilter): Record<string, unknown> {
  const a: Record<string, unknown> = {}
  if (f.userId) a.userId = f.userId
  if (f.departmentId) {
    a.departmentId = f.departmentId
    a.includeChildren = true
  }
  if (f.modelId) a.modelId = f.modelId
  if (f.purpose) a.purpose = f.purpose
  if (f.app) a.app = f.app
  return a
}

export function usageQueryArgs(f: UsageFilter, range: BillingRange, cursor?: string): Record<string, unknown> {
  return { ...range, limit: BILLING_USAGE_LIMIT, ...(cursor ? { cursor } : {}), ...filterArgs(f) }
}

export function usageExportArgs(f: UsageFilter, range: BillingRange): Record<string, unknown> {
  return { ...range, ...filterArgs(f) }
}

export function summaryArgs(
  f: UsageFilter,
  range: BillingRange,
  groupBy: SummaryGroupBy,
  limit = 100,
): Record<string, unknown> {
  return { ...range, groupBy, ...filterArgs(f), limit }
}

export async function fetchUsageSummary(
  client: Caller,
  args: Record<string, unknown>,
  opts: { signal?: AbortSignal } = {},
): Promise<SummaryOutput> {
  return client.call<SummaryOutput>(
    'platform.billing.usage.summary',
    { timeZone: PLATFORM_TIME_ZONE, ...args },
    opts.signal ? { signal: opts.signal } : {},
  )
}

export function median(xs: readonly number[]): number {
  if (xs.length === 0) return 0
  const s = [...xs].sort((a, b) => a - b)
  const mid = Math.floor(s.length / 2)
  return s.length % 2 === 1 ? (s[mid] ?? 0) : ((s[mid - 1] ?? 0) + (s[mid] ?? 0)) / 2
}

/** 异常成员：有用量（金额 > 0）的成员 ≥ 3 人，且金额 > 中位数 × 5（第 20.5.5 节）。 */
export function anomalyMembers(items: readonly SummaryItem[]): Set<string> {
  const used = items.filter((i) => i.cost > 0)
  if (used.length < 3) return new Set()
  const m = median(used.map((i) => i.cost))
  return new Set(used.filter((i) => i.cost > m * 5).map((i) => i.key))
}

/** 平台时区下本月 1 日 00:00 的 ISO 时间（账期起点）。 */
export function monthStartIso(now: number, timeZone = PLATFORM_TIME_ZONE): string {
  const p = zonedParts(now, timeZone)
  const elapsed = ((p.d - 1) * 86_400 + p.h * 3_600 + p.min * 60 + p.s) * 1000 + (now % 1000)
  return new Date(now - elapsed).toISOString()
}

/** 平台时区下今天 00:00 的时间戳。 */
function dayStart(now: number, timeZone: string): number {
  const p = zonedParts(now, timeZone)
  return now - ((p.h * 3_600 + p.min * 60 + p.s) * 1000 + (now % 1000))
}

/**
 * 时间范围（整日，平台时区零点；后端据此读永久日账本，ADR-282）：本月 = 月初到明天零点；
 * 近 N 天 = 今天及前 N−1 天。结束取明天零点（不会有未来的记录）。
 */
export function reportRange(kind: BillingRangeKind, now: number, timeZone = PLATFORM_TIME_ZONE): BillingRange {
  const today = dayStart(now, timeZone)
  const to = new Date(today + 86_400_000).toISOString()
  if (kind === 'month') return { from: monthStartIso(now, timeZone), to }
  const days = kind === 'd7' ? 7 : 30
  return { from: new Date(today - (days - 1) * 86_400_000).toISOString(), to }
}

/** 预计月底 = 本月已用 ÷ 已过天数（不足 1 天按 1 天）× 当月天数。 */
export function forecastMonthEnd(used: number, now: number, timeZone = PLATFORM_TIME_ZONE): number {
  const p = zonedParts(now, timeZone)
  const elapsedDays = Math.max(1, p.d - 1 + (p.h * 3600 + p.min * 60 + p.s) / 86_400)
  const daysInMonth = new Date(Date.UTC(p.y, p.m, 0)).getUTCDate()
  return (used / elapsedDays) * daysInMonth
}

/** 平台时区的账期月 YYYY-MM。 */
export function platformMonth(now: number, timeZone = PLATFORM_TIME_ZONE): string {
  const p = zonedParts(now, timeZone)
  return `${p.y}-${p.m < 10 ? `0${p.m}` : p.m}`
}

/** 合计金额（单一币种时取该币种；多币种时取第一个，界面另行列出）。 */
export function totalCost(s: SummaryOutput | undefined): { cost: number; currency: string } {
  const c = s?.totals.costs[0]
  return c ? { cost: c.cost, currency: c.currency } : { cost: 0, currency: 'CNY' }
}
