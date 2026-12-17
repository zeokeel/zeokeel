import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  DEFAULT_USAGE_DAYS,
  DEFAULT_USAGE_RANGE,
  fetchUsage,
  formatCost,
  formatTokens,
  purposeKey,
  USAGE_DAYS,
  USAGE_LIMIT,
  USAGE_PURPOSES,
  USAGE_RANGE_OPTIONS,
  type UsageItem,
  type UsagePurpose,
  usageArgs,
  usageBreakdown,
  usageQueryKey,
  usageRange,
  usageTaskLink,
  usageTotals,
  usageWindow,
} from './usageLogic.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fake(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  } as unknown as ApiClient
  return { client, calls }
}

const NOW = Date.parse('2026-12-15T00:00:00Z')

const usage = (over: Partial<UsageItem> = {}): UsageItem => ({
  id: 1,
  at: '2026-12-14T08:00:00Z',
  userId: 'u1',
  purpose: 'data',
  modelId: 'deepseek-v4',
  inputTokens: 1200,
  outputTokens: 340,
  cacheReadTokens: 0,
  cost: 0.12,
  currency: 'CNY',
  ...over,
})

describe('用量查询范围与参数（platform.billing.usage.query）', () => {
  it('默认近 30 天；可选 7 / 30 / 90 天；范围 [from, to)', () => {
    expect(USAGE_DAYS).toEqual([7, 30, 90])
    expect(DEFAULT_USAGE_DAYS).toBe(30)
    expect(usageRange(30, NOW)).toEqual({
      from: '2026-11-15T00:00:00.000Z',
      to: '2026-12-15T00:00:00.000Z',
    })
    expect(usageRange(7, NOW).from).toBe('2026-12-08T00:00:00.000Z')
    expect(usageRange(90, NOW).from).toBe('2026-09-16T00:00:00.000Z')
  })

  it('usageArgs：from/to/limit + 可选 cursor；查询键按天数区分', () => {
    expect(usageArgs(30, NOW)).toEqual({
      from: '2026-11-15T00:00:00.000Z',
      to: '2026-12-15T00:00:00.000Z',
      limit: USAGE_LIMIT,
    })
    expect(usageArgs(7, NOW, 'cur-2')).toEqual({
      from: '2026-12-08T00:00:00.000Z',
      to: '2026-12-15T00:00:00.000Z',
      limit: USAGE_LIMIT,
      cursor: 'cur-2',
    })
    expect(usageQueryKey(30)).toEqual(['platform.billing.usage.query', 'me', 30])
    expect(usageQueryKey(7)).not.toEqual(usageQueryKey(30))
    expect(usageQueryKey(30, 123)).toEqual(['platform.billing.usage.query', 'me', 30, 123])
  })

  it('fetchUsage：调用 platform.billing.usage.query 并透传 signal', async () => {
    const { client, calls } = fake({
      'platform.billing.usage.query': () => ({ items: [usage()], nextCursor: 'c2' }),
    })
    const ac = new AbortController()
    const out = await fetchUsage(client, { days: 30, now: NOW, signal: ac.signal })
    expect(out.items).toHaveLength(1)
    await fetchUsage(client, { days: 7, now: NOW, cursor: 'c2' })
    expect(calls).toEqual([
      {
        cap: 'platform.billing.usage.query',
        args: { from: '2026-11-15T00:00:00.000Z', to: '2026-12-15T00:00:00.000Z', limit: USAGE_LIMIT },
        opts: { signal: ac.signal },
      },
      {
        cap: 'platform.billing.usage.query',
        args: { from: '2026-12-08T00:00:00.000Z', to: '2026-12-15T00:00:00.000Z', limit: USAGE_LIMIT, cursor: 'c2' },
        opts: {},
      },
    ])
  })
})

