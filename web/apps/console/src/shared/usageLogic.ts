// /me/usage 的纯逻辑与调用参数（platform.billing.usage.query，第 20.5.5、10.13 节）。
// 合计为「当前已加载明细」之和（后端无聚合能力）；后端按 at/id 倒序 + cursor 分页。
import type { ApiClient } from '@zeokeel/api-client'
import { formatCount, formatMoney } from '@zeokeel/ui'

type Caller = Pick<ApiClient, 'call'>

export interface UsageItem {
  id: number
  at: string
  userId: string
  departmentId?: string
  taskId?: string
  conversationId?: string
  app?: string
  purpose: string
  modelId: string
  inputTokens: number
  outputTokens: number
  cacheReadTokens: number
  cost: number
  currency: string
  /** 按字节估算的用量（提供方未返回用量，ADR-197）。 */
  estimated?: boolean
}

export interface UsageListOutput {
  items: UsageItem[]
  nextCursor?: string
}

/** 可选的近 N 天预设（天）。 */
export const USAGE_DAYS = [7, 30, 90] as const
export type UsageDays = (typeof USAGE_DAYS)[number]
export const DEFAULT_USAGE_DAYS: UsageDays = 30
/** 每页明细条数（后端允许 1–500）。 */
export const USAGE_LIMIT = 50

/** 快捷范围：今日 / 本月（按浏览器本地日/月边界换算成 ISO 时刻，后端按 [from, to) 比较 UTC 时刻）。 */
export const USAGE_QUICK_RANGES = ['today', 'month'] as const
export type UsageQuickRange = (typeof USAGE_QUICK_RANGES)[number]
export type UsageRangeKind = UsageQuickRange | UsageDays
/** 页面展示顺序：今日、本月、近 7 天、近 30 天、近 90 天。 */
export const USAGE_RANGE_OPTIONS: readonly UsageRangeKind[] = ['today', 'month', 7, 30, 90]
export const DEFAULT_USAGE_RANGE: UsageRangeKind = DEFAULT_USAGE_DAYS

export interface UsageRange {
  from: string
  to: string
}

/** 近 N 天 → [from, to) ISO 时间（to 为当前时刻）。 */
export function usageRange(days: number, now: number): UsageRange {
  return {
    from: new Date(now - days * 86_400_000).toISOString(),
    to: new Date(now).toISOString(),
  }
}

/**
 * 任意预设范围 → [from, to) ISO 时刻：
 * - 今日：浏览器本地当日 00:00:00.000 → 当前时刻（本地日边界换算为 UTC 时刻，后端仍按时刻比较，避免时区错位）；
 * - 本月：浏览器本地当月 1 日 00:00:00.000 → 当前时刻；
 * - 近 N 天：当前时刻回溯 N×24h → 当前时刻。
 */
export function usageWindow(kind: UsageRangeKind, now: number): UsageRange {
  if (typeof kind === 'number') return usageRange(kind, now)
  const d = new Date(now)
  const start =
    kind === 'today'
      ? new Date(d.getFullYear(), d.getMonth(), d.getDate(), 0, 0, 0, 0)
      : new Date(d.getFullYear(), d.getMonth(), 1, 0, 0, 0, 0)
  return { from: start.toISOString(), to: new Date(now).toISOString() }
}

/** 用途筛选：后端 usage.query 接受 build / data / personal / skill（未知值不发送，避免 422）。 */
export const USAGE_PURPOSES = [
  'build',
  'data',
  'personal',
  'skill',
  'routine',
  'web_search',
  'light',
  'knowledge',
  'bot',
] as const
export type UsagePurpose = (typeof USAGE_PURPOSES)[number]

export interface UsageQueryFilters {
  purpose?: UsagePurpose | undefined
  modelId?: string | undefined
}

function cleanFilters(filters: UsageQueryFilters = {}): { purpose?: UsagePurpose; modelId?: string } {
  const purpose =
    filters.purpose && (USAGE_PURPOSES as readonly string[]).includes(filters.purpose) ? filters.purpose : undefined
  const modelId = filters.modelId?.trim()
  return {
    ...(purpose ? { purpose } : {}),
    ...(modelId ? { modelId } : {}),
  }
}

