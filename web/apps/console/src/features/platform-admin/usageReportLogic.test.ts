import { describe, expect, it } from 'vitest'
import {
  anomalyMembers,
  billingTab,
  forecastMonthEnd,
  median,
  parseUsageFilter,
  type SummaryItem,
  summaryArgs,
  usageFilterSearch,
  usageQueryArgs,
} from './usageReportLogic.ts'

const item = (key: string, cost: number, calls = 1): SummaryItem => ({
  key,
  calls,
  inputTokens: 0,
  outputTokens: 0,
  cacheReadTokens: 0,
  cost,
  currency: 'CNY',
})

describe('URL 筛选（/admin/models/billing?tab=usage&user=…，ADR-210）', () => {
  it('解析并忽略非法值；默认本月、明细', () => {
    expect(parseUsageFilter(new URLSearchParams(''))).toEqual({ range: 'month', group: 'detail' })
    const f = parseUsageFilter(
      new URLSearchParams('range=d7&group=user&user=u1&dept=d1&model=m&purpose=personal&app=crm&x=1'),
    )
    expect(f).toEqual({
      range: 'd7',
      group: 'user',
      userId: 'u1',
      departmentId: 'd1',
      modelId: 'm',
      purpose: 'personal',
      app: 'crm',
    })
    expect(parseUsageFilter(new URLSearchParams('range=year&group=foo&purpose=bad'))).toEqual({
      range: 'month',
      group: 'detail',
    })
  })

  it('序列化保留 tab 与其他参数、去掉默认值，可往返', () => {
    const base = new URLSearchParams('tab=usage&keep=1')
    const s = usageFilterSearch(base, { range: 'month', group: 'detail', userId: 'u1' })
    expect(s.get('tab')).toBe('usage')
    expect(s.get('keep')).toBe('1')
    expect(s.get('user')).toBe('u1')
    expect(s.has('range')).toBe(false)
    expect(s.has('group')).toBe(false)
    expect(parseUsageFilter(usageFilterSearch(base, { range: 'd30', group: 'model', app: 'crm' }))).toEqual({
      range: 'd30',
      group: 'model',
      app: 'crm',
    })
  })

  it('billingTab：未知页签回到概览', () => {
    expect(billingTab(new URLSearchParams('tab=usage'))).toBe('usage')
    expect(billingTab(new URLSearchParams('tab=prices'))).toBe('prices')
    expect(billingTab(new URLSearchParams('tab=nope'))).toBe('overview')
    expect(billingTab(new URLSearchParams(''))).toBe('overview')
  })
})

describe('能力参数', () => {
  const range = { from: '2026-12-01T00:00:00.000Z', to: '2026-12-15T00:00:00.000Z' }
  it('明细查询带筛选；部门筛选包含下级', () => {
    expect(usageQueryArgs({ range: 'month', group: 'detail', departmentId: 'd1', app: 'crm' }, range, 'c1')).toEqual({
      ...range,
      limit: 50,
      cursor: 'c1',
      departmentId: 'd1',
      includeChildren: true,
      app: 'crm',
    })
  })
  it('聚合参数：groupBy 与筛选', () => {
    expect(summaryArgs({ range: 'd7', group: 'user', modelId: 'm' }, range, 'user')).toEqual({
      ...range,
      groupBy: 'user',
      modelId: 'm',
      limit: 100,
    })
  })
})

describe('异常与预计（界面口径，20.5.5）', () => {
  it('median', () => {
    expect(median([])).toBe(0)
    expect(median([3, 1, 2])).toBe(2)
    expect(median([4, 1, 2, 3])).toBe(2.5)
  })

  it('金额 > 中位数 5 倍且至少 3 人才标异常', () => {
    expect(anomalyMembers([item('a', 100), item('b', 1)])).toEqual(new Set())
    const s = anomalyMembers([item('a', 100), item('b', 2), item('c', 3), item('d', 1)])
    expect([...s]).toEqual(['a'])
    // 恰好 5 倍不算
    expect(anomalyMembers([item('a', 10), item('b', 2), item('c', 2)]).size).toBe(0)
    // 金额为 0 的成员不计入人数
    expect(anomalyMembers([item('a', 100), item('b', 1), item('c', 0)]).size).toBe(0)
  })

  it('预计月底 = 已用 ÷ 已过天数 × 当月天数；不足 1 天按 1 天', () => {
    // 2026-12-11 00:00 上海 = 已过 10 天，12 月 31 天
    const now = Date.parse('2026-12-11T00:00:00+08:00')
    expect(forecastMonthEnd(100, now, 'Asia/Shanghai')).toBeCloseTo(310, 6)
    const early = Date.parse('2026-12-01T03:00:00+08:00')
    expect(forecastMonthEnd(5, early, 'Asia/Shanghai')).toBeCloseTo(155, 6)
  })
})