describe('快捷范围（今日/本月）与筛选参数', () => {
  it('今日/本月按浏览器本地日/月边界换算成 ISO 时刻，to 为当前时刻；数值范围与 usageRange 一致', () => {
    const now = Date.parse('2026-12-15T08:00:00Z')
    const d = new Date(now)
    const todayStart = new Date(d.getFullYear(), d.getMonth(), d.getDate(), 0, 0, 0, 0)
    const monthStart = new Date(d.getFullYear(), d.getMonth(), 1, 0, 0, 0, 0)
    expect(usageWindow('today', now)).toEqual({ from: todayStart.toISOString(), to: new Date(now).toISOString() })
    expect(usageWindow('month', now)).toEqual({ from: monthStart.toISOString(), to: new Date(now).toISOString() })
    expect(usageWindow(30, now)).toEqual(usageRange(30, now))
    // 日边界：本地 00:00 属于当日；前一毫秒仍属前一日
    const localMidnight = new Date(2026, 11, 15, 0, 0, 0, 0).getTime()
    expect(usageWindow('today', localMidnight).from).toBe(new Date(localMidnight).toISOString())
    expect(usageWindow('today', localMidnight - 1).from).toBe(new Date(2026, 11, 14, 0, 0, 0, 0).toISOString())
    // 月边界：本地当月 1 日 00:00 属于本月；前一毫秒仍属上月
    const monthMidnight = new Date(2026, 11, 1, 0, 0, 0, 0).getTime()
    expect(usageWindow('month', monthMidnight).from).toBe(new Date(monthMidnight).toISOString())
    expect(usageWindow('month', monthMidnight - 1).from).toBe(new Date(2026, 10, 1, 0, 0, 0, 0).toISOString())
  })

  it('范围选项顺序与默认值：今日、本月、近 7/30/90 天；默认仍为近 30 天；用途枚举完整', () => {
    expect(USAGE_RANGE_OPTIONS).toEqual(['today', 'month', 7, 30, 90])
    expect(DEFAULT_USAGE_RANGE).toBe(30)
    expect(USAGE_PURPOSES).toEqual([
      'build',
      'data',
      'personal',
      'skill',
      'routine',
      'web_search',
      'light',
      'knowledge',
      'bot',
    ])
    expect(purposeKey('routine')).toBe('routine') // 定时任务（ADR-254）
    expect(purposeKey('bot')).toBe('bot') // 企业机器人（ADR-395）
  })

  it('usageArgs：purpose/modelId 入参（trim、忽略无效值）与 cursor 共存；usageQueryKey 纳入筛选与 baseNow', () => {
    const now = Date.parse('2026-12-15T08:00:00Z')
    const today = usageWindow('today', now)
    expect(usageArgs('today', now, undefined, { purpose: 'personal', modelId: ' deepseek-v4 ' })).toEqual({
      from: today.from,
      to: today.to,
      limit: USAGE_LIMIT,
      purpose: 'personal',
      modelId: 'deepseek-v4',
    })
    const month = usageWindow('month', now)
    expect(usageArgs('month', now, 'c2', { purpose: 'weird' as UsagePurpose, modelId: '   ' })).toEqual({
      from: month.from,
      to: month.to,
      limit: USAGE_LIMIT,
      cursor: 'c2',
    })
    expect(usageQueryKey('month', 1000)).toEqual(['platform.billing.usage.query', 'me', 'month', 1000])
    expect(usageQueryKey('month', 1000, { purpose: 'skill' })).toEqual([
      'platform.billing.usage.query',
      'me',
      'month',
      1000,
      'skill',
      '',
    ])
    expect(usageQueryKey('month', 1000, { purpose: 'skill', modelId: 'm1' })).toEqual([
      'platform.billing.usage.query',
      'me',
      'month',
      1000,
      'skill',
      'm1',
    ])
    // 空筛选不改变查询键；不同筛选/不同范围/不同 baseNow 互不等价
    expect(usageQueryKey('month', 1000, { purpose: undefined, modelId: '  ' })).toEqual(usageQueryKey('month', 1000))
    expect(usageQueryKey('month', 1000, { purpose: 'skill' })).not.toEqual(
      usageQueryKey('month', 1000, { purpose: 'data' }),
    )
    expect(usageQueryKey('month', 1000, { modelId: 'm1' })).not.toEqual(usageQueryKey('month', 1000, { modelId: 'm2' }))
    expect(usageQueryKey('month', 1000)).not.toEqual(usageQueryKey('month', 2000))
    expect(usageQueryKey('today', 1000)).not.toEqual(usageQueryKey('month', 1000))
  })

  it('fetchUsage：新 range + filters 入参；保留 days 兼容调用；透传 cursor/signal', async () => {
    const { client, calls } = fake({
      'platform.billing.usage.query': () => ({ items: [usage()] }),
    })
    const ac = new AbortController()
    await fetchUsage(client, {
      range: 'month',
      now: NOW,
      cursor: 'c9',
      filters: { purpose: 'skill', modelId: 'm1' },
      signal: ac.signal,
    })
    await fetchUsage(client, { days: 7, now: NOW })
    const month = usageWindow('month', NOW)
    const week = usageWindow(7, NOW)
    expect(calls).toEqual([
      {
        cap: 'platform.billing.usage.query',
        args: { from: month.from, to: month.to, limit: USAGE_LIMIT, purpose: 'skill', modelId: 'm1', cursor: 'c9' },
        opts: { signal: ac.signal },
      },
      {
        cap: 'platform.billing.usage.query',
        args: { from: week.from, to: week.to, limit: USAGE_LIMIT },
        opts: {},
      },
    ])
  })
})