export function usageQueryKey(
  kind: UsageRangeKind,
  baseNow?: number,
  filters: UsageQueryFilters = {},
): readonly (string | number)[] {
  // 翻页期间固定查询时间窗口（baseNow），避免每页重新取 Date.now() 导致范围漂移、漏记录/合计少算；
  // 筛选条件进入查询键（切换用途/模型即重新查询，baseNow 不变，窗口保持一致）。
  const base: (string | number)[] =
    baseNow === undefined
      ? ['platform.billing.usage.query', 'me', kind]
      : ['platform.billing.usage.query', 'me', kind, baseNow]
  const clean = cleanFilters(filters)
  if (!clean.purpose && !clean.modelId) return base
  return [...base, clean.purpose ?? '', clean.modelId ?? '']
}

export function usageArgs(
  kind: UsageRangeKind,
  now: number,
  cursor?: string,
  filters: UsageQueryFilters = {},
): Record<string, unknown> {
  const { from, to } = usageWindow(kind, now)
  const clean = cleanFilters(filters)
  return {
    from,
    to,
    limit: USAGE_LIMIT,
    ...(clean.purpose ? { purpose: clean.purpose } : {}),
    ...(clean.modelId ? { modelId: clean.modelId } : {}),
    ...(cursor ? { cursor } : {}),
  }
}

/** 拉取一页用量明细（本人范围；服务端按调用者裁剪；range 为新接口，days 保留兼容旧调用）。 */
export async function fetchUsage(
  client: Caller,
  opts: {
    range?: UsageRangeKind
    /** @deprecated 使用 range */
    days?: UsageDays
    now?: number
    cursor?: string
    filters?: UsageQueryFilters
    signal?: AbortSignal
  },
): Promise<UsageListOutput> {
  const now = opts.now ?? Date.now()
  const range = opts.range ?? opts.days ?? DEFAULT_USAGE_RANGE
  return client.call<UsageListOutput>(
    'platform.billing.usage.query',
    usageArgs(range, now, opts.cursor, opts.filters),
    opts.signal ? { signal: opts.signal } : {},
  )
}

export interface UsageCurrencyTotal {
  currency: string
  cost: number
}

export interface UsageTotals {
  count: number
  inputTokens: number
  outputTokens: number
  cacheReadTokens: number
  /** 按币种分别汇总（model_price 允许不同模型使用不同 currency，不能把不同币种金额相加）。 */
  costs: UsageCurrencyTotal[]
}

/** 对已加载明细求和：token 整数相加；费用按币种分组、6 位小数取整，避免 0.1 + 0.2 的浮点误差与多币种混加。 */
export function usageTotals(items: readonly UsageItem[]): UsageTotals {
  let inputTokens = 0
  let outputTokens = 0
  let cacheReadTokens = 0
  const byCurrency = new Map<string, number>()
  for (let i = 0; i < items.length; i++) {
    const it = items[i] as UsageItem
    inputTokens += it.inputTokens || 0
    outputTokens += it.outputTokens || 0
    cacheReadTokens += it.cacheReadTokens || 0
    const cur = it.currency || 'CNY'
    byCurrency.set(cur, (byCurrency.get(cur) ?? 0) + (it.cost || 0))
  }
  const costs = [...byCurrency.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([currency, cost]) => ({ currency, cost: Math.round(cost * 1_000_000) / 1_000_000 }))
  return {
    count: items.length,
    inputTokens,
    outputTokens,
    cacheReadTokens,
    costs,
  }
}

export type UsageBreakdownRow = {
  key: string
  count: number
  inputTokens: number
  outputTokens: number
  /** 按币种分别汇总（不跨币种相加）。 */
  costs: UsageCurrencyTotal[]
}

export interface UsageBreakdown {
  byPurpose: UsageBreakdownRow[]
  byModel: UsageBreakdownRow[]
}

interface Aggregate {
  count: number
  inputTokens: number
  outputTokens: number
  byCurrency: Map<string, number>
}