describe('任务链接与用途/模型拆分', () => {
  it('usageTaskLink：仅 purpose=personal|skill 且 taskId 非空时生成；taskId 做 URL 编码；其他用途/空值不生成', () => {
    expect(usageTaskLink({ purpose: 'personal', taskId: 'task-1' })).toBe('/assistant/tasks/task-1')
    expect(usageTaskLink({ purpose: 'skill', taskId: 'task-2' })).toBe('/assistant/tasks/task-2')
    expect(usageTaskLink({ purpose: 'personal', taskId: 'task/2 x' })).toBe('/assistant/tasks/task%2F2%20x')
    expect(usageTaskLink({ purpose: 'data', taskId: 'task-1' })).toBeUndefined()
    expect(usageTaskLink({ purpose: 'build', taskId: 'task-1' })).toBeUndefined()
    expect(usageTaskLink({ purpose: 'weird', taskId: 'task-1' })).toBeUndefined()
    expect(usageTaskLink({ purpose: 'personal' })).toBeUndefined()
    expect(usageTaskLink({ purpose: 'skill', taskId: '   ' })).toBeUndefined()
  })

  it('usageBreakdown：按用途固定顺序、按模型 token 降序拆分；每行 token/条数/费用按币种分别汇总', () => {
    const items = [
      usage({ id: 1, purpose: 'data', modelId: 'm-b', inputTokens: 100, outputTokens: 10, cost: 0.1, currency: 'CNY' }),
      usage({
        id: 2,
        purpose: 'personal',
        modelId: 'm-a',
        inputTokens: 50,
        outputTokens: 50,
        cost: 0.2,
        currency: 'CNY',
      }),
      usage({
        id: 3,
        purpose: 'personal',
        modelId: 'm-a',
        inputTokens: 50,
        outputTokens: 50,
        cost: 0.3,
        currency: 'USD',
      }),
      usage({ id: 4, purpose: 'data', modelId: 'm-a', inputTokens: 200, outputTokens: 20, cost: 0.4, currency: 'CNY' }),
    ]
    const out = usageBreakdown(items)
    expect(out.byPurpose.map((r) => r.key)).toEqual(['data', 'personal'])
    expect(out.byPurpose).toEqual([
      {
        key: 'data',
        count: 2,
        inputTokens: 300,
        outputTokens: 30,
        costs: [{ currency: 'CNY', cost: 0.5 }],
      },
      {
        key: 'personal',
        count: 2,
        inputTokens: 100,
        outputTokens: 100,
        // 同一用途下 CNY 与 USD 分别汇总，不相加
        costs: [
          { currency: 'CNY', cost: 0.2 },
          { currency: 'USD', cost: 0.3 },
        ],
      },
    ])
    expect(out.byModel.map((r) => r.key)).toEqual(['m-a', 'm-b'])
    expect(out.byModel[0]).toEqual({
      key: 'm-a',
      count: 3,
      inputTokens: 300,
      outputTokens: 120,
      costs: [
        { currency: 'CNY', cost: 0.6 },
        { currency: 'USD', cost: 0.3 },
      ],
    })
    expect(out.byModel[1]).toEqual({
      key: 'm-b',
      count: 1,
      inputTokens: 100,
      outputTokens: 10,
      costs: [{ currency: 'CNY', cost: 0.1 }],
    })
    expect(usageBreakdown([])).toEqual({ byPurpose: [], byModel: [] })
  })

  it('usageBreakdown：未知用途归 other 并排在最后；空模型名归「—」', () => {
    const out = usageBreakdown([
      usage({ id: 1, purpose: 'weird', modelId: '', cost: 0, inputTokens: 1, outputTokens: 1 }),
      usage({ id: 2, purpose: 'build', modelId: 'm1', cost: 1, inputTokens: 10, outputTokens: 10 }),
    ])
    expect(out.byPurpose.map((r) => r.key)).toEqual(['build', 'other'])
    expect(out.byModel.map((r) => r.key)).toEqual(['m1', '—'])
  })
})