function aggregateBy(items: readonly UsageItem[], keyOf: (it: UsageItem) => string): Map<string, Aggregate> {
  const groups = new Map<string, Aggregate>()
  for (const it of items) {
    const key = keyOf(it)
    let g = groups.get(key)
    if (!g) {
      g = { count: 0, inputTokens: 0, outputTokens: 0, byCurrency: new Map() }
      groups.set(key, g)
    }
    g.count++
    g.inputTokens += it.inputTokens || 0
    g.outputTokens += it.outputTokens || 0
    const cur = it.currency || 'CNY'
    g.byCurrency.set(cur, (g.byCurrency.get(cur) ?? 0) + (it.cost || 0))
  }
  return groups
}

function toRow(key: string, g: Aggregate): UsageBreakdownRow {
  const costs = [...g.byCurrency.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([currency, cost]) => ({ currency, cost: Math.round(cost * 1_000_000) / 1_000_000 }))
  return { key, count: g.count, inputTokens: g.inputTokens, outputTokens: g.outputTokens, costs }
}

const PURPOSE_ORDER: readonly string[] = [...USAGE_PURPOSES, 'other']

/**
 * 按用途 / 模型拆分（对已加载明细）：用途按 build → data → personal → skill → other 顺序；
 * 模型按 token 总量降序（相同按模型名）；每行费用按币种分别汇总，不跨币种相加。
 */
export function usageBreakdown(items: readonly UsageItem[]): UsageBreakdown {
  const purposeGroups = aggregateBy(items, (it) => purposeKey(it.purpose))
  const byPurpose = [...purposeGroups.entries()]
    .map(([key, g]) => toRow(key, g))
    .sort((a, b) => {
      const ia = PURPOSE_ORDER.indexOf(a.key)
      const ib = PURPOSE_ORDER.indexOf(b.key)
      return (ia < 0 ? PURPOSE_ORDER.length : ia) - (ib < 0 ? PURPOSE_ORDER.length : ib) || a.key.localeCompare(b.key)
    })
  const modelGroups = aggregateBy(items, (it) => it.modelId?.trim() || '—')
  const byModel = [...modelGroups.entries()]
    .map(([key, g]) => toRow(key, g))
    .sort((a, b) => b.inputTokens + b.outputTokens - (a.inputTokens + a.outputTokens) || a.key.localeCompare(b.key))
  return { byPurpose, byModel }
}

/** 「查看任务」链接仅对可能归属个人助理的任务显示：purpose 为 personal / skill 且 taskId 非空。 */
export function usageTaskLink(item: Pick<UsageItem, 'purpose' | 'taskId'>): string | undefined {
  const taskId = item.taskId?.trim()
  if (!taskId) return undefined
  const p = purposeKey(item.purpose)
  if (p !== 'personal' && p !== 'skill') return undefined
  return `/assistant/tasks/${encodeURIComponent(taskId)}`
}

/** 金额展示：统一走 @zeokeel/ui 的 formatMoney（ADR-212：千分位、两位小数、不足一分显示 < ¥0.01）。 */
export function formatCost(cost: number | string, currency: string): string {
  return formatMoney(cost, currency)
}

/** 整数千分位（统一走 @zeokeel/ui 的 formatCount）。 */
export function formatTokens(n: number): string {
  return formatCount(n)
}

export type UsagePurposeKey =
  | 'build'
  | 'data'
  | 'personal'
  | 'skill'
  | 'routine'
  | 'web_search'
  | 'light'
  | 'knowledge'
  | 'bot'
  | 'other'

/** 用途业务化：未知用途归 other，不直接展示原始枚举值。 */
export function purposeKey(purpose: string | undefined): UsagePurposeKey {
  return purpose === 'build' ||
    purpose === 'data' ||
    purpose === 'personal' ||
    purpose === 'skill' ||
    purpose === 'routine' ||
    purpose === 'web_search' ||
    purpose === 'light' ||
    purpose === 'knowledge' ||
    purpose === 'bot'
    ? purpose
    : 'other'
}