describe('用量合计与展示格式', () => {
  it('usageTotals：对已加载明细求 token 与费用之和，费用保留 6 位小数避免浮点误差', () => {
    expect(
      usageTotals([
        usage({ cost: 0.1 }),
        usage({ id: 2, cost: 0.2, inputTokens: 100, outputTokens: 50, cacheReadTokens: 7 }),
      ]),
    ).toEqual({
      count: 2,
      inputTokens: 1300,
      outputTokens: 390,
      cacheReadTokens: 7,
      costs: [{ currency: 'CNY', cost: 0.3 }],
    })
    expect(usageTotals([])).toEqual({
      count: 0,
      inputTokens: 0,
      outputTokens: 0,
      cacheReadTokens: 0,
      costs: [],
    })
  })

  it('usageTotals：多币种分别汇总，不把不同币种金额相加', () => {
    const out = usageTotals([
      usage({ cost: 0.1, currency: 'CNY' }),
      usage({ id: 2, cost: 0.2, currency: 'CNY' }),
      usage({ id: 3, cost: 1.5, currency: 'USD' }),
    ])
    expect(out.costs).toEqual([
      { currency: 'CNY', cost: 0.3 },
      { currency: 'USD', cost: 1.5 },
    ])
  })

  it('formatCost：统一金额格式（ADR-212，千分位、两位小数、不足一分显示 < ¥0.01）', () => {
    expect(formatCost(1.5, 'CNY')).toBe('¥1.50')
    expect(formatCost(0.001234, 'CNY')).toBe('< ¥0.01')
    expect(formatCost(12.3456, 'USD')).toBe('$12.35')
    expect(formatCost(50000, 'CNY')).toBe('¥50,000.00')
    expect(formatCost(0, 'CNY')).toBe('¥0.00')
    expect(formatCost(1.5, 'XYZ')).toBe('XYZ 1.50')
    expect(formatCost(Number.NaN, 'CNY')).toBe('—')
  })

  it('formatTokens 千分位；purposeKey 未知用途归 other', () => {
    expect(formatTokens(0)).toBe('0')
    expect(formatTokens(1200)).toBe('1,200')
    expect(formatTokens(1234567)).toBe('1,234,567')
    expect(purposeKey('build')).toBe('build')
    expect(purposeKey('data')).toBe('data')
    expect(purposeKey('personal')).toBe('personal')
    expect(purposeKey('skill')).toBe('skill')
    expect(purposeKey('weird')).toBe('other')
    expect(purposeKey(undefined)).toBe('other')
  })
})
